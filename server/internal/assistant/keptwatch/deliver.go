package keptwatch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/requestrole"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/rpc"
)

// DeliverHandler accepts only the owner's explicit request; apps never send relay text back.
func DeliverHandler(deliver func(context.Context, string) (int, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requestrole.Full(r) || r.Header.Get(assistantwire.ExtensionHeader) != "" {
			apierr.WriteCode(w, http.StatusForbidden, "full_access_required", errors.New("full access is required to deliver kept relays"))
			return
		}
		count, err := deliver(r.Context(), r.PathValue("id"))
		if err != nil {
			apierr.Call(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(assistantwire.RelaysDeliverReply{QueuedCount: count})
	}
}

// PromotionStore moves kept rows and the relay queue in the same revision-checked transaction.
type PromotionStore interface {
	PromoteRelayLater(context.Context, string, []int64, map[string]int64, map[string]any) (map[string]int64, bool, error)
}

// RelayRows plans the settings writes that store the relay state (relayrows.Book).
type RelayRows interface {
	Changes(head string, rev int64, value any) (expected map[string]int64, values map[string]any, done func(map[string]int64) int64, ok bool, err error)
}

// PromoteRelayLater commits the atomic relay-later promotion of persisted through store.
func PromoteRelayLater(ctx context.Context, store any, rows RelayRows, head, convID string, ids []int64, rev int64, persisted any) (int64, error) {
	ps, ok := store.(PromotionStore)
	if !ok {
		return 0, errors.New("atomic relay promotion unavailable")
	}
	conflict := &rpc.Error{Code: "conflict", Message: "relay queue changed; retry delivery"}
	expected, values, done, ok, err := rows.Changes(head, rev, persisted)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, conflict
	}
	revisions, saved, err := ps.PromoteRelayLater(ctx, convID, ids, expected, values)
	if err != nil {
		return 0, err
	}
	if !saved {
		return 0, conflict
	}
	return done(revisions), nil
}
