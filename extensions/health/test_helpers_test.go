package main

import (
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
	"github.com/nwverse/persona-extensions/extensions/health/internal/healthtest"
)

var fixedNow = time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)

func newTestService(t *testing.T, registry *healthapi.Registry, access healthapi.Access) *service {
	t.Helper()
	return newService(Options{
		Registry: registry,
		Access:   access,
		Clock:    healthtest.NewClock(fixedNow),
	})
}

func uiRequest(lang, state, action string) *ext.UIRequest {
	return &ext.UIRequest{UIParams: wire.UIParams{
		Contribution: homeUI,
		Placement:    "nav_page",
		UIVersion:    6,
		Locale:       lang,
		State:        state,
		Action:       action,
	}}
}

func rowByKey(t *testing.T, view *wire.View, key string) *wire.Component {
	t.Helper()
	for si := range view.Sections {
		for ci := range view.Sections[si].Items {
			if view.Sections[si].Items[ci].Key == key {
				return &view.Sections[si].Items[ci]
			}
		}
	}
	t.Fatalf("row %q not found in %+v", key, view)
	return nil
}

func buttonWithID(view *wire.View, id string) *wire.Component {
	for si := range view.Sections {
		for ci := range view.Sections[si].Items {
			item := &view.Sections[si].Items[ci]
			if item.Action != nil && item.Action.ID == id {
				return item
			}
		}
	}
	return nil
}
