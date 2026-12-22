package publicshare

import (
	"context"
	"testing"

	"github.com/nwverse/persona/server/internal/db"
)

type registeredManagerHost struct {
	Host
	busErr error
}

func (h registeredManagerHost) BusIdentities(context.Context) ([]db.BusIdentity, error) {
	return nil, h.busErr
}

func (h registeredManagerHost) ManagerPresence(string) (connected, capable bool) {
	return true, true
}

// TestSharingIsRegisteredManagerStoreDistinction pins the fallback semantics: without a bus-identity store an
// online manager is registered via presence, while a present store is authoritative even when its roster is empty.
func TestSharingIsRegisteredManagerStoreDistinction(t *testing.T) {
	const managerID = "mgr-reg-fallback"
	ctx := context.Background()

	cases := []struct {
		name      string
		withStore bool
		want      bool
	}{
		{name: "no bus store falls back to online presence", want: true},
		{name: "empty bus roster is authoritative", withStore: true, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := registeredManagerHost{busErr: ErrNoBusStore}
			if tc.withStore {
				host.busErr = nil // a successful read of an empty roster is authoritative
			}
			s := NewSharing(host)
			if got := s.isRegisteredManager(ctx, managerID); got != tc.want {
				t.Fatalf("isRegisteredManager() = %v, want %v", got, tc.want)
			}
		})
	}
}
