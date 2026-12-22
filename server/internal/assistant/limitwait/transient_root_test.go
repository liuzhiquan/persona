//go:build !assistant_shard || assistant_models

package limitwait_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/limitwait"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/proto"
)

const unknownModelError = "Error: Unknown model ID: synthetic-model"

func TestLimitFallbackAgyRateLimitStaysTransient(t *testing.T) {
	row := proto.Session{TurnError: "⚠ UNAVAILABLE (code 503): Slow down.", UpdatedAt: time.Now()}
	limitwait.DecorateLimit(&row)
	if row.TurnErrorKind == proto.TurnErrorUsageLimit || !models.TurnErrorTransient(row) {
		t.Fatalf("non-quota throttling became a permanent usage wait: %q", row.TurnErrorKind)
	}
}

func TestLimitFallbackAgyQuotaWithoutLiteralWord(t *testing.T) {
	row := proto.Session{TurnError: "⚠ RESOURCE_EXHAUSTED (code 429): Account budget exhausted. Resets in 30m.", UpdatedAt: time.Now()}
	limitwait.DecorateLimit(&row)
	if row.TurnErrorKind != proto.TurnErrorUsageLimit || row.TurnErrorResetsAt == nil {
		t.Fatalf("agy CLI quota was not decorated consistently with health: %+v", row)
	}
}

func TestLimitFallbackUnknownModelIsNotTransient(t *testing.T) {
	row := proto.Session{TurnError: unknownModelError, TurnErrorKind: proto.TurnErrorTransient}
	if models.TurnErrorTransient(row) {
		t.Fatal("an unknown model must not be retried on the same launcher")
	}
}
