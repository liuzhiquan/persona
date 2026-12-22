package triage_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/ownerwords/triage"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/modapi"
)

type memDirectionSettings map[string]json.RawMessage

func (m memDirectionSettings) Setting(_ context.Context, key string, out any) (bool, error) {
	raw, ok := m[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

type originReadFailureSettings struct{ memDirectionSettings }

func (s originReadFailureSettings) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key == "assistant.origins" {
		return false, errors.New("origin book unavailable")
	}
	return s.memDirectionSettings.Setting(ctx, key, out)
}

func TestLineOriginDirection(t *testing.T) {
	st := memDirectionSettings{
		"assistant": json.RawMessage(`{"main":"main-chat","leaders":["lead-a","lead-empty"]}`),
		"assistant.origins": json.RawMessage(`{
			"main-chat":{"machine_id":"server","origin":"user"},
			"side-chat":{"machine_id":"server","origin":"aside","ref":"main-chat"},
			"lead-empty":{"machine_id":"server","origin":"user"}
		}`),
		"assistant.directions": json.RawMessage(`{
			"lead-a":{"name":"Platform"},
			"lead-empty":{},
			"lead-ended":{"name":"Closed","ended_at":"2026-12-01T00:00:00Z"}
		}`),
		"assistant.direction_sessions": json.RawMessage(`{
			"[\"box\",\"filed-sess\"]":{"direction":"lead-a"},
			"[\"box\",\"coding-agent\"]":{"direction":"lead-a"},
			"[\"box\",\"filed-empty\"]":{"direction":"lead-empty"},
			"[\"box\",\"ended-sess\"]":{"direction":"lead-ended"}
		}`),
	}
	ctx := t.Context()

	// Utterance from a leader conversation propagates both origin and direction.
	origin, dir := triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel:   string(modapi.OwnerUtteranceChannelPersona),
		MachineID: "server",
		SessionID: "lead-a",
	})
	if origin != "lead-a" || dir != "lead-a" {
		t.Fatalf("leader utterance = (%q, %q), want (lead-a, lead-a)", origin, dir)
	}

	// The main conversation and a side chat are assistant origins through the origin book.
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelPersona), MachineID: "server", SessionID: "main-chat",
	})
	if origin != "main-chat" || dir != "" {
		t.Fatalf("main utterance = (%q, %q), want (main-chat, \"\")", origin, dir)
	}
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelPersona), MachineID: "server", SessionID: "side-chat",
	})
	if origin != "side-chat" || dir != "" {
		t.Fatalf("side-chat utterance = (%q, %q), want (side-chat, \"\")", origin, dir)
	}

	// The owner's app uses the same channel for an ordinary coding Agent. It is not an assistant origin, but its
	// filed direction still applies.
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelPersona), MachineID: "box", SessionID: "coding-agent",
	})
	if origin != "" || dir != "lead-a" {
		t.Fatalf("coding-Agent utterance = (%q, %q), want (\"\", lead-a)", origin, dir)
	}

	// A live leader with no display name still directs its own tasks and keeps its filed sessions.
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelPersona), MachineID: "server", SessionID: "lead-empty",
	})
	if origin != "lead-empty" || dir != "lead-empty" {
		t.Fatalf("unnamed leader utterance = (%q, %q), want (lead-empty, lead-empty)", origin, dir)
	}
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelTerminal), MachineID: "box", SessionID: "filed-empty",
	})
	if origin != "" || dir != "lead-empty" {
		t.Fatalf("session filed under an unnamed direction = (%q, %q), want (\"\", lead-empty)", origin, dir)
	}

	// A filing under an ended direction stays unresolved.
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelTerminal), MachineID: "box", SessionID: "ended-sess",
	})
	if origin != "" || dir != "" {
		t.Fatalf("ended-direction filing = (%q, %q), want (\"\", \"\")", origin, dir)
	}

	// Utterance from a filed terminal session propagates direction without inventing a Persona origin.
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel:   string(modapi.OwnerUtteranceChannelTerminal),
		MachineID: "box",
		SessionID: "filed-sess",
	})
	if origin != "" || dir != "lead-a" {
		t.Fatalf("filed terminal utterance = (%q, %q), want (\"\", lead-a)", origin, dir)
	}

	// Unfiled standalone terminal utterance stays unassigned.
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel:   string(modapi.OwnerUtteranceChannelTerminal),
		MachineID: "box",
		SessionID: "unfiled-sess",
	})
	if origin != "" || dir != "" {
		t.Fatalf("unfiled utterance = (%q, %q), want (\"\", \"\")", origin, dir)
	}
	// A terminal's local identifier can collide with a Persona leader ID.
	origin, dir = triage.LineOriginDirection(ctx, st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelTerminal), MachineID: "box", SessionID: "lead-a",
	})
	if origin != "" || dir != "" {
		t.Fatalf("terminal ID collision invented ownership: (%q, %q)", origin, dir)
	}

}

func TestLineOriginDirectionOriginReadFailureKeepsDirection(t *testing.T) {
	st := originReadFailureSettings{memDirectionSettings{
		"assistant":                    json.RawMessage(`{"main":"main-chat","leaders":["lead-a"]}`),
		"assistant.directions":         json.RawMessage(`{"lead-a":{"name":"Platform"}}`),
		"assistant.direction_sessions": json.RawMessage(`{"[\"box\",\"coding-agent\"]":{"direction":"lead-a"}}`),
	}}
	origin, dir := triage.LineOriginDirection(t.Context(), st, db.OwnerUtteranceRow{
		Channel: string(modapi.OwnerUtteranceChannelPersona), MachineID: "box", SessionID: "coding-agent",
	})
	if origin != "" || dir != "lead-a" {
		t.Fatalf("origin read failure = (%q, %q), want (\"\", lead-a)", origin, dir)
	}
}
