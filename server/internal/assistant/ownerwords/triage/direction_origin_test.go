package triage_test

import (
	"context"
	"encoding/json"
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

func TestLineOriginDirection(t *testing.T) {
	st := memDirectionSettings{
		"assistant":                    json.RawMessage(`{"main":"main-chat","leaders":["lead-a"]}`),
		"assistant.directions":         json.RawMessage(`{"lead-a":{"name":"Platform"}}`),
		"assistant.direction_sessions": json.RawMessage(`{"[\"box\",\"filed-sess\"]":{"direction":"lead-a"}}`),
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
