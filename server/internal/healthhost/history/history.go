package history

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

const (
	defaultPageLimit = 200
	maxPageLimit     = 1000
	maxSampleTypes   = 200
)

type intakeStore interface {
	HealthIntakeChanges(context.Context, int64, int) ([]assistantwire.HealthIntakeRow, error)
}

type strengthStore interface {
	HealthStrengthHistory(context.Context, int64, int) ([]assistantwire.HealthStrengthHistoryRow, error)
}

type sampleStore interface {
	HealthArchiveChanges(context.Context, assistantwire.HealthArchiveSeq, int, []assistantwire.HealthArchiveSampleType) (assistantwire.HealthArchiveChanges, error)
}

type feedQuery struct {
	after int64
	limit int
	types []assistantwire.HealthArchiveSampleType
}

type feedPage[T any] struct {
	changes   []T
	next      string
	hasMore   bool
	highWater string
}

type feedFetch[T any] func(context.Context, int64, int) (feedPage[T], error)

type pageBody[T any] struct {
	Changes   []T    `json:"changes"`
	Next      string `json:"next"`
	HasMore   bool   `json:"has_more"`
	HighWater string `json:"high_water,omitempty"`
}

// Routes mounts the host-owned history entry. store returns the manager's current store (nil without a database);
// each dataset asserts only its own narrow read interface, so a missing store affects only that dataset.
func Routes(handle func(string, http.HandlerFunc), store func() any) {
	h := &handler{store: store}
	handle(assistantwire.RouteHealthHistoryIntake, h.intake(false))
	handle(assistantwire.RouteHealthHistoryIntakeExport, h.intake(true))
	handle(assistantwire.RouteHealthHistoryStrength, h.strength(false))
	handle(assistantwire.RouteHealthHistoryStrengthExport, h.strength(true))
	handle(assistantwire.RouteHealthHistorySamples, h.samples(false))
	handle(assistantwire.RouteHealthHistorySamplesExport, h.samples(true))
}

type handler struct {
	store func() any
}

func (h *handler) current() any {
	if h.store == nil {
		return nil
	}
	return h.store()
}

func (h *handler) intake(export bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !ownerReader(r) {
			denied(w, false)
			return
		}
		q, ok := parseQuery(r, false)
		if !ok {
			invalidQuery(w, false)
			return
		}
		st, ok := h.current().(intakeStore)
		if !ok {
			unavailable(w, false)
			return
		}
		fetch := func(ctx context.Context, after int64, limit int) (feedPage[assistantwire.HealthIntakeRow], error) {
			rows, err := st.HealthIntakeChanges(ctx, after, limit+1)
			if err != nil {
				return feedPage[assistantwire.HealthIntakeRow]{}, err
			}
			return int64Page(rows, after, limit, func(v assistantwire.HealthIntakeRow) int64 { return v.Seq }), nil
		}
		if export {
			streamExport(w, r, "intake", q, fetch)
			return
		}
		servePage(w, r, q, fetch, false)
	}
}

func (h *handler) strength(export bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !ownerReader(r) {
			denied(w, false)
			return
		}
		q, ok := parseQuery(r, false)
		if !ok {
			invalidQuery(w, false)
			return
		}
		st, ok := h.current().(strengthStore)
		if !ok {
			unavailable(w, false)
			return
		}
		fetch := func(ctx context.Context, after int64, limit int) (feedPage[assistantwire.HealthStrengthHistoryRow], error) {
			rows, err := st.HealthStrengthHistory(ctx, after, limit+1)
			if err != nil {
				return feedPage[assistantwire.HealthStrengthHistoryRow]{}, err
			}
			return int64Page(rows, after, limit, func(v assistantwire.HealthStrengthHistoryRow) int64 { return v.Seq }), nil
		}
		if export {
			streamExport(w, r, "strength", q, fetch)
			return
		}
		servePage(w, r, q, fetch, false)
	}
}

func (h *handler) samples(export bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sampleReader(r) {
			denied(w, true)
			return
		}
		q, ok := parseQuery(r, true)
		if !ok {
			invalidQuery(w, true)
			return
		}
		st, ok := h.current().(sampleStore)
		if !ok {
			unavailable(w, true)
			return
		}
		fetch := func(ctx context.Context, after int64, limit int) (feedPage[assistantwire.HealthArchiveSample], error) {
			page, err := st.HealthArchiveChanges(ctx, assistantwire.HealthArchiveSeq(after), limit, q.types)
			if err != nil {
				return feedPage[assistantwire.HealthArchiveSample]{}, err
			}
			next, err := strconv.ParseInt(page.Next, 10, 64)
			if err != nil || next < after {
				return feedPage[assistantwire.HealthArchiveSample]{}, fmt.Errorf("invalid archive cursor %q", page.Next)
			}
			changes := page.Changes
			if changes == nil {
				changes = []assistantwire.HealthArchiveSample{}
			}
			return feedPage[assistantwire.HealthArchiveSample]{changes: changes, next: page.Next, hasMore: page.HasMore, highWater: page.HighWater}, nil
		}
		if export {
			streamExport(w, r, "samples", q, fetch)
			return
		}
		servePage(w, r, q, fetch, true)
	}
}

// int64Page applies the limit+1 rows read by the intake and strength stores and derives the next cursor from the
// last returned sequence. An empty page keeps the caller's cursor, so a poll can reuse it.
func int64Page[T any](rows []T, after int64, limit int, seq func(T) int64) feedPage[T] {
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	if rows == nil {
		rows = []T{}
	}
	next := after
	if len(rows) > 0 {
		next = seq(rows[len(rows)-1])
	}
	return feedPage[T]{changes: rows, next: strconv.FormatInt(next, 10), hasMore: hasMore}
}

func servePage[T any](w http.ResponseWriter, r *http.Request, q feedQuery, fetch feedFetch[T], samples bool) {
	page, err := fetch(r.Context(), q.after, q.limit)
	if err != nil {
		// The caller has already checked the store; a query failure is not a missing record.
		unavailable(w, samples)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	apierr.WriteJSON(w, pageBody[T]{Changes: page.changes, Next: page.next, HasMore: page.hasMore, HighWater: page.highWater})
}

func streamExport[T any](w http.ResponseWriter, r *http.Request, dataset string, q feedQuery, fetch feedFetch[T]) {
	ctx := r.Context()
	after := q.after
	// Fetch before writing headers so the first database failure can still be a normal 503.
	page, err := fetch(ctx, after, q.limit)
	if err != nil {
		unavailable(w, dataset == "samples")
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/x-ndjson; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Disposition", `attachment; filename="health-`+dataset+`-history.ndjson"`)
	w.WriteHeader(http.StatusOK)
	encoder := json.NewEncoder(w)
	for {
		for i := range page.changes {
			if err := encoder.Encode(page.changes[i]); err != nil {
				return
			}
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		if !page.hasMore {
			return
		}
		next, err := strconv.ParseInt(page.next, 10, 64)
		if err != nil || next <= after {
			return
		}
		after = next
		page, err = fetch(ctx, after, q.limit)
		if err != nil {
			return
		}
	}
}

func parseQuery(r *http.Request, samples bool) (feedQuery, bool) {
	q := feedQuery{after: 0, limit: defaultPageLimit}
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return q, false
		}
		q.after = n
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxPageLimit {
			return q, false
		}
		q.limit = n
	}
	if samples && r.URL.Query().Has("types") {
		raw := r.URL.Query().Get("types")
		if raw == "" {
			return q, false
		}
		for _, part := range strings.Split(raw, ",") {
			of := assistantwire.HealthArchiveSampleType(strings.TrimSpace(part))
			if !of.Valid() || len(q.types) >= maxSampleTypes {
				return q, false
			}
			q.types = append(q.types, of)
		}
	}
	return q, true
}

// ownerReader accepts only a full device credential (or an in-process request without a role). Answer-only,
// read-only, scoped and extension credentials are refused even when they hold another Health scope.
func ownerReader(r *http.Request) bool {
	role, present, valid := assistantwire.SingleRoleHeader(r)
	if !valid || r.Header.Get(assistantwire.ExtensionHeader) != "" {
		return false
	}
	return !present || role == "full"
}

// sampleReader mirrors the archive's reader boundary: a full credential, or a scoped device/extension whose hub
// route authorization required health.archive.read. The manager never treats this as permission for intake or
// strength because those handlers use ownerReader and are separate route patterns.
func sampleReader(r *http.Request) bool {
	role, present, valid := assistantwire.SingleRoleHeader(r)
	if !valid {
		return false
	}
	if !present {
		return r.Header.Get(assistantwire.ExtensionHeader) == ""
	}
	switch role {
	case "full", "scoped", "extension":
		return true
	default:
		return false
	}
}

func denied(w http.ResponseWriter, samples bool) {
	if samples {
		apierr.WriteCode(w, http.StatusForbidden, "permission_denied", i18n.Err("assistant-health_archive.forbidden"))
		return
	}
	apierr.WriteCode(w, http.StatusForbidden, "permission_denied", i18n.Err("assistant-health_intake.forbidden"))
}

func invalidQuery(w http.ResponseWriter, samples bool) {
	if samples {
		apierr.WriteCode(w, http.StatusBadRequest, "invalid_health_archive_query", i18n.Err("assistant-health_archive.invalid_query"))
		return
	}
	apierr.WriteCode(w, http.StatusBadRequest, "invalid_health_history_query", i18n.Err("assistant-health_intake.invalid_query"))
}

func unavailable(w http.ResponseWriter, samples bool) {
	if samples {
		apierr.WriteCode(w, http.StatusServiceUnavailable, "health_archive_unavailable", i18n.Err("assistant-health_archive.unavailable"))
		return
	}
	apierr.WriteCode(w, http.StatusServiceUnavailable, "health_history_unavailable", i18n.Err("assistant-health_intake.unavailable"))
}
