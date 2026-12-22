package intake

import (
	"context"
	"errors"
	"testing"
	"time"
)

func enableWaterReminders(store *fakeStore) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.settings = DefaultSettings()
	store.settings.Water.Remind = true
}

func TestReminderScheduleSnoozeAndCalendarReasons(t *testing.T) {
	loc := testLocation(t, "Asia/Tokyo")
	wednesday := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	settings := DefaultSettings().Water
	settings.Remind = true
	state := ReminderState{Last: time.Date(2026, 12, 23, 9, 30, 0, 0, loc)}

	plan := scheduleWater(settings, state, nil, wednesday, loc)
	if plan.Reason != "" || !plan.Next.Equal(time.Date(2026, 12, 23, 10, 30, 0, 0, loc)) {
		t.Fatalf("normal plan = %+v", plan)
	}

	env := newTestEnv(t, wednesday, loc)
	enableWaterReminders(env.store)
	snoozed, err := env.intake.Snooze(t.Context(), wednesday)
	if err != nil {
		t.Fatal(err)
	}
	if !snoozed.Snooze.Equal(wednesday.Add(30 * time.Minute)) {
		t.Fatalf("snooze = %v", snoozed.Snooze)
	}
	again, err := env.intake.Snooze(t.Context(), wednesday.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !again.Snooze.Equal(wednesday.Add(30 * time.Minute)) {
		t.Fatalf("existing snooze was extended: %v", again.Snooze)
	}
	plan = scheduleWater(settings, again, nil, wednesday, loc)
	if !plan.Next.Equal(wednesday.Add(30 * time.Minute)) {
		t.Fatalf("snoozed plan = %+v", plan)
	}

	off := settings
	off.Remind = false
	if plan := scheduleWater(off, state, nil, wednesday, loc); plan.Reason != "off" {
		t.Fatalf("off plan = %+v", plan)
	}
	goalEntries := []Entry{{Kind: KindWater, Amount: AmountFromTenths(20000), At: wednesday}}
	if plan := scheduleWater(settings, state, goalEntries, wednesday, loc); plan.Reason != "done" ||
		!plan.Next.Equal(time.Date(2026, 12, 24, 9, 0, 0, 0, loc)) {
		t.Fatalf("done plan = %+v", plan)
	}
	saturday := time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	weekdays := settings
	weekdays.Weekends = false
	if plan := scheduleWater(weekdays, ReminderState{}, nil, saturday, loc); plan.Reason != "weekend" ||
		plan.Next.Weekday() != time.Monday {
		t.Fatalf("weekend plan = %+v", plan)
	}
	late := time.Date(2026, 12, 23, 21, 30, 0, 0, loc)
	if plan := scheduleWater(settings, ReminderState{}, nil, late, loc); plan.Reason != "closed" ||
		!plan.Next.Equal(time.Date(2026, 12, 24, 9, 0, 0, 0, loc)) {
		t.Fatalf("closed plan = %+v", plan)
	}
	invalid := settings
	invalid.Interval = 4
	if plan := scheduleWater(invalid, state, nil, wednesday, loc); plan.Reason != "invalid" {
		t.Fatalf("sub-five-minute plan = %+v", plan)
	}
}

func TestConcurrentDueClaimsOnlyOneNotification(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	enableWaterReminders(env.store)
	env.store.reminder = ReminderState{Last: now.Add(-time.Hour)}

	const callers = 8
	start := make(chan struct{})
	errs := make(chan error, callers)
	for range callers {
		go func() {
			<-start
			errs <- env.intake.Due(context.Background(), now)
		}()
	}
	close(start)
	for range callers {
		if err := <-errs; err != nil {
			t.Fatalf("Due: %v", err)
		}
	}
	if calls := env.notifier.notifications(); len(calls) != 1 {
		t.Fatalf("notifications = %d, want 1 (%+v)", len(calls), calls)
	}
}

func TestFailedDeliveryRetriesSameOccurrence(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	enableWaterReminders(env.store)
	env.store.reminder = ReminderState{Last: now.Add(-time.Hour)}
	env.notifier.err = errors.New("delivery unavailable")

	if err := env.intake.Due(t.Context(), now); err == nil {
		t.Fatal("first Due error = nil, want delivery error")
	}
	first, err := env.store.LoadReminder(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if first.Pending == nil || first.Pending.RetryAt != now.Add(deliveryRetryDelay) {
		t.Fatalf("pending retry state = %+v", first.Pending)
	}
	occurrence := first.Pending.OccurrenceID

	env.notifier.mu.Lock()
	env.notifier.err = nil
	env.notifier.mu.Unlock()
	env.clock.Set(now.Add(deliveryRetryDelay))
	if err := env.intake.Due(t.Context(), env.clock.Now()); err != nil {
		t.Fatalf("retry Due: %v", err)
	}
	second, err := env.store.LoadReminder(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if second.Pending != nil {
		t.Fatalf("pending after success = %+v", second.Pending)
	}
	calls := env.notifier.notifications()
	if len(calls) != 2 || calls[0].OccurrenceID != occurrence || calls[1].OccurrenceID != occurrence {
		t.Fatalf("retry calls = %+v, want stable occurrence %q", calls, occurrence)
	}
	if err := env.intake.Due(t.Context(), env.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if len(env.notifier.notifications()) != 2 {
		t.Fatalf("successful occurrence sent again: %d calls", len(env.notifier.notifications()))
	}
}

func TestDisableWaitsForInFlightSendAndPreventsLaterSends(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	enableWaterReminders(env.store)
	env.store.reminder = ReminderState{Last: now.Add(-time.Hour)}
	started := make(chan struct{})
	release := make(chan struct{})
	env.notifier.started = started
	env.notifier.release = release

	dueDone := make(chan error, 1)
	go func() { dueDone <- env.intake.Due(context.Background(), now) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("notification did not start")
	}

	settings, _ := env.store.LoadSettings(t.Context())
	settings.Water.Remind = false
	disableDone := make(chan error, 1)
	go func() { disableDone <- env.intake.SaveSettings(context.Background(), settings) }()
	select {
	case err := <-disableDone:
		t.Fatalf("disable returned while send was in flight: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-dueDone; err != nil {
		t.Fatal(err)
	}
	if err := <-disableDone; err != nil {
		t.Fatal(err)
	}
	if err := env.intake.Due(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if calls := env.notifier.notifications(); len(calls) != 1 {
		t.Fatalf("sends after disable = %d, want only the in-flight send", len(calls))
	}
}

func TestRunWakesAtPersistedNextDue(t *testing.T) {
	now := time.Now()
	clock := healthSystemClock{}
	store := newFakeStore(&testClock{now: now})
	store.settings = DefaultSettings()
	store.settings.Water.Remind = true
	store.reminder = ReminderState{
		Last: now,
		Pending: &PendingReminder{
			OccurrenceID: "occ-run",
			Title:        "Time for water",
			Body:         "Test",
			RetryAt:      now.Add(40 * time.Millisecond),
		},
	}
	started := make(chan struct{})
	notifier := &fakeNotifier{
		result:  DeliveryResult{OK: true, DevicesKnown: true, Devices: 1},
		started: started,
	}
	in, err := New(Options{Store: store, Notifier: notifier, Clock: clock, Location: time.UTC, Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go in.Run(ctx)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not wake at the persisted retry time")
	}
	cancel()
}

func TestNotificationActionsAreStableAndReplaySafe(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()

	first, err := env.intake.RespondToReminder(ctx, ReminderResponse{ReminderID: "water-occ-1", Action: ReminderDrink})
	if err != nil || !first.Changed {
		t.Fatalf("first drink = %+v, %v", first, err)
	}
	expectedID := reminderEntryID("water-occ-1", "drink")
	if first.Entry.ID != expectedID {
		t.Fatalf("entry id = %s, want %s", first.Entry.ID, expectedID)
	}
	retry, err := env.intake.RespondToReminder(ctx, ReminderResponse{ReminderID: "water-occ-1", Action: ReminderDrink})
	if err != nil || retry.Changed || retry.Entry.Seq != first.Entry.Seq {
		t.Fatalf("retry drink = %+v, %v", retry, err)
	}

	logged, err := env.intake.RespondToReminder(ctx, ReminderResponse{
		ReminderID: "water-occ-2", Action: ReminderLog, Amount: "300 ml",
	})
	if err != nil || logged.Entry.Amount.String() != "300" {
		t.Fatalf("log response = %+v, %v", logged, err)
	}
	altered, err := env.intake.RespondToReminder(ctx, ReminderResponse{
		ReminderID: "water-occ-2", Action: ReminderLog, Amount: "450 ml",
	})
	if err != nil || altered.Entry.ID != logged.Entry.ID || altered.Entry.Amount != logged.Entry.Amount {
		t.Fatalf("altered replay did not return the original action row: %+v %v", altered, err)
	}
	if env.store.entryCount() != 2 {
		t.Fatalf("entries = %d, want 2", env.store.entryCount())
	}
	snoozed, err := env.intake.RespondToReminder(ctx, ReminderResponse{ReminderID: "water-occ-3", Action: ReminderSnooze})
	if err != nil || !snoozed.Snoozed {
		t.Fatalf("snooze response = %+v, %v", snoozed, err)
	}
}

type healthSystemClock struct{}

func (healthSystemClock) Now() time.Time { return time.Now() }
