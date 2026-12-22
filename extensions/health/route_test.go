package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
	"github.com/nwverse/persona-extensions/extensions/health/internal/healthtest"
)

func TestRouteContractFixtures(t *testing.T) {
	for _, tc := range healthtest.RouteCases() {
		t.Run(tc.Name, func(t *testing.T) {
			route, err := healthapi.ParseRoute(tc.State)
			if tc.Invalid {
				if !errors.Is(err, healthapi.ErrInvalidState) {
					t.Fatalf("error = %v, want ErrInvalidState", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if route.Area != tc.Area || route.Page != tc.Page || route.Legacy != tc.Legacy {
				t.Fatalf("route = %+v, want area=%s page=%s legacy=%v", route, tc.Area, tc.Page, tc.Legacy)
			}
		})
	}
}

func TestRouteRejectsOversizedState(t *testing.T) {
	raw := `{"page":"intake","note":"` + strings.Repeat("x", healthapi.MaxStateBytes) + `"}`
	if _, err := healthapi.ParseRoute(raw); !errors.Is(err, healthapi.ErrInvalidState) {
		t.Fatalf("oversized state: %v", err)
	}
}

func TestRouteNavigationRoundTrip(t *testing.T) {
	for _, area := range healthapi.Areas() {
		state := healthapi.StateForArea(area)
		if len(state) == 0 || len(state) > healthapi.MaxStateBytes {
			t.Fatalf("%s state length %d", area, len(state))
		}
		route, err := healthapi.ParseRoute(state)
		if err != nil || route.Area != area {
			t.Fatalf("%s: route=%+v err=%v", area, route, err)
		}
	}
	if state := healthapi.StateForArea(healthapi.AreaHome); state != "" {
		t.Fatalf("home state = %q, want empty", state)
	}
}

func TestRegistryRejectsUnknownAndDuplicateAreas(t *testing.T) {
	registry := healthapi.NewRegistry()
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaHome}); err == nil {
		t.Fatal("home must not be a registered feature")
	}
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaID("bogus")}); err == nil {
		t.Fatal("unknown area accepted")
	}
	feature := healthapi.Feature{Area: healthapi.AreaIntake}
	if err := registry.Register(feature); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(feature); !errors.Is(err, healthapi.ErrDuplicateArea) {
		t.Fatalf("duplicate registration: %v", err)
	}
}
