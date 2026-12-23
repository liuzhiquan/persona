package recordingext

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/livealgo"
	"github.com/nwverse/persona/server/extensions/recording/minutesalgo"
	"github.com/nwverse/persona/server/extensions/recording/sessionport"
	"github.com/nwverse/persona/server/extensions/recording/summarywriter"
)

const maxTodosBody = 64 << 10

func actionTodoID(prefix, recording string, version int, action string) string {
	h := sha256.Sum256([]byte(recording + "\x00" + strconv.Itoa(version) + "\x00" + action))
	return prefix + hex.EncodeToString(h[:8])
}

func minutesTodoID(recording string, version int, action string) string {
	return actionTodoID("todo_mtg_", recording, version, action)
}

func dayRecapTodoID(recording string, version int, action string) string {
	return actionTodoID("todo_day_", recording, version, action)
}

func (a *recordingAPI) handleMinutes(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	state, err := a.app.recordingState(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	if state.Meta == nil {
		writeMeetingRouteError(w, docwriter.ErrNotFound)
		return
	}
	if state.Meta.Trimmed() {
		writeAPIError(w, http.StatusConflict, "transcript_expired", "the recording transcript has expired")
		return
	}
	if a.app.summaries == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "service_unavailable", "summary writer is unavailable")
		return
	}
	day := state.Meta.Kind == "day"
	if day {
		err = a.app.summaries.ArmDayRecap(r.Context(), id)
	} else {
		err = a.app.summaries.ArmMinutes(r.Context(), id)
	}
	switch {
	case errors.Is(err, summarywriter.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, "not_found", "recording was not found")
		return
	case errors.Is(err, summarywriter.ErrTranscriptExpired):
		writeAPIError(w, http.StatusConflict, "transcript_expired", "the recording transcript has expired")
		return
	case errors.Is(err, summarywriter.ErrRecordingIncomplete):
		msg := "recording is not complete or has no transcript"
		if day {
			msg = "nothing of the day is transcribed yet"
		}
		writeAPIError(w, http.StatusConflict, "conflict", msg)
		return
	case errors.Is(err, summarywriter.ErrInvalidRequest):
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid minutes request")
		return
	case err != nil:
		writeAPIError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if a.app.background != nil {
		a.app.background.wakeUp()
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"state": "pending"})
}

type minutesTodosRequest struct {
	Version int      `json:"version"`
	Actions []string `json:"actions"`
}

type sourceTodoWire struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Notes     string     `json:"notes"`
	Done      bool       `json:"done"`
	DoneAt    *time.Time `json:"done_at,omitempty"`
	DueDate   string     `json:"due_date,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func sourceTodoOut(item *sessionport.SourceTodoItem, id string) sourceTodoWire {
	if item == nil {
		return sourceTodoWire{ID: id}
	}
	return sourceTodoWire{
		ID: item.ID, Title: item.Title, Notes: item.Notes, Done: item.Done, DoneAt: item.DoneAt,
		DueDate: item.DueDate, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
	}
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func todoTitle(who, what string) string {
	if who != "" {
		return who + ": " + what
	}
	return what
}

func actionNotes(base, by string) string {
	if by != "" {
		base += "\nDeadline as said: " + by
	}
	return base
}

func dateOnlyText(meta *docwriter.Meta) string {
	if meta == nil || meta.Writer == nil || meta.Kind != "meeting" || meta.Duration != 0 ||
		meta.StartedAt.IsZero() || (!meta.EndedAt.IsZero() && meta.EndedAt.After(meta.StartedAt)) {
		return ""
	}
	at := meta.StartedAt.UTC()
	if !at.Equal(at.Truncate(24 * time.Hour)) {
		return ""
	}
	return at.Format(time.DateOnly)
}

func zoneForMeta(meta *docwriter.Meta, fallback *time.Location) *time.Location {
	if meta != nil && meta.TZ != "" {
		if loc, err := time.LoadLocation(meta.TZ); err == nil {
			return loc
		}
	}
	if fallback != nil {
		return fallback
	}
	return time.UTC
}

func (a *recordingAPI) handleMinutesTodos(w http.ResponseWriter, r *http.Request) {
	if !requireTodoWriter(w, r) {
		return
	}
	raw, ok := readRawBody(w, r, maxTodosBody)
	if !ok {
		return
	}
	var req minutesTodosRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if len(req.Actions) == 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "at least one action is required")
		return
	}
	id := r.PathValue("id")
	state, err := a.app.recordingState(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	if state.Meta == nil {
		writeMeetingRouteError(w, docwriter.ErrNotFound)
		return
	}
	if a.app.summaries == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "service_unavailable", "summary writer is unavailable")
		return
	}
	if state.Meta.Kind == "day" {
		a.dayRecapTodosRoute(w, r, id, state.Meta, req)
		return
	}
	a.minutesTodosRoute(w, r, id, state.Meta, req)
}

func writeSummaryTodosError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, summarywriter.ErrMinutesStale):
		writeAPIError(w, http.StatusConflict, "minutes_stale", "the document changed since the shown version")
	case errors.Is(err, summarywriter.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, "not_found", "document was not found")
	case errors.Is(err, summarywriter.ErrTranscriptExpired):
		writeAPIError(w, http.StatusConflict, "transcript_expired", "the recording transcript has expired")
	default:
		writeAPIError(w, http.StatusServiceUnavailable, "service_unavailable", err.Error())
	}
}

type unknownAction struct{ id string }

func (u unknownAction) Error() string { return "no action item " + u.id }

func (a *recordingAPI) minutesTodosRoute(w http.ResponseWriter, r *http.Request, id string, meta *docwriter.Meta, req minutesTodosRequest) {
	doc, err := a.app.summaries.ReadMinutes(r.Context(), id)
	if err != nil {
		writeSummaryTodosError(w, err)
		return
	}
	if doc.Version != req.Version {
		writeSummaryTodosError(w, summarywriter.ErrMinutesStale)
		return
	}
	byID := map[string]summarywriter.MinutesAction{}
	for _, act := range doc.Actions {
		byID[act.ID] = act
	}
	for _, aid := range req.Actions {
		if _, ok := byID[aid]; !ok {
			writeAPIError(w, http.StatusNotFound, "not_found", "no action item "+aid)
			return
		}
	}
	loc := zoneForMeta(meta, a.app.zoneOr())
	dateOnly := dateOnlyText(meta)
	noteFor := func(act summarywriter.MinutesAction) string {
		var base string
		if dateOnly != "" {
			base = doc.Title + " · " + dateOnly
		} else {
			clock := meta.StartedAt.Add(time.Duration(act.At * float64(time.Second))).In(loc).Format("15:04:05")
			base = fmt.Sprintf("From the minutes of “%s” (%s), said at %s.", doc.Title, doc.When, clock)
		}
		return actionNotes(base, act.By)
	}
	out := make([]sourceTodoWire, 0, len(req.Actions))
	made := map[string]string{}
	byTask := map[string]string{}
	var makeErr error
	for _, aid := range dedupeStrings(req.Actions) {
		act := byID[aid]
		res, err := a.app.ensureSourceTodo(r.Context(), sessionport.EnsureSourceTodoRequest{
			SourceRef: id, Revision: req.Version, ItemKey: act.ID,
			Title: todoTitle(act.Who, act.What), Notes: noteFor(act), DueDate: act.DueDate,
			PriorTodoID: act.TodoID,
		})
		if err != nil {
			makeErr = err
			break
		}
		if res.State == sessionport.SourceTodoDeleted {
			continue
		}
		out = append(out, sourceTodoOut(res.Item, res.ID))
		made[act.ID] = res.ID
		byTask[minutesalgo.TodoKey(act.Who, act.What)] = res.ID
	}
	if makeErr != nil {
		if len(made) > 0 {
			_, _ = a.app.summaries.SetMinutesTodos(r.Context(), id, req.Version, made, byTask)
		}
		writeAPIError(w, http.StatusServiceUnavailable, "service_unavailable", makeErr.Error())
		return
	}
	updated, err := a.app.summaries.SetMinutesTodos(r.Context(), id, req.Version, made, byTask)
	if err != nil {
		writeSummaryTodosError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"todos": out, "minutes": updated})
}

func (a *recordingAPI) dayRecapTodosRoute(w http.ResponseWriter, r *http.Request, id string, meta *docwriter.Meta, req minutesTodosRequest) {
	rc, err := a.app.summaries.ReadRecap(r.Context(), id)
	if err != nil {
		writeSummaryTodosError(w, err)
		return
	}
	if rc.Version != req.Version {
		writeSummaryTodosError(w, summarywriter.ErrMinutesStale)
		return
	}
	byID := map[string]summarywriter.RecapAction{}
	for _, act := range rc.Actions {
		byID[act.ID] = act
	}
	for _, aid := range req.Actions {
		if _, ok := byID[aid]; !ok {
			writeAPIError(w, http.StatusNotFound, "not_found", "no action item "+aid)
			return
		}
	}
	loc := zoneForMeta(meta, a.app.zoneOr())
	day := rc.Day
	if day == "" {
		day = meta.Day
	}
	noteFor := func(act summarywriter.RecapAction) string {
		clock := meta.StartedAt.Add(time.Duration(act.At * float64(time.Second))).In(loc).Format("15:04")
		base := fmt.Sprintf("From the day recap of %s, said at %s.", day, clock)
		return actionNotes(base, act.By)
	}
	out := make([]sourceTodoWire, 0, len(req.Actions))
	confirmed := make([]summarywriter.RecapAction, 0, len(req.Actions))
	var makeErr error
	for _, aid := range dedupeStrings(req.Actions) {
		act := byID[aid]
		res, err := a.app.ensureSourceTodo(r.Context(), sessionport.EnsureSourceTodoRequest{
			SourceRef: id, Revision: req.Version, ItemKey: act.ID,
			Title: todoTitle(act.Who, act.What), Notes: noteFor(act), DueDate: act.DueDate,
			PriorTodoID: act.TodoID,
		})
		if err != nil {
			makeErr = err
			break
		}
		if res.State == sessionport.SourceTodoDeleted {
			continue
		}
		out = append(out, sourceTodoOut(res.Item, res.ID))
		next := act
		next.TodoID = res.ID
		confirmed = append(confirmed, next)
	}
	if makeErr != nil {
		if len(confirmed) > 0 {
			_, _ = a.app.summaries.SetDayRecapTodos(r.Context(), id, req.Version, confirmed)
		}
		writeAPIError(w, http.StatusServiceUnavailable, "service_unavailable", makeErr.Error())
		return
	}
	updated, err := a.app.summaries.SetDayRecapTodos(r.Context(), id, req.Version, confirmed)
	if err != nil {
		writeSummaryTodosError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"todos": out, "recap": updated})
}

// liveSegmentsForAnswer converts persisted live lines to the pure algorithm
// shape; kept here for small helper use.
func liveSegmentsForAnswer(in []docwriter.LiveSegment) []livealgo.Segment {
	out := make([]livealgo.Segment, len(in))
	for i, sg := range in {
		out[i] = livealgo.Segment{Start: sg.Start, End: sg.End, Text: sg.Text, Source: sg.Source}
	}
	return out
}

var _ = context.Background
var _ = strings.TrimSpace
