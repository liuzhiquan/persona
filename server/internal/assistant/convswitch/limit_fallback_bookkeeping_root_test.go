//go:build !assistant_shard || assistant_models

package convswitch_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/convswitch"
	"github.com/nwverse/persona/server/internal/assistant/models"
)

func TestLimitFallbackBookkeeping(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	item := func(outcome string) []convswitch.ConversationSwitchItem {
		return []convswitch.ConversationSwitchItem{{Machine: "server", ConversationID: "main-chat", Outcome: outcome}}
	}
	fb := func(done, continued bool, restoreAt time.Time) *convswitch.ConversationSwitchFallback {
		return &convswitch.ConversationSwitchFallback{ResetsAt: now.Add(time.Hour), RestoreAt: restoreAt, Done: done, Continued: continued}
	}
	t.Run("blocked", func(t *testing.T) {
		var noFailedTurn time.Time
		open := convswitch.ConversationSwitchState{Batches: []convswitch.ConversationSwitchBatch{{ID: "a", Items: item(convswitch.Switched), Fallback: fb(false, true, now.Add(time.Hour))}}}
		if open.LimitFallbackBlocked("server", "main-chat", now, noFailedTurn) == "" || open.LimitFallbackBlocked("server", "other", now, noFailedTurn) != "" {
			t.Fatal("an open fallback must block only its own conversation")
		}
		refused := convswitch.ConversationSwitchState{Batches: []convswitch.ConversationSwitchBatch{{ID: "a", Items: item(convswitch.Refused), Fallback: fb(true, false, now)}}}
		if refused.LimitFallbackBlocked("server", "main-chat", now, noFailedTurn) == "" || refused.LimitFallbackBlocked("server", "main-chat", now.Add(2*time.Hour), noFailedTurn) != "" {
			t.Fatal("a refused fallback blocks until its limit resets")
		}
		restored := convswitch.ConversationSwitchState{Batches: []convswitch.ConversationSwitchBatch{{ID: "a", Items: item(convswitch.Switched), Fallback: fb(true, true, now)}}}
		if why := restored.LimitFallbackBlocked("server", "main-chat", now, noFailedTurn); why != "" {
			t.Fatalf("a finished fallback blocks: %s", why)
		}
	})
	t.Run("gateway refusal blocks the same failed turn", func(t *testing.T) {
		failedAt := now.Add(-time.Minute)
		state := convswitch.ConversationSwitchState{Batches: []convswitch.ConversationSwitchBatch{{ID: "g", Items: item(convswitch.Refused),
			Fallback: &convswitch.ConversationSwitchFallback{Done: true, FailedTurnAt: failedAt}}}}
		if state.LimitFallbackBlocked("server", "main-chat", now.Add(time.Hour), failedAt) == "" {
			t.Fatal("the same failed turn can start another fallback after refusal")
		}
		if why := state.LimitFallbackBlocked("server", "main-chat", now, now); why != "" {
			t.Fatalf("the old refusal blocked a new failed turn: %s", why)
		}
	})
	t.Run("prune", func(t *testing.T) {
		old := now.Add(-convswitch.LimitFallbackKeep - time.Hour)
		state := convswitch.ConversationSwitchState{Batches: []convswitch.ConversationSwitchBatch{
			{ID: "old", CreatedAt: old, Items: item(convswitch.Switched), Fallback: fb(true, true, old)},
			{ID: "old-back", RestoreOf: "old", CreatedAt: old, Items: item(convswitch.Switched), FirstTurn: true},
			{ID: "waiting", CreatedAt: old, Items: item(convswitch.Switched), Fallback: fb(true, true, old)},
			{ID: "waiting-back", RestoreOf: "waiting", CreatedAt: now, Items: item(convswitch.Switching), FirstTurn: true},
			{ID: "new", CreatedAt: now, Items: item(convswitch.Switched), Fallback: fb(true, true, now)},
			{ID: "asked", CreatedAt: old, Items: item(convswitch.Switched)},
		}}
		if !convswitch.PruneLimitFallbacks(&state, now) {
			t.Fatal("nothing pruned")
		}
		var kept []string
		for _, b := range state.Batches {
			kept = append(kept, b.ID)
		}
		if got := strings.Join(kept, ","); got != "waiting,waiting-back,new,asked" {
			t.Fatalf("kept %s", got)
		}
	})
	t.Run("clean", func(t *testing.T) {
		if got := models.CleanLimitFallbacks([]string{" opus ", "", "kimi", "opus"}); strings.Join(got, ",") != "opus,kimi" {
			t.Fatalf("clean: %v", got)
		}
	})
}
