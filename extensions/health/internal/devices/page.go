package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

const (
	pageDevices  = "devices"
	pageTell     = "tell"
	pageWorkouts = "workouts"
)

const (
	actionDevicesOpen  = "devices.open"
	actionDevicesFetch = "devices.refresh"
	actionDeviceSelect = "devices.select"
	actionTellOpen     = "tell.open"
	actionTellDetail   = "tell.detail"
	actionTellNext     = "tell.next"
	actionTellBack     = "tell.back"
	actionTellRetry    = "tell.retry"
	actionWorkoutsOpen = "workouts.open"
	actionWorkoutOpen  = "workouts.detail"
	actionWorkoutNext  = "workouts.next"
	actionWorkoutBack  = "workouts.back"
	actionWorkoutFind  = "workouts.find"
)

type pageState struct {
	Page   string `json:"page,omitempty"`
	ID     string `json:"id,omitempty"`
	Cursor string `json:"cursor,omitempty"`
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
	case "", "device", pageDevices:
		state.Page = pageDevices
	case pageTell, "tell.receipt":
		state.Page = pageTell
	case pageWorkouts, "workouts.receipt":
		state.Page = pageWorkouts
	default:
		return state, healthapi.ErrInvalidState
	}
	if state.ID != "" && !validRoutingValue(state.ID, 128) {
		return state, healthapi.ErrInvalidState
	}
	if len(state.Cursor) > 1024 {
		return state, healthapi.ErrInvalidState
	}
	return state, nil
}

func encodePageState(state pageState) (string, error) {
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(raw) > healthapi.MaxStateBytes {
		return "", healthapi.ErrInvalidState
	}
	return string(raw), nil
}

// WriteCapability maps only explicit mutations to the private device write
// capability. Navigation, paging, receipt lookup and reconciliation are
// read-only. Unknown actions report no capability and do not mutate.
func (d *Devices) WriteCapability(action string) (healthapi.Capability, bool) {
	switch action {
	case actionDeviceSelect, actionTellRetry, "device.write", "devices.write":
		return healthapi.CapabilityDeviceWrite, true
	default:
		return "", false
	}
}

func isWriteAction(action string) bool {
	switch action {
	case actionDeviceSelect, actionTellRetry, "device.write", "devices.write":
		return true
	default:
		return false
	}
}

// Render draws one bounded page and validates the complete view before it
// reaches the host. With NoAccess, every write control is removed as a second
// line of defence behind the root's action gate.
func (d *Devices) Render(ctx context.Context, req healthapi.PageRequest) (*wire.View, error) {
	if req.UIRequest == nil {
		req.UIRequest = &ext.UIRequest{}
	}
	state, err := parsePageState(req.State)
	if err != nil {
		return nil, err
	}
	lang := d.language(req.Locale)
	view, err := d.render(ctx, req, state, lang)
	if err != nil {
		return nil, err
	}
	if !req.Can(healthapi.CapabilityDeviceWrite) {
		stripWriteControls(view, lang)
	}
	if err := validatePageView(view); err != nil {
		return nil, err
	}
	return view, nil
}

func (d *Devices) render(ctx context.Context, req healthapi.PageRequest, state pageState, lang string) (*wire.View, error) {
	encoded, err := encodePageState(state)
	if err != nil {
		return nil, err
	}
	view := &wire.View{Title: tr(lang, "title"), State: encoded, NoCache: true}
	switch state.Page {
	case pageTell:
		d.renderTell(ctx, view, state, lang, requestLocation(req))
	case pageWorkouts:
		d.renderWorkouts(ctx, view, state, lang, requestLocation(req))
	default:
		d.renderDevices(ctx, view, lang, requestLocation(req))
	}
	d.renderNavigation(view, state.Page, lang)
	return view, nil
}

func (d *Devices) renderDevices(ctx context.Context, view *wire.View, lang string, location *time.Location) {
	overview, err := d.Overview(ctx)
	availability := AvailabilityUnknown
	if err == nil {
		availability = overview.Availability
	}
	items := []wire.Component{
		{Type: "text", Key: "dev-availability", Text: tr(lang, "availability."+string(availability)), Style: "secondary"},
		{Type: "text", Key: "dev-privacy", Text: tr(lang, "devices.privacy"), Style: "caption"},
		{Type: "button", Key: "dev-refresh", Title: tr(lang, "action.refresh"), Action: &wire.Action{ID: actionDevicesFetch}},
	}
	view.Sections = append(view.Sections, wire.Section{Key: "dev-overview", Title: tr(lang, "devices.title"), Items: items})

	paired := []wire.Component{}
	if err != nil {
		paired = append(paired, unavailableText("dev-error", lang))
	} else if len(overview.Devices) == 0 {
		paired = append(paired, wire.Component{Type: "text", Key: "dev-none", Text: tr(lang, "device.none"), Style: "secondary"})
	} else {
		limit := min(len(overview.Devices), UIPageSize)
		for i, device := range overview.Devices[:limit] {
			name := strings.TrimSpace(device.Name)
			if name == "" {
				name = tr(lang, "device.unnamed")
			}
			subtitle := tr(lang, "device.offline")
			if device.Online {
				subtitle = tr(lang, "device.online")
			}
			subtitle += " · " + tr(lang, "permission."+string(device.Permission))
			subtitle += " · " + tr(lang, "device.types", "types", readableTypeCount(device.Types))
			value := tr(lang, "availability."+string(device.Availability()))
			if device.ID == overview.SelectedID {
				value = tr(lang, "device.selected")
			}
			paired = append(paired, wire.Component{
				Type: "row", Key: fmt.Sprintf("dev-row-%d", i), Title: name, Subtitle: subtitle, Value: value,
			})
			if device.ID != overview.SelectedID {
				paired = append(paired, wire.Component{
					Type: "button", Key: fmt.Sprintf("dev-select-%d", i),
					Title:  tr(lang, "device.select"),
					Action: &wire.Action{ID: actionDeviceSelect, Values: map[string]string{"device": device.ID}},
				})
			}
		}
		if len(overview.Devices) > limit {
			paired = append(paired, wire.Component{Type: "text", Key: "dev-more", Text: tr(lang, "device.more"), Style: "caption"})
		}
	}
	view.Sections = append(view.Sections, wire.Section{Key: "dev-list", Title: tr(lang, "devices.title"), Items: paired})

	if availability.Ready() && overview.SelectedID != "" {
		summaries := []wire.Component{}
		page, readErr := d.Summaries(ctx, Query{Limit: 6, Start: d.now().Add(-24 * time.Hour), End: d.now()})
		switch {
		case readErr != nil:
			summaries = append(summaries, unavailableText("dev-summary-error", lang))
		case len(page.Items) == 0:
			summaries = append(summaries, wire.Component{Type: "text", Key: "dev-summary-empty", Text: tr(lang, "summaries.empty"), Style: "secondary"})
		default:
			for i, summary := range page.Items {
				title := tr(lang, "type."+string(summary.Type))
				value := formatMeasurement(summary.Value, summary.Unit)
				summaries = append(summaries, wire.Component{
					Type: "row", Key: fmt.Sprintf("dev-summary-%d", i), Title: title, Value: value,
					Subtitle: formatTime(summary.Start, location) + " – " + formatTime(summary.End, location),
				})
			}
		}
		view.Sections = append(view.Sections, wire.Section{Key: "dev-summaries", Title: tr(lang, "summaries.title"), Items: summaries})
	}
}

func readableTypeCount(types []TypeSupport) int {
	count := 0
	for _, support := range types {
		if support.Read && support.Type.Valid() {
			count++
		}
	}
	return count
}

func formatMeasurement(value float64, unit string) string {
	number := strconv.FormatFloat(value, 'g', -1, 64)
	if unit == "" {
		return number
	}
	return number + " " + unit
}

func (d *Devices) renderTell(ctx context.Context, view *wire.View, state pageState, lang string, location *time.Location) {
	counts, err := d.tells.Counts(ctx)
	if err != nil {
		view.Sections = append(view.Sections, wire.Section{Key: "tell-overview", Items: []wire.Component{unavailableText("tell-count-error", lang)}})
		return
	}
	view.Sections = append(view.Sections, wire.Section{
		Key: "tell-overview", Title: tr(lang, "tell.title"),
		Items: []wire.Component{{
			Type: "text", Key: "tell-counts", Style: "secondary",
			Text: tr(lang, "tell.overview", "received", counts.Received, "delivered", counts.Delivered, "executed", counts.Executed),
		}},
	})

	if state.ID != "" {
		d.renderTellDetail(ctx, view, state.ID, lang, location)
		return
	}
	items := []wire.Component{}
	page, err := d.tells.List(ctx, TellQuery{Limit: UIPageSize, Cursor: state.Cursor})
	if err != nil {
		items = append(items, unavailableText("tell-list-error", lang))
	} else if len(page.Items) == 0 {
		items = append(items, wire.Component{Type: "text", Key: "tell-empty", Text: tr(lang, "tell.empty"), Style: "secondary"})
	} else {
		for i, tell := range page.Items {
			items = append(items, wire.Component{
				Type: "row", Key: fmt.Sprintf("tell-row-%d", i),
				Title:    tr(lang, "tell.row.title"),
				Subtitle: tr(lang, "tell.row.subtitle", "state", tr(lang, "tell.state."+string(tell.State)), "time", formatTime(tell.ReceivedAt, location)),
				Value:    tr(lang, "tell.state."+string(tell.State)),
				Action:   &wire.Action{ID: actionTellDetail, Values: map[string]string{"id": tell.ID}},
			})
		}
		if page.HasMore {
			items = append(items, wire.Component{
				Type: "button", Key: "tell-next", Title: tr(lang, "action.next"),
				Action: &wire.Action{ID: actionTellNext, Values: map[string]string{"cursor": page.NextCursor}},
			})
		}
	}
	view.Sections = append(view.Sections, wire.Section{Key: "tell-list", Title: tr(lang, "tell.title"), Items: items})
}

func (d *Devices) renderTellDetail(ctx context.Context, view *wire.View, id, lang string, location *time.Location) {
	tell, ok, err := d.tells.Get(ctx, id)
	items := []wire.Component{}
	switch {
	case err != nil:
		items = append(items, unavailableText("tell-detail-error", lang))
	case !ok:
		items = append(items, wire.Component{Type: "text", Key: "tell-missing", Text: tr(lang, "error.not_found"), Style: "secondary"})
	default:
		if tell.Text != "" {
			items = append(items, wire.Component{Type: "text", Key: "tell-text", Text: previewText(tell.Text, 500)})
		}
		items = append(items,
			wire.Component{Type: "row", Key: "tell-detail-state", Title: tr(lang, "tell.state"), Value: tr(lang, "tell.state."+string(tell.State))},
			wire.Component{Type: "row", Key: "tell-detail-received", Title: tr(lang, "tell.received_at"), Value: formatTime(tell.ReceivedAt, location)},
			wire.Component{Type: "row", Key: "tell-detail-delivered", Title: tr(lang, "tell.delivered_at"), Value: timeOrPending(tell.DeliveredAt, lang, "tell.not_delivered", location)},
			wire.Component{Type: "row", Key: "tell-detail-executed", Title: tr(lang, "tell.executed_at"), Value: timeOrPending(tell.ExecutedAt, lang, "tell.not_executed", location)},
			wire.Component{Type: "row", Key: "tell-detail-source", Title: tr(lang, "tell.source"), Value: tr(lang, "tell.source."+string(tell.Source))},
		)
		if tell.LastFailure != "" {
			items = append(items, wire.Component{
				Type: "text", Key: "tell-failure", Style: "caption",
				Text: tr(lang, "tell.failure", "code", tell.LastFailure),
			})
		}
		if tell.State == TellReceived {
			items = append(items, wire.Component{
				Type: "button", Key: "tell-retry", Title: tr(lang, "tell.retry"),
				Action: &wire.Action{ID: actionTellRetry, Values: map[string]string{"id": tell.ID}},
			})
		}
	}
	items = append(items, wire.Component{Type: "button", Key: "tell-back", Title: tr(lang, "tell.back"), Action: &wire.Action{ID: actionTellBack}})
	view.Sections = append(view.Sections, wire.Section{Key: "tell-detail", Title: tr(lang, "tell.detail.title"), Items: items})
}

func timeOrPending(value time.Time, lang, pendingKey string, location *time.Location) string {
	if value.IsZero() {
		return tr(lang, pendingKey)
	}
	return formatTime(value, location)
}

func (d *Devices) renderWorkouts(ctx context.Context, view *wire.View, state pageState, lang string, location *time.Location) {
	page, err := d.workouts.List(ctx, WorkoutReceiptQuery{Limit: UIPageSize, Cursor: state.Cursor})
	overview := []wire.Component{}
	if err != nil {
		// A read failure is unknown, not zero receipts. Do not render the
		// numeric overview with the zero value of an empty page.
		overview = append(overview, unavailableText("workout-count-error", lang))
	} else {
		overview = append(overview, wire.Component{
			Type: "text", Key: "workout-overview", Style: "secondary",
			Text: tr(lang, "workout.overview", "total", page.Total),
		})
	}
	view.Sections = append(view.Sections, wire.Section{Key: "workout-overview", Title: tr(lang, "workout.title"), Items: overview})

	if state.ID != "" {
		d.renderWorkoutDetail(ctx, view, state.ID, lang, location)
		return
	}
	items := []wire.Component{
		{Type: "field", Key: "workout-id-field", Name: "workout_id", Label: tr(lang, "field.workout_id"), Kind: "text"},
		{Type: "button", Key: "workout-find", Title: tr(lang, "action.find"), Action: &wire.Action{ID: actionWorkoutFind, Submit: true}},
	}
	if err != nil {
		items = append(items, unavailableText("workout-list-error", lang))
	} else if len(page.Items) == 0 {
		items = append(items, wire.Component{Type: "text", Key: "workout-empty", Text: tr(lang, "workout.empty"), Style: "secondary"})
	} else {
		for i, receipt := range page.Items {
			items = append(items, wire.Component{
				Type: "row", Key: fmt.Sprintf("workout-row-%d", i),
				Title:    tr(lang, "workout.row.title"),
				Subtitle: tr(lang, "workout.row.subtitle", "day", receipt.TrainingDay.Date),
				Value:    receipt.TrainingDay.Timezone,
				Action:   &wire.Action{ID: actionWorkoutOpen, Values: map[string]string{"id": receipt.WorkoutID}},
			})
		}
		if page.HasMore {
			items = append(items, wire.Component{
				Type: "button", Key: "workout-next", Title: tr(lang, "action.next"),
				Action: &wire.Action{ID: actionWorkoutNext, Values: map[string]string{"cursor": page.NextCursor}},
			})
		}
	}
	view.Sections = append(view.Sections, wire.Section{Key: "workout-list", Title: tr(lang, "workout.title"), Items: items})
}

func (d *Devices) renderWorkoutDetail(ctx context.Context, view *wire.View, workoutID, lang string, location *time.Location) {
	receipt, found, err := d.workouts.Reconcile(ctx, workoutID)
	items := []wire.Component{}
	switch {
	case err != nil:
		items = append(items, unavailableText("workout-detail-error", lang))
	case !found:
		items = append(items, wire.Component{Type: "text", Key: "workout-missing", Text: tr(lang, "workout.not_found"), Style: "secondary"})
	default:
		items = append(items,
			wire.Component{Type: "row", Key: "workout-day", Title: tr(lang, "workout.training_day"), Value: receipt.TrainingDay.Date},
			wire.Component{Type: "row", Key: "workout-zone", Title: tr(lang, "workout.timezone"), Value: receipt.TrainingDay.Timezone},
			wire.Component{Type: "row", Key: "workout-accepted", Title: tr(lang, "workout.accepted_at"), Value: formatTime(receipt.AcceptedAt, location)},
			wire.Component{Type: "text", Key: "workout-retained", Text: tr(lang, "workout.receipt_retained"), Style: "caption"},
		)
	}
	items = append(items, wire.Component{Type: "button", Key: "workout-back", Title: tr(lang, "workout.back"), Action: &wire.Action{ID: actionWorkoutBack}})
	view.Sections = append(view.Sections, wire.Section{Key: "workout-detail", Title: tr(lang, "workout.detail.title"), Items: items})
}

func (d *Devices) renderNavigation(view *wire.View, current, lang string) {
	items := []wire.Component{}
	if current != pageDevices {
		items = append(items, wire.Component{Type: "button", Key: "nav-devices", Title: tr(lang, "nav.devices"), Action: &wire.Action{ID: actionDevicesOpen}})
	}
	if current != pageTell {
		items = append(items, wire.Component{Type: "button", Key: "nav-tell", Title: tr(lang, "nav.tell"), Action: &wire.Action{ID: actionTellOpen}})
	}
	if current != pageWorkouts {
		items = append(items, wire.Component{Type: "button", Key: "nav-workouts", Title: tr(lang, "nav.workouts"), Action: &wire.Action{ID: actionWorkoutsOpen}})
	}
	if len(items) > 0 {
		view.Sections = append(view.Sections, wire.Section{Key: "devices-navigation", Items: items})
	}
}

func unavailableText(key, lang string) wire.Component {
	return wire.Component{Type: "text", Key: key, Text: tr(lang, "error.unavailable"), Style: "secondary"}
}

func previewText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := text[:limit]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return strings.TrimSpace(cut) + "…"
}

func requestLocation(req healthapi.PageRequest) *time.Location {
	if req.TZ != "" {
		if location, err := time.LoadLocation(req.TZ); err == nil && !strings.EqualFold(req.TZ, "local") {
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

// Action repeats the private write gate, handles bounded navigation and
// returns the freshly rendered action view.
func (d *Devices) Action(ctx context.Context, req healthapi.PageRequest) (*wire.ActionResult, error) {
	if req.UIRequest == nil {
		req.UIRequest = &ext.UIRequest{}
	}
	lang := d.language(req.Locale)
	if capability, write := d.WriteCapability(req.Action); write && !req.Can(capability) {
		return nil, permissionError(lang)
	}
	state, err := parsePageState(req.State)
	if err != nil {
		return nil, err
	}
	toast := ""
	switch req.Action {
	case "":
		// A no-op action redraws the state the request already carries.
	case actionDevicesOpen:
		state.Page = pageDevices
		state.ID, state.Cursor = "", ""
	case actionTellOpen:
		state.Page = pageTell
		state.ID, state.Cursor = "", ""
	case actionWorkoutsOpen:
		state.Page = pageWorkouts
		state.ID, state.Cursor = "", ""
	case actionDevicesFetch:
		state.Page = pageDevices
	case actionDeviceSelect:
		deviceID := strings.TrimSpace(req.Values["device"])
		if _, err := d.SelectDevice(ctx, req.Access, deviceID); err != nil {
			if errors.Is(err, ErrWriteDenied) {
				return nil, permissionError(lang)
			}
			return nil, invalidError(lang, "error.query")
		}
		state.Page = pageDevices
		toast = tr(lang, "toast.device_selected")
	case actionTellDetail:
		id := strings.TrimSpace(req.Values["id"])
		if !validRoutingValue(id, 128) {
			return nil, invalidError(lang, "error.query")
		}
		state.Page, state.ID, state.Cursor = pageTell, id, ""
	case actionTellNext:
		state.Page, state.ID = pageTell, ""
		state.Cursor = req.Values["cursor"]
	case actionTellBack:
		state.Page, state.ID, state.Cursor = pageTell, "", ""
	case actionTellRetry:
		id := strings.TrimSpace(req.Values["id"])
		if id == "" {
			id = state.ID
		}
		if !validRoutingValue(id, 128) {
			return nil, invalidError(lang, "error.query")
		}
		state.Page, state.ID = pageTell, id
		if _, err := d.tells.DeliverOne(ctx, id); err != nil {
			if errors.Is(err, ErrDeliveryUnknown) {
				toast = tr(lang, "toast.delivery_unknown")
			} else {
				toast = tr(lang, "toast.delivery_failed")
			}
		}
	case actionWorkoutOpen:
		id := strings.TrimSpace(req.Values["id"])
		if !validWorkoutID(id) {
			return nil, invalidError(lang, "error.query")
		}
		state.Page, state.ID, state.Cursor = pageWorkouts, strings.ToLower(id), ""
	case actionWorkoutNext:
		state.Page, state.ID = pageWorkouts, ""
		state.Cursor = req.Values["cursor"]
	case actionWorkoutBack:
		state.Page, state.ID, state.Cursor = pageWorkouts, "", ""
	case actionWorkoutFind:
		id := strings.ToLower(strings.TrimSpace(req.Values["workout_id"]))
		if !validWorkoutID(id) {
			return nil, invalidError(lang, "error.query")
		}
		_, found, err := d.workouts.Reconcile(ctx, id)
		if err != nil {
			return nil, err
		}
		state.Page, state.ID, state.Cursor = pageWorkouts, id, ""
		if found {
			toast = tr(lang, "toast.reconciled")
		} else {
			toast = tr(lang, "toast.not_found")
		}
	}

	view, err := d.render(ctx, req, state, lang)
	if err != nil {
		return nil, err
	}
	if !req.Can(healthapi.CapabilityDeviceWrite) {
		stripWriteControls(view, lang)
	}
	if err := validatePageView(view); err != nil {
		return nil, err
	}
	return &wire.ActionResult{View: view, Toast: toast}, nil
}

func permissionError(lang string) *ext.Error {
	return &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: tr(lang, "toast.permission")}
}

func invalidError(lang, key string) *ext.Error {
	return &ext.Error{Code: "invalid_params", Message: tr(lang, key)}
}

// stripWriteControls removes every write entry point when Access does not
// allow the private capability. Read-only row navigation stays intact.
func stripWriteControls(view *wire.View, lang string) {
	if view == nil {
		return
	}
	for i := range view.Sections {
		section := &view.Sections[i]
		items := section.Items[:0]
		for _, component := range section.Items {
			if component.Action != nil && isWriteAction(component.Action.ID) {
				continue
			}
			if component.Control != nil && component.Control.Action.ID != "" && isWriteAction(component.Control.Action.ID) {
				component.Control = nil
			}
			actions := component.Actions[:0]
			for _, rowAction := range component.Actions {
				if rowAction.Action.ID == "" || !isWriteAction(rowAction.Action.ID) {
					actions = append(actions, rowAction)
				}
			}
			component.Actions = actions
			items = append(items, component)
		}
		section.Items = items
		if len(section.Items) == 0 {
			key := section.Key
			if key == "" {
				key = fmt.Sprintf("section-%d", i)
			}
			section.Items = []wire.Component{{Type: "text", Key: "readonly-" + key, Text: tr(lang, "readonly.hint"), Style: "caption"}}
		}
	}
}

// validatePageView enforces the global unique-key rule for every interactive
// component before the SDK's schema/semantic check.
func validatePageView(view *wire.View) error {
	seen := make(map[string]bool)
	for _, section := range view.Sections {
		for _, item := range section.Items {
			interactive := item.Action != nil || item.Control != nil || len(item.Actions) > 0 ||
				item.Expand != nil || item.Load != nil || item.Navigate != nil || item.MarkViewed != nil
			if interactive && item.Key == "" {
				return fmt.Errorf("health devices: interactive %s has no key", item.Type)
			}
			if item.Key != "" {
				if seen[item.Key] {
					return fmt.Errorf("health devices: duplicate component key %q", item.Key)
				}
				seen[item.Key] = true
			}
		}
	}
	return wire.CheckView(view)
}
