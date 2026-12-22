package intake

import (
	"context"
	"errors"
	"math"
	"strconv"
	"time"
)

// ErrReminderConflict reports repeated compare-and-set failures caused by
// another writer changing the reminder state at the same time.
var ErrReminderConflict = errors.New("health intake: reminder state changed concurrently")

const (
	snoozeDuration     = 30 * time.Minute
	deliveryRetryDelay = 5 * time.Minute
)

// Plan is the next water-reminder wakeup and, when no normal occurrence is due,
// the reason the planner chose the next day or switched off.
type Plan struct {
	Next   time.Time
	Reason string
}

func waterClock(value string) (int, bool) {
	t, err := time.Parse("15:04", value)
	return t.Hour()*60 + t.Minute(), err == nil && t.Format("15:04") == value
}

func waterAtDate(year int, month time.Month, day, minutes int, loc *time.Location) time.Time {
	loc = locationOrUTC(loc)
	cal := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	y, m, d := cal.Date()
	h, min := minutes/60, minutes%60
	t := time.Date(y, m, d, h, min, 0, 0, loc)
	if t.Year() != y || t.Month() != m || t.Day() != d || t.Hour() != h || t.Minute() != min {
		_, end := t.ZoneBounds()
		if !end.IsZero() {
			return end.In(loc)
		}
	}
	return t
}

func waterAt(now time.Time, minutes int) time.Time {
	return waterAtDate(now.Year(), now.Month(), now.Day(), minutes, now.Location())
}

// scheduleWater ports the old calendar rules. Overdue occurrences collapse to
// one wakeup at now; dates and window boundaries use the owner's local date.
func scheduleWater(c WaterSettings, state ReminderState, entries []Entry, now time.Time, loc *time.Location) Plan {
	loc = locationOrUTC(loc)
	now = now.In(loc)
	start, ok := waterClock(c.Start)
	end, okEnd := waterClock(c.End)
	if !ok || !okEnd || start >= end || c.Interval < 5 {
		return Plan{Reason: "invalid"}
	}
	if !c.Remind {
		return Plan{Reason: "off"}
	}
	last := state.Last
	for _, entry := range entries {
		if entry.Kind == KindWater && entry.DeletedAt == nil && entry.At.After(last) {
			last = entry.At
		}
	}
	activeSnooze := !state.Snooze.IsZero() && (last.IsZero() || state.Snooze.After(last))
	nextDay := func(reason string) Plan {
		y, m, day := now.Date()
		cal := time.Date(y, m, day+1, 0, 0, 0, 0, time.UTC)
		dayStartAt := func(d time.Time) time.Time {
			return waterAtDate(d.Year(), d.Month(), d.Day(), start, loc)
		}
		dayEndAt := func(d time.Time) time.Time {
			return waterAtDate(d.Year(), d.Month(), d.Day(), end, loc)
		}
		if activeSnooze {
			sn := state.Snooze.In(loc)
			if sn.After(dayStartAt(cal)) {
				sy, sm, sd := sn.Date()
				snCal := time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC)
				if snCal.After(cal) {
					cal = snCal
				}
				for !c.Weekends && (cal.Weekday() == time.Saturday || cal.Weekday() == time.Sunday) {
					cal = cal.AddDate(0, 0, 1)
				}
				if sn.After(dayStartAt(cal)) && !sn.After(dayEndAt(cal)) {
					return Plan{Next: sn, Reason: reason}
				}
				if sn.After(dayEndAt(cal)) {
					cal = cal.AddDate(0, 0, 1)
				}
			}
		}
		for !c.Weekends && (cal.Weekday() == time.Saturday || cal.Weekday() == time.Sunday) {
			cal = cal.AddDate(0, 0, 1)
		}
		return Plan{Next: dayStartAt(cal), Reason: reason}
	}
	if !c.Weekends && (now.Weekday() == time.Saturday || now.Weekday() == time.Sunday) {
		return nextDay("weekend")
	}
	settings := DefaultSettings()
	settings.Water = c
	today := summarize(entries, settings, now, loc, 1).Water.Today
	if c.StopWhenDone && today.Float64() >= float64(c.Goal) {
		return nextDay("done")
	}
	if now.After(waterAt(now, end)) {
		return nextDay("closed")
	}
	next := waterAt(now, start)
	if !last.IsZero() {
		candidate := last.In(loc).Add(time.Duration(c.Interval) * time.Minute)
		if candidate.After(next) {
			next = candidate
		}
	}
	if activeSnooze {
		next = state.Snooze.In(loc)
		if next.Before(waterAt(now, start)) {
			next = waterAt(now, start)
		}
	}
	if next.After(waterAt(now, end)) {
		return nextDay("closed")
	}
	if next.Before(now) {
		next = now
	}
	return Plan{Next: next}
}

func (in *Intake) reminderInputs(ctx context.Context, now time.Time) (Settings, ItemState, ReminderState, []Entry, error) {
	settings, err := in.loadSettings(ctx)
	if err != nil {
		return Settings{}, ItemState{}, ReminderState{}, nil, err
	}
	items, err := in.Items(ctx)
	if err != nil {
		return Settings{}, ItemState{}, ReminderState{}, nil, err
	}
	reminder, err := in.store.LoadReminder(ctx)
	if err != nil {
		return Settings{}, ItemState{}, ReminderState{}, nil, err
	}
	from, until := dayRange(now, in.location, 1)
	entries, err := in.store.EntriesBetween(ctx, from, until)
	if err != nil {
		return Settings{}, ItemState{}, ReminderState{}, nil, err
	}
	return settings, items, reminder, entries, nil
}

func waterItemVisible(items ItemState) bool {
	for _, id := range items.Items {
		if id == ItemWater {
			return true
		}
	}
	return false
}

// ReminderPlan computes the next wakeup and current reason without sending.
func (in *Intake) ReminderPlan(ctx context.Context, now time.Time) (Plan, error) {
	if in.store == nil {
		return Plan{}, ErrUnavailable
	}
	settings, items, reminder, entries, err := in.reminderInputs(ctx, now)
	if err != nil {
		return Plan{}, err
	}
	if !settings.Water.Remind || !waterItemVisible(items) {
		return Plan{Reason: "off"}, nil
	}
	if reminder.Pending != nil {
		next := now
		if reminder.Pending.RetryAt.After(now) {
			next = reminder.Pending.RetryAt
		}
		return Plan{Next: next, Reason: "pending"}, nil
	}
	return scheduleWater(settings.Water, reminder, entries, now, in.location), nil
}

// NextDue returns the absolute next wakeup. A zero time means there is nothing
// to schedule until a settings, item or entry change signals the loop.
func (in *Intake) NextDue(ctx context.Context, now time.Time) (time.Time, error) {
	plan, err := in.ReminderPlan(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	if plan.Reason == "off" || plan.Reason == "invalid" || plan.Next.IsZero() {
		return time.Time{}, nil
	}
	if plan.Next.Before(now) {
		return now, nil
	}
	return plan.Next, nil
}

// Snooze preserves an existing future snooze and otherwise postpones the next
// reminder by 30 minutes. A pending retry is superseded by the owner's action.
func (in *Intake) Snooze(ctx context.Context, now time.Time) (ReminderState, error) {
	if in.store == nil {
		return ReminderState{}, ErrUnavailable
	}
	in.commandMu.Lock()
	defer in.commandMu.Unlock()
	in.sendMu.Lock()
	defer in.sendMu.Unlock()
	var result ReminderState
	err := in.updateReminder(ctx, func(current *ReminderState) bool {
		if !current.Snooze.After(now) {
			current.Snooze = now.Add(snoozeDuration)
		}
		current.Reason = ReasonNone
		current.Pending = nil
		result = *current
		return true
	})
	if err != nil {
		return ReminderState{}, err
	}
	in.wakeScheduler()
	return result, nil
}

func (in *Intake) noteWaterEntry(ctx context.Context, saved Entry, changed bool) error {
	if saved.CreatedAt.IsZero() {
		return nil
	}
	return in.updateReminder(ctx, func(current *ReminderState) bool {
		if !changed && !saved.CreatedAt.After(current.Last) {
			return false
		}
		if saved.CreatedAt.After(current.Last) {
			current.Last = saved.CreatedAt
		}
		current.Snooze = time.Time{}
		current.Reason = ReasonNone
		current.Pending = nil
		return true
	})
}

func (in *Intake) clearPendingReminder(ctx context.Context, reason ReminderReason) error {
	return in.updateReminder(ctx, func(current *ReminderState) bool {
		if current.Pending == nil && (reason == ReasonNone || current.Reason == reason) {
			return false
		}
		current.Pending = nil
		if reason != ReasonNone {
			current.Reason = reason
		}
		return true
	})
}

func cloneReminderState(state ReminderState) ReminderState {
	out := state
	if state.Pending != nil {
		pending := *state.Pending
		out.Pending = &pending
	}
	return out
}

// updateReminder performs a small compare-and-set loop. Callers that also hold
// sendMu serialize local delivery; the loop covers other manager processes.
func (in *Intake) updateReminder(ctx context.Context, mutate func(*ReminderState) bool) error {
	for attempt := 0; attempt < 5; attempt++ {
		current, err := in.store.LoadReminder(ctx)
		if err != nil {
			return err
		}
		next := cloneReminderState(current)
		if !mutate(&next) {
			return nil
		}
		ok, err := in.store.CompareAndSetReminder(ctx, current, next)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return ErrReminderConflict
}

// Due claims and delivers at most one due occurrence. It is safe for concurrent
// callers: sendMu serializes this process and the reminder CAS claims across
// processes. Disabling reminders or removing the water item holds sendMu, so
// once such an action returns no later send can start from this process.
func (in *Intake) Due(ctx context.Context, now time.Time) error {
	if in.store == nil || in.notifier == nil {
		return nil
	}
	in.sendMu.Lock()
	defer in.sendMu.Unlock()
	return in.dueLocked(ctx, now)
}

func (in *Intake) dueLocked(ctx context.Context, now time.Time) error {
	settings, items, reminder, entries, err := in.reminderInputs(ctx, now)
	if err != nil {
		return err
	}
	if !settings.Water.Remind || !waterItemVisible(items) {
		if reminder.Pending != nil {
			return in.clearPendingReminder(ctx, ReasonNone)
		}
		return nil
	}
	if reminder.Pending != nil {
		if reminder.Pending.RetryAt.After(now) {
			return nil
		}
		return in.deliverPending(ctx, *reminder.Pending)
	}
	plan := scheduleWater(settings.Water, reminder, entries, now, in.location)
	if plan.Next.IsZero() || plan.Next.After(now) {
		return nil
	}
	today := summarize(entries, settings, now, in.location, 1).Water.Today
	lang := in.locale
	body := tr(lang, "reminder.empty")
	if today.Float64() > 0 {
		remaining := math.Max(0, float64(settings.Water.Goal)-today.Float64())
		cups := int(math.Ceil(remaining / float64(settings.Water.Cup)))
		body = tr(lang, "reminder.progress",
			"today", today.String(), "goal", settings.Water.Goal, "cups", cups)
	}
	occurrence := "water-" + strconv.FormatInt(now.UTC().UnixMilli(), 10)
	claim := reminder
	claim.Last = now
	claim.Snooze = time.Time{}
	claim.Reason = ReasonNone
	claim.Pending = &PendingReminder{
		OccurrenceID: occurrence,
		Title:        tr(lang, "reminder.title"),
		Body:         body,
	}
	ok, err := in.store.CompareAndSetReminder(ctx, reminder, claim)
	if err != nil || !ok {
		return err
	}
	return in.deliverPending(ctx, *claim.Pending)
}

func (in *Intake) deliverPending(ctx context.Context, pending PendingReminder) error {
	deliveryCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	result, notifyErr := in.notifier.SendWaterReminder(deliveryCtx, ReminderNotification{
		OccurrenceID: pending.OccurrenceID,
		Title:        pending.Title,
		Body:         pending.Body,
	})
	cancel()

	if notifyErr != nil {
		_ = in.updatePending(ctx, pending.OccurrenceID, func(state *ReminderState) {
			state.Reason = ReasonUnreachable
			if state.Pending != nil {
				state.Pending.RetryAt = in.clock.Now().Add(deliveryRetryDelay)
			}
		})
		return notifyErr
	}
	reason := deliveryReason(result)
	return in.updatePending(ctx, pending.OccurrenceID, func(state *ReminderState) {
		state.Reason = reason
		state.Pending = nil
	})
}

func (in *Intake) updatePending(ctx context.Context, occurrence string, mutate func(*ReminderState)) error {
	return in.updateReminder(ctx, func(current *ReminderState) bool {
		if current.Pending == nil || current.Pending.OccurrenceID != occurrence {
			return false
		}
		mutate(current)
		return true
	})
}

func deliveryReason(result DeliveryResult) ReminderReason {
	switch {
	case result.Queued:
		return ReasonQueued
	case result.Held:
		return ReasonHeld
	case !result.OK:
		return ReasonRejected
	case !result.DevicesKnown:
		return ReasonUnconfirmed
	case result.Devices == 0 && result.Kept > 0:
		return ReasonKept
	case result.Devices == 0:
		if result.Reason != "" {
			return ReminderReason(result.Reason)
		}
		return ReasonUnconfirmed
	default:
		return ReasonNone
	}
}

// Run owns the single resident reminder loop. It sleeps until the next planned
// occurrence or until a mutation signals a recomputation; there is no 30-second
// ticker and no second scheduler. Calling Run again in the same process is a
// no-op. Integration starts it once for the extension's resident lifetime.
func (in *Intake) Run(ctx context.Context) {
	first := false
	in.runOnce.Do(func() { first = true })
	if !first {
		return
	}
	for ctx.Err() == nil {
		now := in.clock.Now()
		next, err := in.NextDue(ctx, now)
		if err != nil {
			next = now.Add(deliveryRetryDelay)
		}
		if next.IsZero() {
			select {
			case <-ctx.Done():
				return
			case <-in.wake:
				continue
			}
		}
		delay := next.Sub(now)
		if delay < 0 {
			delay = 0
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-in.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
			_ = in.Due(ctx, in.clock.Now())
		}
	}
}
