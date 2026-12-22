package archive

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

const uiPageSize = 20

// maxOverviewTypes keeps the home overview comfortably below wire.ItemsMost
// even with its header, settings and navigation components. The change feed
// remains the way to reach types omitted from this list.
const maxOverviewTypes = 100

const (
	actionEnable  = "settings.enable"
	actionDisable = "settings.disable"
)

type pageState struct {
	Page           string `json:"page,omitempty"`
	Mode           string `json:"mode,omitempty"`
	Of             string `json:"type,omitempty"`
	Cursor         string `json:"cursor,omitempty"`
	After          int64  `json:"after,omitempty"`
	Batch          string `json:"batch,omitempty"`
	IncludeDeleted bool   `json:"include_deleted,omitempty"`
	Revision       int64  `json:"revision,omitempty"`
	// Seq accepts the earlier fixture/deep-link shape {page:"archive",seq:42}.
	Seq int64 `json:"seq,omitempty"`
}

func parsePageState(raw string) (pageState, error) {
	state := pageState{}
	if len(raw) > healthapi.MaxStateBytes {
		return state, healthapi.ErrInvalidState
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			return state, healthapi.ErrInvalidState
		}
	}
	switch state.Page {
	case "", "archive":
	case "archive.overview":
		state.Mode = defaultMode(state.Mode, "overview")
	case "archive.samples":
		state.Mode = defaultMode(state.Mode, "samples")
	case "archive.changes":
		state.Mode = defaultMode(state.Mode, "changes")
	case "archive.batch":
		state.Mode = defaultMode(state.Mode, "batch")
	default:
		return state, healthapi.ErrInvalidState
	}
	if state.Seq != 0 {
		if state.After == 0 {
			state.After = state.Seq
		}
		state.Seq = 0
		state.Mode = defaultMode(state.Mode, "changes")
	}
	state.Mode = defaultMode(state.Mode, "overview")
	switch state.Mode {
	case "overview", "samples", "changes", "batch":
	default:
		return state, healthapi.ErrInvalidState
	}
	if state.Of != "" && !SampleType(state.Of).Valid() {
		return state, healthapi.ErrInvalidState
	}
	if state.After < 0 || state.Revision < 0 {
		return state, healthapi.ErrInvalidState
	}
	if state.Cursor != "" {
		if len(state.Cursor) > 1024 {
			return state, healthapi.ErrInvalidState
		}
		if _, _, ok := ParseCursor(state.Cursor); !ok {
			return state, healthapi.ErrInvalidState
		}
	}
	if state.Batch != "" && !ValidBatchID(state.Batch) {
		return state, healthapi.ErrInvalidState
	}
	return state, nil
}

func defaultMode(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func encodePageState(state pageState) (string, error) {
	state.Page = "archive"
	state.Seq = 0
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(raw) > healthapi.MaxStateBytes {
		return "", healthapi.ErrInvalidState
	}
	return string(raw), nil
}

// WriteCapability maps only the explicit settings switch to the private
// archive write capability. Browsing, filtering, paging and batch-receipt
// lookup are read-only. Unknown actions report no write capability and do not
// mutate anything in Action.
func (a *Archive) WriteCapability(action string) (healthapi.Capability, bool) {
	if isWriteAction(action) {
		return healthapi.CapabilityArchiveWrite, true
	}
	return "", false
}

func isWriteAction(action string) bool {
	switch action {
	case actionEnable, actionDisable, "archive.enable", "archive.disable":
		return true
	default:
		return false
	}
}

func permissionError(lang string) *ext.Error {
	return &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: tr(lang, "toast.permission")}
}

func invalidError(lang, key string) *ext.Error {
	return &ext.Error{Code: "invalid_params", Message: tr(lang, key)}
}

// HealthStatus returns only aggregate counts and the explicit switch state.
func (a *Archive) HealthStatus(ctx context.Context, req healthapi.StatusRequest) (healthapi.Status, error) {
	status, err := a.Status(ctx)
	if err != nil {
		return healthapi.Status{}, err
	}
	lang := a.language(req.Locale)
	if !status.Enabled {
		return healthapi.Status{
			Ready:  true,
			Value:  tr(lang, "status.off"),
			Detail: tr(lang, "status.detail", "live", status.Live),
		}, nil
	}
	return healthapi.Status{
		Ready:  true,
		Value:  tr(lang, "status.on", "live", status.Live),
		Detail: tr(lang, "status.types", "types", len(status.Types)),
	}, nil
}

// Render draws the archive browser. Without archive write access the settings
// control is omitted and a final pass removes any write action from the view.
func (a *Archive) Render(ctx context.Context, req healthapi.PageRequest) (*wire.View, error) {
	if req.UIRequest == nil {
		req.UIRequest = &ext.UIRequest{}
	}
	state, err := parsePageState(req.State)
	if err != nil {
		return nil, err
	}
	lang := a.language(req.Locale)
	view, err := a.render(ctx, req, state, lang)
	if err != nil {
		return nil, err
	}
	if !req.Can(healthapi.CapabilityArchiveWrite) {
		stripWriteControls(view)
	}
	view.NoCache = true
	return view, nil
}

func (a *Archive) render(ctx context.Context, req healthapi.PageRequest, state pageState, lang string) (*wire.View, error) {
	if a.store == nil {
		return unavailableView(lang), nil
	}
	status, err := a.Status(ctx)
	if err != nil {
		return unavailableView(lang), nil
	}
	state.Revision = status.Revision
	encoded, err := encodePageState(state)
	if err != nil {
		return nil, err
	}
	location := requestLocation(req)
	view := &wire.View{
		Title:   tr(lang, "title"),
		State:   encoded,
		NoCache: true,
		Sections: []wire.Section{
			a.overviewSection(status, req.Can(healthapi.CapabilityArchiveWrite), lang),
		},
	}

	switch state.Mode {
	case "samples":
		section := a.samplesSection(ctx, state, location, lang)
		view.Sections = append(view.Sections, section)
	case "changes":
		section := a.changesSection(ctx, state, location, lang)
		view.Sections = append(view.Sections, section)
	case "batch":
		section := a.batchSection(ctx, state, lang)
		view.Sections = append(view.Sections, section)
	}
	view.Sections = append(view.Sections, a.navigationSection(state, lang))
	if state.Mode == "overview" && len(status.Types) > 0 {
		view.Sections = append(view.Sections, a.typesSection(status.Types, lang))
	}
	return view, nil
}

func (a *Archive) overviewSection(status Status, canWrite bool, lang string) wire.Section {
	items := []wire.Component{}
	if status.Enabled {
		items = append(items, wire.Component{
			Type:  "text",
			Text:  tr(lang, "overview.on", "live", status.Live, "deleted", status.Deleted),
			Style: "secondary",
		})
	} else {
		items = append(items, wire.Component{
			Type:  "text",
			Text:  tr(lang, "overview.off", "live", status.Live, "deleted", status.Deleted),
			Style: "secondary",
		})
	}
	items = append(items, wire.Component{Type: "text", Text: tr(lang, "overview.privacy"), Style: "caption"})
	if canWrite && a.settings != nil {
		if status.Enabled {
			items = append(items, wire.Component{
				Type:  "button",
				Title: tr(lang, "action.disable"),
				Action: &wire.Action{
					ID:      actionDisable,
					Confirm: tr(lang, "action.disable.confirm"),
				},
			})
		} else {
			items = append(items, wire.Component{
				Type:   "button",
				Title:  tr(lang, "action.enable"),
				Action: &wire.Action{ID: actionEnable},
			})
		}
	}
	return wire.Section{Key: "overview", Title: tr(lang, "overview.title"), Items: items}
}

func (a *Archive) typesSection(totals []TypeTotal, lang string) wire.Section {
	shown := min(len(totals), maxOverviewTypes)
	items := make([]wire.Component, 0, shown+1)
	for _, total := range totals[:shown] {
		items = append(items, wire.Component{
			Type:     "row",
			Key:      string(total.Of),
			Title:    string(total.Of),
			Subtitle: string(total.Class),
			Value:    tr(lang, "type.counts", "live", total.Live, "deleted", total.Deleted),
			Action: &wire.Action{
				ID:     "samples.open",
				Values: map[string]string{"type": string(total.Of)},
			},
		})
	}
	if remaining := len(totals) - shown; remaining > 0 {
		items = append(items, wire.Component{
			Type:  "text",
			Style: "caption",
			Text: tr(lang, "types.more",
				"shown", shown, "total", len(totals), "remaining", remaining),
		})
	}
	return wire.Section{Key: "types", Title: tr(lang, "types.title"), Items: items}
}

func (a *Archive) samplesSection(ctx context.Context, state pageState, location *time.Location, lang string) wire.Section {
	section := wire.Section{Key: "samples", Title: tr(lang, "samples.title")}
	if state.Of == "" {
		section.Items = []wire.Component{{Type: "text", Text: tr(lang, "samples.choose"), Style: "secondary"}}
		return section
	}
	page, err := a.Samples(ctx, SampleQuery{
		Of:             SampleType(state.Of),
		Cursor:         state.Cursor,
		Limit:          uiPageSize,
		IncludeDeleted: state.IncludeDeleted,
	})
	if err != nil {
		section.Items = []wire.Component{{Type: "text", Text: tr(lang, "error.unavailable"), Style: "secondary"}}
		return section
	}
	items := make([]wire.Component, 0, len(page.Samples)+2)
	if len(page.Samples) == 0 {
		items = append(items, wire.Component{Type: "text", Text: tr(lang, "samples.empty"), Style: "secondary"})
	}
	for _, sample := range page.Samples {
		items = append(items, sampleRow(sample, location, lang))
	}
	if page.HasMore {
		items = append(items, wire.Component{
			Type:   "button",
			Title:  tr(lang, "action.next"),
			Action: &wire.Action{ID: "samples.next", Values: map[string]string{"cursor": page.NextCursor}},
		})
	}
	toggleKey := "action.include_deleted"
	toggleAction := "samples.show_deleted"
	if state.IncludeDeleted {
		toggleKey = "action.live_only"
		toggleAction = "samples.live_only"
	}
	items = append(items, wire.Component{Type: "button", Title: tr(lang, toggleKey), Action: &wire.Action{ID: toggleAction}})
	section.Items = items
	return section
}

func sampleRow(sample Sample, location *time.Location, lang string) wire.Component {
	value := sampleValue(sample)
	subtitle := formatTime(sample.Start.Time(), location)
	if sample.SourceName != "" {
		if subtitle != "" {
			subtitle += " · "
		}
		subtitle += sample.SourceName
	}
	valueText := ""
	if sample.Op == OpDelete {
		valueText = tr(lang, "sample.deleted."+string(sample.Reason))
	}
	return wire.Component{
		Type:     "row",
		Key:      string(sample.UUID),
		Title:    value,
		Subtitle: subtitle,
		Value:    valueText,
	}
}

func sampleValue(sample Sample) string {
	switch {
	case sample.Value != nil:
		value := strconv.FormatFloat(*sample.Value, 'g', -1, 64)
		if sample.Unit != "" {
			return value + " " + sample.Unit
		}
		return value
	case sample.ValueLabel != "":
		return sample.ValueLabel
	default:
		return string(sample.Of)
	}
}

func (a *Archive) changesSection(ctx context.Context, state pageState, location *time.Location, lang string) wire.Section {
	section := wire.Section{Key: "changes", Title: tr(lang, "changes.title")}
	page, err := a.Changes(ctx, Seq(state.After), uiPageSize, nil)
	if err != nil {
		section.Items = []wire.Component{{Type: "text", Text: tr(lang, "error.unavailable"), Style: "secondary"}}
		return section
	}
	items := make([]wire.Component, 0, len(page.Changes)+1)
	if len(page.Changes) == 0 {
		items = append(items, wire.Component{Type: "text", Text: tr(lang, "changes.empty"), Style: "secondary"})
	}
	for _, change := range page.Changes {
		op := tr(lang, "change.upsert")
		if change.Op == OpDelete {
			op = tr(lang, "change.delete")
		}
		items = append(items, wire.Component{
			Type:     "row",
			Key:      strconv.FormatInt(int64(change.Seq), 10),
			Title:    string(change.Of),
			Subtitle: formatTime(change.ReceivedAt.Time(), location),
			Value:    op,
		})
	}
	after := page.Next
	titleKey := "action.refresh"
	if page.HasMore {
		titleKey = "action.next"
	}
	items = append(items, wire.Component{
		Type:   "button",
		Title:  tr(lang, titleKey),
		Action: &wire.Action{ID: "changes.next", Values: map[string]string{"after": after}},
	})
	section.Items = items
	return section
}

func (a *Archive) batchSection(ctx context.Context, state pageState, lang string) wire.Section {
	section := wire.Section{Key: "batch", Title: tr(lang, "batch.title")}
	items := []wire.Component{
		{Type: "text", Text: tr(lang, "batch.hint"), Style: "secondary"},
		{Type: "field", Name: "batch", Label: tr(lang, "field.batch"), Kind: "text", Value: state.Batch},
		{Type: "button", Title: tr(lang, "action.find"), Action: &wire.Action{ID: "batch.find", Submit: true}},
	}
	if state.Batch != "" {
		status, ok, err := a.Batch(ctx, BatchID(state.Batch))
		switch {
		case err != nil:
			items = append(items, wire.Component{Type: "text", Text: tr(lang, "error.unavailable"), Style: "secondary"})
		case !ok:
			items = append(items, wire.Component{Type: "text", Text: tr(lang, "batch.not_found"), Style: "secondary"})
		default:
			items = append(items,
				wire.Component{Type: "row", Title: tr(lang, "batch.received"), Value: formatTime(status.ReceivedAt.Time(), time.UTC)},
				wire.Component{Type: "text", Text: tr(lang, "batch.counts",
					"inserted", status.Inserted, "unchanged", status.Unchanged, "revised", status.Revised,
					"revived", status.Revived, "deleted", status.Deleted, "swept", status.Swept)},
				wire.Component{Type: "row", Title: tr(lang, "batch.reconcile"), Value: tr(lang, "reconcile."+string(status.Reconcile))},
			)
		}
	}
	section.Items = items
	return section
}

func (a *Archive) navigationSection(state pageState, lang string) wire.Section {
	items := []wire.Component{}
	if state.Mode != "changes" {
		items = append(items, wire.Component{Type: "button", Title: tr(lang, "action.changes"), Action: &wire.Action{ID: "changes.open"}})
	}
	if state.Mode != "batch" {
		items = append(items, wire.Component{Type: "button", Title: tr(lang, "action.batch"), Action: &wire.Action{ID: "batch.open"}})
	}
	if state.Mode != "overview" {
		items = append(items, wire.Component{Type: "button", Title: tr(lang, "action.overview"), Action: &wire.Action{ID: "archive.overview"}})
	}
	return wire.Section{Key: "navigation", Items: items}
}

func unavailableView(lang string) *wire.View {
	return &wire.View{
		Title:   tr(lang, "title"),
		NoCache: true,
		Sections: []wire.Section{{
			Key: "unavailable",
			Items: []wire.Component{
				{Type: "text", Text: tr(lang, "error.unavailable"), Style: "secondary"},
				{Type: "button", Title: tr(lang, "action.home"), Action: &wire.Action{ID: "home"}},
			},
		}},
	}
}

func requestLocation(req healthapi.PageRequest) *time.Location {
	if req.TZ != "" {
		if location, err := time.LoadLocation(req.TZ); err == nil {
			return location
		}
	}
	return time.UTC
}

func formatTime(value time.Time, location *time.Location) string {
	if value.IsZero() {
		return ""
	}
	if location == nil {
		location = time.UTC
	}
	return value.In(location).Format("2006-01-02 15:04")
}

func stripWriteControls(view *wire.View) {
	if view == nil {
		return
	}
	for i := range view.Sections {
		items := view.Sections[i].Items[:0]
		for _, component := range view.Sections[i].Items {
			if component.Action != nil && isWriteAction(component.Action.ID) {
				continue
			}
			if component.Control != nil && isWriteAction(component.Control.Action.ID) {
				component.Control = nil
			}
			actions := component.Actions[:0]
			for _, rowAction := range component.Actions {
				if !isWriteAction(rowAction.Action.ID) {
					actions = append(actions, rowAction)
				}
			}
			component.Actions = actions
			items = append(items, component)
		}
		view.Sections[i].Items = items
	}
}

// Action handles navigation and the explicit settings write. The access check
// is repeated here (the root also checks) so a direct caller cannot bypass it.
func (a *Archive) Action(ctx context.Context, req healthapi.PageRequest) (*wire.ActionResult, error) {
	if req.UIRequest == nil {
		req.UIRequest = &ext.UIRequest{}
	}
	lang := a.language(req.Locale)
	if capability, write := a.WriteCapability(req.Action); write && !req.Can(capability) {
		return nil, permissionError(lang)
	}
	state, err := parsePageState(req.State)
	if err != nil {
		return nil, err
	}

	toast := ""
	switch req.Action {
	case "", "archive.overview", "back", "home":
		state.Mode = "overview"
		state.Of, state.Cursor, state.Batch = "", "", ""
		state.After = 0
		state.IncludeDeleted = false
	case "changes.open":
		state.Mode = "changes"
		state.After = 0
		state.Cursor, state.Batch = "", ""
	case "changes.next":
		after, err := strconv.ParseInt(req.Values["after"], 10, 64)
		if err != nil || after < 0 {
			return nil, invalidError(lang, "error.query")
		}
		state.Mode = "changes"
		state.After = after
	case "batch.open":
		state.Mode = "batch"
		state.Batch = ""
	case "batch.find":
		id := strings.TrimSpace(req.Values["batch"])
		if !ValidBatchID(id) {
			return nil, invalidError(lang, "error.batch_id")
		}
		state.Mode = "batch"
		state.Batch = id
	case "samples.open":
		of := strings.TrimSpace(req.Values["type"])
		if !SampleType(of).Valid() {
			return nil, invalidError(lang, "error.query")
		}
		state.Mode = "samples"
		state.Of = of
		state.Cursor = ""
		state.After = 0
	case "samples.next":
		cursor := req.Values["cursor"]
		if _, _, ok := ParseCursor(cursor); !ok {
			return nil, invalidError(lang, "error.query")
		}
		state.Mode = "samples"
		state.Cursor = cursor
	case "samples.show_deleted":
		state.Mode = "samples"
		state.IncludeDeleted = true
		state.Cursor = ""
	case "samples.live_only":
		state.Mode = "samples"
		state.IncludeDeleted = false
		state.Cursor = ""
	case actionEnable, "archive.enable", actionDisable, "archive.disable":
		enabled := req.Action == actionEnable || req.Action == "archive.enable"
		settings, err := a.SetEnabled(ctx, state.Revision, enabled)
		switch {
		case errors.Is(err, ErrRevisionConflict):
			toast = tr(lang, "toast.conflict")
			state.Revision = settings.Revision
		case err != nil:
			return nil, err
		default:
			state.Revision = settings.Revision
			if enabled {
				toast = tr(lang, "toast.enabled")
			} else {
				toast = tr(lang, "toast.disabled")
			}
		}
	}

	view, err := a.render(ctx, req, state, lang)
	if err != nil {
		return nil, err
	}
	if !req.Can(healthapi.CapabilityArchiveWrite) {
		stripWriteControls(view)
	}
	return &wire.ActionResult{View: view, Toast: toast}, nil
}
