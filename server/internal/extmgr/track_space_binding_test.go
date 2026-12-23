package extmgr

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/exttools"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extension"
)

func spaceBindingFixture() (extension.Record, exttools.SpaceBinding) {
	installed := time.Date(2026, 12, 23, 1, 2, 3, 0, time.UTC)
	record := extension.Record{
		ID: "healthx", Enabled: true, InstalledAt: installed,
		Granted: extension.Permissions{Hub: []string{extension.ScopeSpaces}},
	}
	binding := exttools.NewSpaceBinding(
		"qa-space", "qaspace", record.ID,
		db.ExtensionInstallationScope(record.StorageKey(), installed),
	)
	return record, binding
}

func spaceOfferFixture(record extension.Record) offeredTool {
	manifest := &extension.Manifest{Contributes: map[string]json.RawMessage{
		"track_kinds": json.RawMessage(`[{"id":"qaspace","title":"QA space","config":{"schema":1}}]`),
	}}
	return offeredTool{ext: &extension.Extension{Record: record, Manifest: manifest}}
}

func TestSpaceBindingGenerationGrantAndKind(t *testing.T) {
	record, binding := spaceBindingFixture()
	tool := spaceOfferFixture(record)
	scope := mcpCallScope{marked: true, known: true, space: binding.Space(), binding: connector.SpaceBinding(binding)}
	if !scope.allows(tool, true) {
		t.Fatal("the verified binding did not allow the offered space tool")
	}
	if scope.allows(tool, false) {
		t.Fatal("a coding Agent must never receive a space-kind tool")
	}
	main := scope
	main.main, main.space = true, ""
	if main.allows(tool, true) {
		t.Fatal("a space-kind tool must not run in main")
	}
	other := scope
	other.space = "other-space"
	if other.allows(tool, true) {
		t.Fatal("a binding carried into another space was accepted")
	}
	unknown := scope
	unknown.known = false
	if unknown.allows(tool, true) {
		t.Fatal("an unknown caller space was accepted")
	}

	for _, tc := range []struct {
		name   string
		mutate func(*offeredTool, *exttools.SpaceBinding)
	}{
		{"disabled", func(tool *offeredTool, _ *exttools.SpaceBinding) { tool.ext.Record.Enabled = false }},
		{"spaces grant revoked", func(tool *offeredTool, _ *exttools.SpaceBinding) { tool.ext.Record.Granted.Hub = nil }},
		{"reinstalled generation", func(tool *offeredTool, _ *exttools.SpaceBinding) {
			tool.ext.Record.InstalledAt = tool.ext.Record.InstalledAt.Add(time.Hour)
		}},
		{"same-name squatter", func(tool *offeredTool, _ *exttools.SpaceBinding) { tool.ext.Record.ID = "healthx-lookalike" }},
		{"kind removed", func(tool *offeredTool, _ *exttools.SpaceBinding) {
			tool.ext.Manifest.Contributes["track_kinds"] = json.RawMessage(`[]`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b := spaceBindingFixture()
			offered := spaceOfferFixture(r)
			tc.mutate(&offered, &b)
			if spaceOfferAllows(offered, b) {
				t.Fatal("invalid binding was accepted")
			}
		})
	}
}
