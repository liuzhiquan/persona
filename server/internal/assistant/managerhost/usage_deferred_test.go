package managerhost

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/devicewire"
)

type deferredUsageService struct {
	owner    devicewire.UsageOwner
	err      error
	ctx      context.Context
	sessions map[string][]string
}

func (s *deferredUsageService) usageOwners(ctx context.Context, sessions map[string][]string) (devices.UsageOwnerLookup, error) {
	// Accessing the receiver makes a prematurely captured nil method value fail.
	s.ctx, s.sessions = ctx, sessions
	if s.err != nil {
		return nil, s.err
	}
	return func(string, string, int64) devicewire.UsageOwner { return s.owner }, nil
}

func TestDeferredUsageOwnersReadsInitializedService(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scope := map[string][]string{"box": {"worker"}}
	var svc *deferredUsageService
	callback := DeferredUsageOwners(&svc, (*deferredUsageService).usageOwners)
	// The callback exists before the service, but an early report is recoverable.
	if lookup, err := callback(ctx, scope); lookup != nil || err == nil {
		t.Fatalf("uninitialized callback = (%v, %v), want nil lookup and error", lookup != nil, err)
	}
	svc = &deferredUsageService{owner: devicewire.UsageOwner{DirectionID: "direction-a", Role: devicewire.UsageWorker}}
	lookup, err := callback(ctx, scope)
	if err != nil || lookup == nil {
		t.Fatalf("initialized callback: %v", err)
	}
	if got := lookup("box", "worker", 60); got != svc.owner {
		t.Fatalf("owner = %+v, want %+v", got, svc.owner)
	}
	if svc.ctx != ctx || !reflect.DeepEqual(svc.sessions, scope) {
		t.Fatalf("lost context or session scope: %+v", svc)
	}
	// Reading the slot on every invocation also avoids binding the first instance.
	svc = &deferredUsageService{err: errors.New("membership unavailable")}
	if lookup, err := callback(ctx, scope); lookup != nil || !errors.Is(err, svc.err) {
		t.Fatalf("replacement service error = (%v, %v)", lookup != nil, err)
	}
	if lookup, err := DeferredUsageOwners[deferredUsageService](nil, (*deferredUsageService).usageOwners)(ctx, scope); lookup != nil || err == nil {
		t.Fatalf("missing service slot = (%v, %v)", lookup != nil, err)
	}
}
