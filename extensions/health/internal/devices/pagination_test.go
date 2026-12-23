package devices

import (
	"context"
	"fmt"
	"testing"
)

func TestPaginationDifferentialAgainstReferenceOrder(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := context.Background()
	const total = 47
	for i := 0; i < total; i++ {
		_, _, err := env.store.CreateTell(ctx, Tell{
			ID: fmt.Sprintf("tell-page-%02d", i), InstallationID: "install-1",
			ClientID: fmt.Sprintf("client-%02d", i), Text: "entry", Source: SourceTool,
		})
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("workout-page-%02d", i)
		_, _, err = env.store.SaveWorkoutReceipt(ctx, WorkoutReceipt{
			Key: IdempotencyKey(id), WorkoutID: id, TaskID: TaskID(id),
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	env.store.mu.Lock()
	wantTells := append([]string(nil), env.store.tellOrder...)
	wantWorkouts := make([]string, 0, len(env.store.workoutOrder))
	for i := len(env.store.workoutOrder) - 1; i >= 0; i-- {
		wantWorkouts = append(wantWorkouts, env.store.workoutOrder[i])
	}
	env.store.mu.Unlock()

	for _, limit := range []int{1, 7, UIPageSize, MaxQueryLimit} {
		var gotTells []string
		cursor := ""
		for {
			page, err := env.store.ListTells(ctx, TellQuery{Limit: limit, Cursor: cursor})
			if err != nil {
				t.Fatalf("tell limit=%d: %v", limit, err)
			}
			for _, tell := range page.Items {
				gotTells = append(gotTells, tell.ID)
			}
			if !page.HasMore {
				break
			}
			cursor = page.NextCursor
		}
		if len(gotTells) != len(wantTells) {
			t.Fatalf("tell limit=%d got %d ids, want %d", limit, len(gotTells), len(wantTells))
		}
		for i := range wantTells {
			if gotTells[i] != wantTells[i] {
				t.Fatalf("tell limit=%d order differs at %d: %s vs %s", limit, i, gotTells[i], wantTells[i])
			}
		}

		var gotWorkouts []string
		cursor = ""
		for {
			page, err := env.store.ListWorkoutReceipts(ctx, WorkoutReceiptQuery{Limit: limit, Cursor: cursor})
			if err != nil {
				t.Fatalf("workout limit=%d: %v", limit, err)
			}
			for _, receipt := range page.Items {
				gotWorkouts = append(gotWorkouts, receipt.Key)
			}
			if !page.HasMore {
				break
			}
			cursor = page.NextCursor
		}
		if len(gotWorkouts) != len(wantWorkouts) {
			t.Fatalf("workout limit=%d got %d ids, want %d", limit, len(gotWorkouts), len(wantWorkouts))
		}
		for i := range wantWorkouts {
			if gotWorkouts[i] != wantWorkouts[i] {
				t.Fatalf("workout limit=%d order differs at %d: %s vs %s", limit, i, gotWorkouts[i], wantWorkouts[i])
			}
		}
	}
}
