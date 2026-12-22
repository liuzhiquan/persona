package inboxvisibility

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// TestHost exposes the existing component fake to the moved black-box dispatch tests.
type TestHost = fakeHost

// NewTestFake builds the component and its in-package test host.
func NewTestFake(t *testing.T, visibility *assistantwire.InboxVisibilityConfig) (*Component, *TestHost) {
	return newFake(t, visibility)
}

// Config returns the host's current configuration.
func (h *TestHost) Config() assistantwire.InboxConfig { return h.cfg }

// SetConfig replaces the host's current configuration.
func (h *TestHost) SetConfig(cfg assistantwire.InboxConfig) { h.cfg = cfg }

// Sources is the live tool-to-source map.
func (h *TestHost) Sources() map[string]string { return h.sources }

// Preflight is the live provider-preflight map.
func (h *TestHost) Preflight() map[string]bool { return h.preflight }
