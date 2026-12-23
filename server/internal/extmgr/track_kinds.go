package extmgr

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/nwverse/persona/server/internal/assistant/exttools"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extension"
)

// DomainTrackKinds returns the enabled extensions' declarative track kinds.
// The assistant validates their configurations before applying them. Disabled
// and removed contributions disappear without deleting any track records.
func (h *Manager) DomainTrackKinds(ctx context.Context) ([]extension.TrackKindItem, error) {
	var out []extension.TrackKindItem
	for _, k := range h.domainTrackKinds() {
		out = append(out, k.TrackKindItem)
	}
	return out, nil
}

// domainTrackKind is a contributed kind with the extension that contributes it: the hub's word, never the manifest's
// (TrackKindItem takes no such field), so the assistant can tell the conversations that kind's own extension opens in
// one of its spaces from those any other extension opens (assistant/track_space_md.go spaceStateRefusal).
type domainTrackKind struct {
	extension.TrackKindItem
	Extension string `json:"extension"`
	// Installation is the live installation generation the host pins when a track is created from this kind. A
	// reinstall of the same public id gets a different value and cannot inherit the space.
	Installation string `json:"installation,omitempty"`
}

func (h *Manager) domainTrackKinds() []domainTrackKind {
	if h.extensions == nil || h.extensions.reg == nil {
		return nil
	}
	var out []domainTrackKind
	for _, p := range h.extensions.reg.List() {
		if p.Record.Enabled && p.Problem == "" && p.Manifest != nil {
			installation := ""
			if !p.Record.InstalledAt.IsZero() {
				installation = db.ExtensionInstallationScope(p.Record.StorageKey(), p.Record.InstalledAt)
			}
			for _, item := range p.Manifest.TrackKinds() {
				out = append(out, domainTrackKind{TrackKindItem: item, Extension: p.Record.ID, Installation: installation})
			}
		}
	}
	return out
}

// DomainTrackKindsJSON is the small in-process seam used by the assistant: each kind with the extension that
// contributes it.
func (h *Manager) DomainTrackKindsJSON(context.Context) (json.RawMessage, error) {
	if !h.startedNow() {
		return nil, errAssistantOffline
	}
	return json.Marshal(h.domainTrackKinds())
}

// spaceRecordAllows is the manager's single authoritative space-binding decision. The expected installation scope
// contains the stable storage identity and the exact installation generation, so uninstall/reinstall, a renamed
// package, a disabled or unhealthy runtime, a revoked spaces grant, or a removed/disabled kind fails closed.
func spaceRecordAllows(record extension.Record, binding exttools.SpaceBinding) bool {
	if !binding.Valid() || record.ID != binding.Extension() || !record.Enabled || record.InstalledAt.IsZero() {
		return false
	}
	if db.ExtensionInstallationScope(record.StorageKey(), record.InstalledAt) != binding.Installation() {
		return false
	}
	return slices.Contains(record.Granted.Hub, extension.ScopeSpaces)
}

func (h *Manager) verifiedSpaceExtension(binding exttools.SpaceBinding) (*extension.Extension, bool) {
	if h.extensions == nil || h.extensions.reg == nil || !binding.Valid() {
		return nil, false
	}
	p := h.extensions.reg.SnapshotExact(binding.Extension())
	if p == nil || p.Problem != "" || p.Manifest == nil || !spaceRecordAllows(p.Record, binding) {
		return nil, false
	}
	if !slices.ContainsFunc(p.Manifest.TrackKinds(), func(item extension.TrackKindItem) bool { return item.ID == binding.Kind() }) {
		return nil, false
	}
	return p, true
}

// VerifySpaceExtension verifies a host session action against the space's pinned installation.
func (h *Manager) VerifySpaceExtension(_ context.Context, binding exttools.SpaceBinding) bool {
	_, ok := h.verifiedSpaceExtension(binding)
	return ok
}

// ExtensionSpaceTool reports whether name is currently offered by the exact verified installation pinned by binding.
// Tool offer resolution applies the contribution switch, shadowing and memory-source exclusions as every other call.
func (h *Manager) ExtensionSpaceTool(name string, binding exttools.SpaceBinding) bool {
	t, ok := h.offered(context.Background(), name, true)
	return ok && spaceOfferAllows(t, binding)
}

func spaceOfferAllows(t offeredTool, binding exttools.SpaceBinding) bool {
	return t.ext != nil && spaceRecordAllows(t.ext.Record, binding) &&
		slices.ContainsFunc(t.ext.Manifest.TrackKinds(), func(item extension.TrackKindItem) bool {
			return item.ID == binding.Kind()
		})
}

// ExtensionSpaceBoundTool reports whether name belongs to an extension that currently contributes a space kind. Such
// a tool is a space product, not a main-chat or coding-Agent tool.
func (h *Manager) ExtensionSpaceBoundTool(name string) bool {
	t, ok := h.offered(context.Background(), name, true)
	return ok && t.ext != nil && len(t.ext.Manifest.TrackKinds()) > 0
}
