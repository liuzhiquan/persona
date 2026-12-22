package main

import (
	"context"
	"sync"

	"github.com/nwverse/persona/sdk/go/ext"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

const homeUI = "home"

// Options are the compile-time seams used by integration and tests. Production
// leaves them empty until the real feature slices and host capability checks
// are wired; in particular the default Access denies every write.
type Options struct {
	Registry *healthapi.Registry
	Access   healthapi.Access
	Clock    healthapi.Clock
}

type service struct {
	registry *healthapi.Registry
	access   healthapi.Access
	clock    healthapi.Clock

	mu        sync.RWMutex
	hubLocale string
}

func newService(options Options) *service {
	svc := &service{
		registry: options.Registry,
		access:   options.Access,
		clock:    options.Clock,
	}
	if svc.access == nil {
		svc.access = healthapi.NoAccess
	}
	if svc.clock == nil {
		svc.clock = healthapi.SystemClock{}
	}
	return svc
}

// Program builds the standalone Health program with only the home route.
func Program() ext.Program { return newService(Options{}).program() }

func (svc *service) program() ext.Program {
	return ext.Program{
		ID:       about.ID,
		Version:  about.Version,
		Manifest: manifest,
		Init:     svc.initialize,
		UI: map[string]ext.Page{
			homeUI: {Render: svc.render, Action: svc.action},
		},
	}
}

func (svc *service) initialize(_ context.Context, init *ext.Init, _ *ext.Hub) (map[string]any, error) {
	locale := ""
	if init != nil {
		locale = init.Hub.Locale
	}
	svc.mu.Lock()
	svc.hubLocale = locale
	svc.mu.Unlock()
	// No background loop, writer or hub call starts with this package root.
	return nil, nil
}

func (svc *service) hubLanguage() string {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	return svc.hubLocale
}
