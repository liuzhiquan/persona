package projection

import (
	"testing"

	todoview "github.com/nwverse/persona/server/internal/assistant/todo/projection"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestSummaryProjectsFailedStartSuperseded(t *testing.T) {
	for _, tc := range []struct {
		name       string
		startError string
		superseded bool
		want       assistantwire.FailedStartSuperseded
	}{
		{name: "no failed start", want: assistantwire.FailedStartSupersededDefault},
		{name: "failed start still open", startError: "agent did not start", want: assistantwire.FailedStartSupersededFalse},
		{name: "failed start superseded", startError: "agent did not start", superseded: true, want: assistantwire.FailedStartSupersededTrue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := &todoview.Facts{StartError: tc.startError, Superseded: tc.superseded}
			got := Summary("assistant", facts, assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseTodo}, nil, false)
			if got.FailedStartSuperseded != tc.want {
				t.Fatalf("failed_start_superseded = %v, want %v", got.FailedStartSuperseded, tc.want)
			}
		})
	}
}
