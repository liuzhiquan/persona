package overviewoutline

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/ai"
	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

const maxRequestBytes = 256 * 1024

// host is what the assistant root lends the routes: its store, clock, the owner's language for model-facing output and
// the display names of directions ("" is the main conversation).
type host struct {
	store  func() any
	now    func() time.Time
	lang   func(context.Context) string
	labels func(context.Context) map[string]string
}

func (h host) OutlineStore() Store {
	if h.store == nil {
		return nil
	}
	st, _ := h.store().(Store)
	return st
}
func (h host) OutlineNow() time.Time                      { return h.now() }
func (h host) OutlineLanguage(ctx context.Context) string { return h.lang(ctx) }
func (h host) OutlineDirectionLabels(ctx context.Context) map[string]string {
	return h.labels(ctx)
}

// Register installs every outline route through the root's routing seam and returns the automatic extraction, a
// kernel module the root registers (trigger.go). base is the assistant's platform (its store, log and time zone, and
// the computers a turn is read through), lang the owner's language, labels the directions' display names, isMain and
// isLeader whether a conversation is the main conversation or a direction's leader conversation, and model the
// purpose's model (assistantwire.PurposeOverviewOutline).
func Register(handle func(string, http.HandlerFunc), base platform.Base, now func() time.Time,
	lang func(context.Context) string, labels func(context.Context) map[string]string,
	isMain, isLeader func(ctx context.Context, id string) bool, model func(purpose string) *ai.Client) *Trigger {
	h := host{store: func() any { return base.Store() }, now: now, lang: lang, labels: labels}
	handle(assistantwire.RouteOverviewOutline, listHandler(h))
	handle(assistantwire.RouteOverviewOutlineNodeAdd, func(w http.ResponseWriter, r *http.Request) {
		var in assistantwire.OutlineNodeAdd
		if !decode(w, r, &in) {
			return
		}
		out, err := Add(r.Context(), h.OutlineStore(), in, h.OutlineNow(), zoneOf(r))
		reply(w, out, err)
	})
	handle(assistantwire.RouteOverviewOutlineNodeEdit, func(w http.ResponseWriter, r *http.Request) {
		var in assistantwire.OutlineNodeEdit
		if !decode(w, r, &in) {
			return
		}
		out, err := Edit(r.Context(), h.OutlineStore(), r.PathValue("id"), in, h.OutlineNow())
		reply(w, out, err)
	})
	ack := func(on bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			out, err := Ack(r.Context(), h.OutlineStore(), r.PathValue("id"), on, h.OutlineNow())
			reply(w, out, err)
		}
	}
	handle(assistantwire.RouteOverviewOutlineNodeAck, ack(true))
	handle(assistantwire.RouteOverviewOutlineNodeUnack, ack(false))
	clear := func(on bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			n, err := SetCleared(r.Context(), h.OutlineStore(), r.PathValue("id"), on, h.OutlineNow())
			reply(w, map[string]int64{"changed": n}, err)
		}
	}
	handle(assistantwire.RouteOverviewOutlineNodeClear, clear(true))
	handle(assistantwire.RouteOverviewOutlineNodeRestore, clear(false))
	handle(assistantwire.RouteOverviewOutlineClearRead, func(w http.ResponseWriter, r *http.Request) {
		var in assistantwire.OutlineClearRead
		if !decode(w, r, &in) {
			return
		}
		var direction *string
		if in.DirectionID != nil {
			d := strings.TrimSpace(string(*in.DirectionID))
			direction = &d
		}
		n, err := ClearRead(r.Context(), h.OutlineStore(), direction, h.OutlineNow())
		reply(w, map[string]int64{"cleared": n}, err)
	})
	handle(assistantwire.RouteOverviewOutlineIngest, func(w http.ResponseWriter, r *http.Request) {
		var in assistantwire.OutlineIngest
		if !decode(w, r, &in) {
			return
		}
		out, err := Ingest(r.Context(), h.OutlineStore(), in, h.OutlineNow(), zoneOf(r))
		reply(w, out, err)
	})
	handle(assistantwire.RouteOverviewOutlinePromptGet, func(w http.ResponseWriter, r *http.Request) {
		scope := normalizeScope(r.URL.Query().Get("scope"))
		out, err := PromptConfig(r.Context(), h.OutlineStore(), scope, h.OutlineLanguage(r.Context()), labelOf(r.Context(), h, scope))
		reply(w, out, err)
	})
	handle(assistantwire.RouteOverviewOutlinePromptPut, func(w http.ResponseWriter, r *http.Request) {
		var in assistantwire.OutlinePromptConfig
		if !decode(w, r, &in) {
			return
		}
		if err := PutPromptConfig(r.Context(), h.OutlineStore(), in, h.OutlineNow()); err != nil {
			reply(w, nil, err)
			return
		}
		scope := normalizeScope(in.Scope)
		out, err := PromptConfig(r.Context(), h.OutlineStore(), scope, h.OutlineLanguage(r.Context()), labelOf(r.Context(), h, scope))
		reply(w, out, err)
	})
	handle(assistantwire.RouteOverviewOutlinePromptDelete, func(w http.ResponseWriter, r *http.Request) {
		scope := normalizeScope(r.URL.Query().Get("scope"))
		if err := ResetPromptConfig(r.Context(), h.OutlineStore(), scope); err != nil {
			reply(w, nil, err)
			return
		}
		out, err := PromptConfig(r.Context(), h.OutlineStore(), scope, h.OutlineLanguage(r.Context()), labelOf(r.Context(), h, scope))
		reply(w, out, err)
	})
	return newTrigger(base, now, lang, labels, isMain, isLeader, func() JSONModel {
		if model == nil {
			return nil
		}
		return model(assistantwire.PurposeOverviewOutline)
	})
}

func labelOf(ctx context.Context, h host, direction string) string {
	if direction == assistantwire.OutlinePromptScopeGlobal {
		return ""
	}
	if l := h.OutlineDirectionLabels(ctx)[direction]; l != "" {
		return l
	}
	return direction
}

// listHandler answers GET /overview-outline?direction_id=&group_by=direction|day&view=&tz=. direction_id present
// (even empty, the main conversation) narrows to one direction; absent reads every direction.
func listHandler(h host) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st := h.OutlineStore()
		if st == nil {
			reply(w, nil, ErrStoreUnavailable)
			return
		}
		q := r.URL.Query()
		var direction *string
		if q.Has("direction_id") {
			d := strings.TrimSpace(q.Get("direction_id"))
			direction = &d
		}
		rows, err := st.ListOutlineNodes(r.Context(), direction)
		if err != nil {
			reply(w, nil, err)
			return
		}
		labels := h.OutlineDirectionLabels(r.Context())
		ans := build(rows, query{Direction: direction, GroupBy: q.Get("group_by"), View: q.Get("view"), Now: h.OutlineNow(),
			Zone: zoneOf(r), Label: func(id string) string { return labels[id] }})
		w.Header().Set("Cache-Control", "no-store")
		apierr.WriteJSON(w, ans)
	}
}

// zoneOf reads the caller's IANA time zone (tz query); an unknown or missing zone is UTC.
func zoneOf(r *http.Request) *time.Location {
	if name := strings.TrimSpace(r.URL.Query().Get("tz")); name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.UTC
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) || dec.Decode(&struct{}{}) != io.EOF {
		apierr.WriteCode(w, http.StatusBadRequest, "overview_outline_invalid", errors.New("invalid outline request body"))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any, err error) {
	switch {
	case err == nil:
		apierr.WriteJSON(w, v)
	case errors.Is(err, ErrInvalid), errors.Is(err, db.ErrInvalidOutlineNode):
		apierr.WriteCode(w, http.StatusBadRequest, "overview_outline_invalid", err)
	case errors.Is(err, db.ErrOutlineNodeNotFound):
		apierr.WriteCode(w, http.StatusNotFound, "overview_outline_not_found", err)
	case errors.Is(err, ErrStoreUnavailable):
		apierr.WriteCode(w, http.StatusServiceUnavailable, "overview_outline_store_unavailable", err)
	default:
		apierr.Write(w, http.StatusInternalServerError, err)
	}
}
