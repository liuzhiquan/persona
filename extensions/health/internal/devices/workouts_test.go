package devices

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeWorkoutTasks struct {
	mu sync.Mutex

	calls               []WorkoutTask
	tasks               map[string]WorkoutTask
	unknown             bool
	commitBeforeUnknown bool
	unknownHook         func(WorkoutTask)
}

func newFakeWorkoutTasks() *fakeWorkoutTasks {
	return &fakeWorkoutTasks{tasks: make(map[string]WorkoutTask)}
}

func (f *fakeWorkoutTasks) EnsureWorkoutTask(_ context.Context, task WorkoutTask) (WorkoutTaskConfirmation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, task)
	_, existed := f.tasks[task.ID]
	if !existed {
		f.tasks[task.ID] = task
	}
	if f.unknown {
		if f.commitBeforeUnknown && f.unknownHook != nil {
			f.unknownHook(task)
		}
		return WorkoutTaskConfirmation{}, ErrDeliveryUnknown
	}
	return WorkoutTaskConfirmation{TaskID: task.ID, Created: !existed}, nil
}

func (f *fakeWorkoutTasks) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeWorkoutTasks) taskCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.tasks)
}

func TestDuplicateWorkoutUsesOneTaskAndOneReceipt(t *testing.T) {
	tasks := newFakeWorkoutTasks()
	env := newTestEnv(t, func(options *Options) { options.Tasks = tasks })
	ctx := context.Background()
	report := testWorkoutReport("workout-1")

	first, err := env.devices.workouts.Submit(ctx, report)
	if err != nil {
		t.Fatal(err)
	}
	if first.Duplicate || !first.TaskCreated || first.Receipt.TaskID != TaskID("workout-1") {
		t.Fatalf("first result: %+v", first)
	}
	second, err := env.devices.workouts.Submit(ctx, report)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Duplicate || second.TaskCreated || second.Receipt.Key != first.Receipt.Key {
		t.Fatalf("second result: %+v", second)
	}
	if tasks.callCount() != 1 || tasks.taskCount() != 1 {
		t.Fatalf("task calls=%d tasks=%d", tasks.callCount(), tasks.taskCount())
	}
	page, err := env.store.ListWorkoutReceipts(ctx, WorkoutReceiptQuery{Limit: 10})
	if err != nil || page.Total != 1 {
		t.Fatalf("receipt page=%+v err=%v", page, err)
	}
}

func TestConcurrentDuplicateWorkoutSubmissionsCreateOneTask(t *testing.T) {
	tasks := newFakeWorkoutTasks()
	env := newTestEnv(t, func(options *Options) { options.Tasks = tasks })
	ctx := context.Background()
	const goroutines = 16
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := env.devices.workouts.Submit(ctx, testWorkoutReport("workout-concurrent"))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if tasks.callCount() != 1 || tasks.taskCount() != 1 {
		t.Fatalf("task calls=%d tasks=%d", tasks.callCount(), tasks.taskCount())
	}
}

func TestUnknownWorkoutDeliveryReadsOriginalReceipt(t *testing.T) {
	tasks := newFakeWorkoutTasks()
	env := newTestEnv(t, func(options *Options) { options.Tasks = tasks })
	tasks.unknown = true
	tasks.commitBeforeUnknown = true
	tasks.unknownHook = func(task WorkoutTask) {
		_, _, _ = env.store.SaveWorkoutReceipt(context.Background(), WorkoutReceipt{
			Key: task.IdempotencyKey, WorkoutID: task.WorkoutID, TaskID: task.ID,
			TrainingDay: task.TrainingDay, AcceptedAt: testNow,
		})
	}
	result, err := env.devices.workouts.Submit(context.Background(), testWorkoutReport("workout-lost-ack"))
	if err != nil {
		t.Fatalf("lost acknowledgement with persisted receipt: %v", err)
	}
	if !result.Duplicate || result.Receipt.TaskID != TaskID("workout-lost-ack") {
		t.Fatalf("reconciled result: %+v", result)
	}
	if tasks.callCount() != 1 {
		t.Fatalf("the uncertain submission was retried blindly: %d calls", tasks.callCount())
	}
}

func TestUnknownWorkoutWithoutReceiptDoesNotBlindlyRetryButRetryIsDeterministic(t *testing.T) {
	tasks := newFakeWorkoutTasks()
	env := newTestEnv(t, func(options *Options) { options.Tasks = tasks })
	tasks.unknown = true
	tasks.commitBeforeUnknown = true
	ctx := context.Background()
	report := testWorkoutReport("workout-unknown")

	if _, err := env.devices.workouts.Submit(ctx, report); !errors.Is(err, ErrDeliveryUnknown) {
		t.Fatalf("first submit: want unknown, got %v", err)
	}
	if tasks.callCount() != 1 {
		t.Fatalf("calls after unknown=%d", tasks.callCount())
	}
	receipt, found, err := env.devices.workouts.Reconcile(ctx, report.ID)
	if err != nil || found {
		t.Fatalf("reconcile before retry: receipt=%+v found=%v err=%v", receipt, found, err)
	}

	tasks.mu.Lock()
	tasks.unknown = false
	tasks.mu.Unlock()
	result, err := env.devices.workouts.Submit(ctx, report)
	if err != nil {
		t.Fatalf("explicit retry: %v", err)
	}
	if result.Duplicate || result.TaskCreated {
		t.Fatalf("host already had the deterministic task: %+v", result)
	}
	if tasks.callCount() != 2 || tasks.taskCount() != 1 {
		t.Fatalf("retry rebuilt a task: calls=%d tasks=%d", tasks.callCount(), tasks.taskCount())
	}
}

func TestTrainingDayAcrossTimezonesAndDST(t *testing.T) {
	instant := time.Date(2026, 12, 23, 0, 30, 0, 0, time.UTC)
	tests := []struct {
		name       string
		recordZone string
		userZone   string
		date       string
		offset     int
		basis      string
	}{
		{name: "record crosses back a day", recordZone: "America/Los_Angeles", userZone: "Asia/Tokyo", date: "2026-12-22", offset: -8 * 3600, basis: DayFromRecord},
		{name: "user zone next day", userZone: "Asia/Tokyo", date: "2026-12-23", offset: 9 * 3600, basis: DayFromUser},
		{name: "fixed record offset", recordZone: "+08:00", date: "2026-12-23", offset: 8 * 3600, basis: DayFromRecord},
		{name: "utc default", date: "2026-12-23", offset: 0, basis: DayFromDefaultUTC},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			day, err := TrainingDayFor(instant, test.recordZone, test.userZone)
			if err != nil {
				t.Fatal(err)
			}
			if day.Date != test.date || day.OffsetSeconds != test.offset || day.Basis != test.basis {
				t.Fatalf("day=%+v", day)
			}
		})
	}

	springForward := time.Date(2026, 3, 8, 4, 30, 0, 0, time.UTC)
	day, err := TrainingDayFor(springForward, "America/New_York", "")
	if err != nil {
		t.Fatal(err)
	}
	if day.Date != "2026-03-07" || day.OffsetSeconds != -5*3600 {
		t.Fatalf("before DST transition: %+v", day)
	}

	if _, err := TrainingDayFor(instant, "Not/A_Zone", ""); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("invalid record zone: %v", err)
	}
	if _, err := TrainingDayFor(instant, "", "Local"); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("ambiguous Local zone: %v", err)
	}
}

func TestEmptyUserTimezoneKeepsDefaultUTCProvenance(t *testing.T) {
	tasks := newFakeWorkoutTasks()
	env := newTestEnv(t, func(options *Options) {
		options.Tasks = tasks
		options.UserTimezone = ""
	})
	report := testWorkoutReport("workout-default-zone")
	report.Timezone = ""
	result, err := env.devices.workouts.Submit(context.Background(), report)
	if err != nil {
		t.Fatal(err)
	}
	if result.Receipt.TrainingDay.Basis != DayFromDefaultUTC || result.Receipt.TrainingDay.Timezone != "UTC" {
		t.Fatalf("training day=%+v", result.Receipt.TrainingDay)
	}
}

func TestTrainingDayDifferentialAgainstZoneProjection(t *testing.T) {
	zones := []string{"America/Los_Angeles", "America/New_York", "Asia/Tokyo", "Europe/Berlin", "+05:30"}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for day := 0; day < 365; day += 17 {
		for hour := 0; hour < 24; hour += 3 {
			instant := start.AddDate(0, 0, day).Add(time.Duration(hour) * time.Hour)
			for _, zone := range zones {
				location, err := loadTrainingZone(zone)
				if err != nil {
					t.Fatal(err)
				}
				want := instant.In(location)
				_, wantOffset := want.Zone()
				got, err := TrainingDayFor(instant, zone, "")
				if err != nil {
					t.Fatal(err)
				}
				if got.Date != want.Format("2006-01-02") || got.OffsetSeconds != wantOffset {
					t.Fatalf("instant=%s zone=%s got=%+v want=%s offset=%d", instant, zone, got, want.Format("2006-01-02"), wantOffset)
				}
			}
		}
	}
}
