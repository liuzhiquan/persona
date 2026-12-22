package intake

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

type pageState struct {
	Page     string `json:"page,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Days     int    `json:"days,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	Edit     bool   `json:"edit,omitempty"`
	Panel    string `json:"panel,omitempty"`
	Op       string `json:"op,omitempty"`
	Revision int64  `json:"revision,omitempty"`
}

func parsePageState(raw string) (pageState, error) {
	state := pageState{Kind: string(KindWater), Days: 7}
	if len(raw) > healthapi.MaxStateBytes {
		return state, healthapi.ErrInvalidState
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			return state, healthapi.ErrInvalidState
		}
	}
	switch state.Page {
	case "", "intake":
	case "intake.settings":
		state.Edit = true
	case "intake.items":
		state.Panel = "items"
	case "intake.import":
		state.Panel = "import"
	default:
		return state, healthapi.ErrInvalidState
	}
	if state.Kind == "" {
		state.Kind = string(KindWater)
	}
	if state.Kind != string(KindWater) && state.Kind != string(KindProtein) {
		return state, healthapi.ErrInvalidState
	}
	if state.Days != 30 {
		state.Days = 7
	}
	if state.Offset < 0 {
		state.Offset = 0
	}
	if state.Panel != "" && state.Panel != "items" && state.Panel != "import" {
		return state, healthapi.ErrInvalidState
	}
	if state.Op != "" && !validOperationID(OperationID(state.Op)) {
		return state, healthapi.ErrInvalidState
	}
	if state.Revision < 0 {
		return state, healthapi.ErrInvalidState
	}
	return state, nil
}

func encodePageState(state pageState) (string, error) {
	state.Page = "intake"
	if state.Kind == string(KindWater) {
		state.Kind = ""
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(raw) > healthapi.MaxStateBytes {
		return "", healthapi.ErrInvalidState
	}
	return string(raw), nil
}

// WriteCapability maps every mutating action to the private intake write
// capability. Navigation and editor-opening actions stay read-only.
func (in *Intake) WriteCapability(action string) (healthapi.Capability, bool) {
	if isWriteAction(action) {
		return healthapi.CapabilityIntakeWrite, true
	}
	return "", false
}

func isWriteAction(action string) bool {
	if strings.HasPrefix(action, "undo:") {
		return true
	}
	switch action {
	case "drink", "log", "undo", "save", "settings.save",
		"snooze", "reminder.snooze", "reminder.drink", "reminder.log",
		"items.save", "item.move", "item.add", "item.remove",
		"import.water":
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

// Render draws the intake page. Without write access every mutating control is
// omitted and a final sanitization pass removes any write action that slipped
// into a row or control.
func (in *Intake) Render(ctx context.Context, req healthapi.PageRequest) (*wire.View, error) {
	ui := req.UIRequest
	if ui == nil {
		ui = &ext.UIRequest{}
		req.UIRequest = ui
	}
	state, err := parsePageState(ui.State)
	if err != nil {
		return nil, err
	}
	if state.Op == "" {
		state.Op = string(newOperationID())
	}
	lang := in.pageLang(req)
	view, err := in.render(ctx, req, state, lang)
	if err != nil {
		return nil, err
	}
	if !req.Can(healthapi.CapabilityIntakeWrite) {
		stripWriteControls(view)
	}
	return view, nil
}

func (in *Intake) pageLang(req healthapi.PageRequest) string {
	lang := normalizeLocale(req.Locale)
	if lang == "" {
		lang = in.locale
	}
	return lang
}

func (in *Intake) render(ctx context.Context, req healthapi.PageRequest, state pageState, lang string) (*wire.View, error) {
	encoded, err := encodePageState(state)
	if err != nil {
		return nil, err
	}
	if in.store == nil {
		return in.unavailableView(lang, encoded), nil
	}
	now := in.clock.Now()
	loc := in.locationFor(req.UIRequest)
	settings, err := in.loadSettings(ctx)
	if err != nil {
		return in.unavailableView(lang, encoded), nil
	}
	dashboard, err := in.dashboard(ctx, now, loc, state.Days)
	if err != nil {
		return in.unavailableView(lang, encoded), nil
	}
	items, err := in.Items(ctx)
	if err != nil {
		return in.unavailableView(lang, encoded), nil
	}
	state.Revision = items.Revision
	selectedEntries := dashboard.Water.Entries
	if state.Kind == string(KindProtein) {
		selectedEntries = dashboard.Protein.Entries
	}
	if state.Offset >= len(selectedEntries) {
		state.Offset = 0
	}
	plan, err := in.ReminderPlan(ctx, now)
	if err != nil {
		return in.unavailableView(lang, encoded), nil
	}
	encoded, err = encodePageState(state)
	if err != nil {
		return nil, err
	}

	canWrite := req.Can(healthapi.CapabilityIntakeWrite)
	sections := make([]wire.Section, 0, 5)

	summary := []wire.Component{
		{Type: "row", Key: "summary-water", Title: tr(lang, "water"), Value: tr(lang, "status.water", "today", dashboard.Water.Today.String(), "goal", settings.Water.Goal)},
		{Type: "row", Key: "summary-protein", Title: tr(lang, "protein"), Value: tr(lang, "status.protein", "today", dashboard.Protein.Today.String(), "goal", settings.Protein.Goal)},
	}
	sections = append(sections, wire.Section{Key: "today", Title: tr(lang, "today"), Items: summary})

	reminderText := reminderStatus(lang, plan, loc)
	reminderItems := []wire.Component{{Type: "text", Text: reminderText, Style: "secondary"}}
	if canWrite {
		reminderItems = append(reminderItems, wire.Component{
			Type: "button", Title: tr(lang, "action.snooze"),
			Action: &wire.Action{ID: "snooze"},
		})
	}
	sections = append(sections, wire.Section{Key: "reminder", Items: reminderItems})

	if state.Edit {
		sections = append(sections, in.settingsSection(lang, settings, canWrite))
	} else if state.Panel == "items" {
		sections = append(sections, in.itemsSection(lang, items, canWrite))
	} else if state.Panel == "import" {
		sections = append(sections, in.importSection(lang, canWrite))
	} else {
		sections = append(sections, in.entriesSection(lang, state, dashboard, canWrite))
		actions := []wire.Component{}
		if canWrite {
			actions = append(actions, wire.Component{
				Type: "field", Name: "amount", Label: tr(lang, "field.amount"), Kind: "number",
				Placeholder: amountPlaceholder(state.Kind, settings),
			})
			if state.Kind == string(KindWater) {
				actions = append(actions, wire.Component{Type: "button", Title: tr(lang, "action.drink"), Action: &wire.Action{ID: "drink"}})
			}
			actions = append(actions, wire.Component{Type: "button", Title: tr(lang, "action.log"), Action: &wire.Action{ID: "log", Submit: true}})
			actions = append(actions, wire.Component{Type: "field", Name: "note", Label: tr(lang, "field.note"), Kind: "text"})
		}
		actions = append(actions,
			wire.Component{Type: "button", Title: tr(lang, "action.settings"), Action: &wire.Action{ID: "settings"}},
		)
		if canWrite {
			actions = append(actions,
				wire.Component{Type: "button", Title: tr(lang, "action.items"), Action: &wire.Action{ID: "items"}},
				wire.Component{Type: "button", Title: tr(lang, "action.import"), Action: &wire.Action{ID: "import"}},
			)
		}
		sections = append(sections, wire.Section{Key: "actions", Items: actions})
	}

	rangeItems := []wire.Component{
		{Type: "button", Title: tr(lang, "range.7"), Action: &wire.Action{ID: "range", Values: map[string]string{"days": "7"}}},
		{Type: "button", Title: tr(lang, "range.30"), Action: &wire.Action{ID: "range", Values: map[string]string{"days": "30"}}},
		{Type: "button", Title: tr(lang, "older"), Action: &wire.Action{ID: "older"}},
		{Type: "button", Title: tr(lang, "latest"), Action: &wire.Action{ID: "latest"}},
	}
	if state.Edit || state.Panel != "" {
		rangeItems = []wire.Component{{Type: "button", Title: tr(lang, "action.close"), Action: &wire.Action{ID: "close"}}}
	}
	sections = append(sections, wire.Section{Key: "navigation", Items: rangeItems})

	return &wire.View{
		Title:    tr(lang, "area.title"),
		State:    encoded,
		NoCache:  true,
		Sections: sections,
	}, nil
}

func amountPlaceholder(kind string, settings Settings) string {
	if kind == string(KindWater) {
		return strconv.Itoa(settings.Water.Cup)
	}
	return "20"
}

func reminderStatus(lang string, plan Plan, loc *time.Location) string {
	at := func() string {
		if plan.Next.IsZero() {
			return ""
		}
		return plan.Next.In(loc).Format("01-02 15:04")
	}
	switch plan.Reason {
	case "off":
		return tr(lang, "reminder.off")
	case "invalid":
		return tr(lang, "reminder.invalid")
	case "pending":
		return tr(lang, "reminder.pending")
	case "done":
		return tr(lang, "reminder.done", "at", at())
	case "weekend":
		return tr(lang, "reminder.weekend", "at", at())
	case "closed":
		return tr(lang, "reminder.closed", "at", at())
	default:
		if !plan.Next.IsZero() {
			return tr(lang, "reminder.next", "at", plan.Next.In(loc).Format("15:04"))
		}
		return tr(lang, "reminder.off")
	}
}

func (in *Intake) entriesSection(lang string, state pageState, dashboard Dashboard, canWrite bool) wire.Section {
	summary := dashboard.Water
	if state.Kind == string(KindProtein) {
		summary = dashboard.Protein
	}
	items := make([]wire.Component, 0, min(len(summary.Entries), 40)+3)
	items = append(items,
		wire.Component{Type: "button", Title: tr(lang, "water"), Action: &wire.Action{ID: "kind.water"}},
		wire.Component{Type: "button", Title: tr(lang, "protein"), Action: &wire.Action{ID: "kind.protein"}},
	)
	if len(summary.Entries) == 0 {
		items = append(items, wire.Component{Type: "text", Text: tr(lang, "entries.empty"), Style: "secondary"})
	}
	end := min(state.Offset+40, len(summary.Entries))
	for _, entry := range summary.Entries[state.Offset:end] {
		title := entry.Amount.String()
		if entry.Kind == KindWater {
			title += " ml"
		} else {
			title += " g"
		}
		row := wire.Component{
			Type:     "row",
			Key:      string(entry.ID),
			Title:    title,
			Subtitle: entry.Note,
			Value:    entry.At.Format("15:04"),
		}
		if canWrite {
			row.Actions = []wire.RowAction{{
				Title: tr(lang, "action.undo"),
				Role:  "destructive",
				Swipe: true,
				Action: wire.Action{
					ID:      "undo",
					Confirm: tr(lang, "action.undo") + "?",
					Values:  map[string]string{"id": string(entry.ID)},
				},
			}}
		}
		items = append(items, row)
	}
	return wire.Section{Key: "entries", Title: tr(lang, "today"), Items: items}
}

func (in *Intake) settingsSection(lang string, settings Settings, canWrite bool) wire.Section {
	w, p := settings.Water, settings.Protein
	if !canWrite {
		items := []wire.Component{
			{Type: "row", Title: tr(lang, "field.goal_water"), Value: strconv.Itoa(w.Goal)},
			{Type: "row", Title: tr(lang, "field.cup"), Value: strconv.Itoa(w.Cup)},
			{Type: "row", Title: tr(lang, "field.interval"), Value: strconv.Itoa(w.Interval)},
			{Type: "row", Title: tr(lang, "field.start"), Value: w.Start},
			{Type: "row", Title: tr(lang, "field.end"), Value: w.End},
			{Type: "row", Title: tr(lang, "field.goal_protein"), Value: strconv.Itoa(p.Goal)},
		}
		return wire.Section{Key: "settings", Title: tr(lang, "action.settings"), Items: items}
	}
	number := func(name, label, value string) wire.Component {
		return wire.Component{Type: "field", Name: name, Label: tr(lang, label), Kind: "number", Value: value}
	}
	sw := func(name, label string, on bool) wire.Component {
		return wire.Component{
			Type: "row", Key: "setting-" + name, Title: tr(lang, label),
			Control: &wire.RowControl{Kind: "switch", Name: name, On: on, Action: wire.Action{ID: "save", Submit: true}},
		}
	}
	return wire.Section{Key: "settings", Title: tr(lang, "action.settings"), Items: []wire.Component{
		number("goal_ml", "field.goal_water", strconv.Itoa(w.Goal)),
		number("cup_ml", "field.cup", strconv.Itoa(w.Cup)),
		number("interval_minutes", "field.interval", strconv.Itoa(w.Interval)),
		{Type: "field", Name: "start", Label: tr(lang, "field.start"), Kind: "time", Value: w.Start},
		{Type: "field", Name: "end", Label: tr(lang, "field.end"), Kind: "time", Value: w.End},
		number("goal_g", "field.goal_protein", strconv.Itoa(p.Goal)),
		sw("remind", "switch.remind", w.Remind),
		sw("weekends", "switch.weekends", w.Weekends),
		sw("stop_when_done", "switch.stop_when_done", w.StopWhenDone),
		{Type: "button", Title: tr(lang, "action.save"), Action: &wire.Action{ID: "save", Submit: true}},
	}}
}

func (in *Intake) itemsSection(lang string, items ItemState, canWrite bool) wire.Section {
	out := []wire.Component{{Type: "text", Text: tr(lang, "items.hint"), Style: "secondary"}}
	if len(items.Items) == 0 {
		out = append(out, wire.Component{Type: "text", Text: tr(lang, "items.empty")})
	}
	for i, id := range items.Items {
		row := wire.Component{Type: "row", Key: "item-" + string(id), Title: itemTitle(lang, id), Value: strconv.Itoa(i + 1)}
		if canWrite {
			row.Actions = []wire.RowAction{
				{Title: tr(lang, "action.up"), Action: wire.Action{ID: "item.move", Values: map[string]string{"id": string(id), "direction": "up"}}},
				{Title: tr(lang, "action.down"), Action: wire.Action{ID: "item.move", Values: map[string]string{"id": string(id), "direction": "down"}}},
				{Title: tr(lang, "action.remove"), Role: "destructive", Action: wire.Action{ID: "item.remove", Confirm: tr(lang, "confirm.remove_item", "item", itemTitle(lang, id)), Values: map[string]string{"id": string(id)}}},
			}
		}
		out = append(out, row)
	}
	if canWrite {
		for _, candidate := range Catalog {
			found := false
			for _, id := range items.Items {
				if id == candidate.ID {
					found = true
					break
				}
			}
			if !found {
				out = append(out, wire.Component{
					Type: "button", Title: tr(lang, "action.add") + " " + itemTitle(lang, candidate.ID),
					Action: &wire.Action{ID: "item.add", Values: map[string]string{"id": string(candidate.ID)}},
				})
			}
		}
	}
	return wire.Section{Key: "items", Title: tr(lang, "items.title"), Items: out}
}

func itemTitle(lang string, id ItemID) string {
	switch id {
	case ItemWater:
		return tr(lang, "water")
	case ItemProtein:
		return tr(lang, "protein")
	case ItemStrength:
		return tr(lang, "item.strength")
	case ItemActivity:
		return tr(lang, "item.activity")
	case ItemTrends:
		return tr(lang, "item.trends")
	default:
		return string(id)
	}
}

func (in *Intake) importSection(lang string, canWrite bool) wire.Section {
	items := []wire.Component{
		{Type: "text", Text: tr(lang, "import.body"), Style: "secondary"},
		{Type: "text", Text: tr(lang, "import.confirm"), Style: "secondary"},
	}
	if canWrite {
		items = append(items, wire.Component{
			Type: "button", Title: tr(lang, "action.confirm_import"),
			Action: &wire.Action{ID: "import.water", Values: map[string]string{"confirm": "true"}, Confirm: tr(lang, "import.confirm_button")},
		})
	}
	return wire.Section{Key: "import", Title: tr(lang, "import.title"), Items: items}
}

func (in *Intake) unavailableView(lang, state string) *wire.View {
	return &wire.View{
		Title: tr(lang, "area.title"), State: state, NoCache: true,
		Sections: []wire.Section{{Key: "unavailable", Items: []wire.Component{
			{Type: "text", Text: tr(lang, "unavailable"), Style: "secondary"},
		}}},
	}
}

func stripWriteControls(view *wire.View) {
	if view == nil {
		return
	}
	for si := range view.Sections {
		kept := view.Sections[si].Items[:0]
		for _, component := range view.Sections[si].Items {
			if component.Action != nil && isWriteAction(component.Action.ID) && component.Type == "button" {
				continue
			}
			if component.Action != nil && isWriteAction(component.Action.ID) {
				component.Action = nil
			}
			rowActions := component.Actions[:0]
			for _, action := range component.Actions {
				if !isWriteAction(action.Action.ID) {
					rowActions = append(rowActions, action)
				}
			}
			component.Actions = rowActions
			if component.Control != nil && isWriteAction(component.Control.Action.ID) {
				component.Control = nil
			}
			kept = append(kept, component)
		}
		view.Sections[si].Items = kept
	}
}

// Action executes one page action. It checks the write capability again even
// though the root does, so direct feature calls fail closed under NoAccess.
func (in *Intake) Action(ctx context.Context, req healthapi.PageRequest) (*wire.ActionResult, error) {
	ui := req.UIRequest
	if ui == nil {
		ui = &ext.UIRequest{}
		req.UIRequest = ui
	}
	state, err := parsePageState(ui.State)
	if err != nil {
		return nil, err
	}
	lang := in.pageLang(req)
	if isWriteAction(ui.Action) && !req.Can(healthapi.CapabilityIntakeWrite) {
		return nil, permissionError(lang)
	}
	if state.Op == "" {
		state.Op = string(newOperationID())
	}
	values := ui.Values
	if values == nil {
		values = map[string]string{}
	}

	toast := ""
	rotate := false
	switch {
	case ui.Action == "":
		view, err := in.render(ctx, req, state, lang)
		if err != nil {
			return nil, err
		}
		if !req.Can(healthapi.CapabilityIntakeWrite) {
			stripWriteControls(view)
		}
		return &wire.ActionResult{View: view}, nil
	case ui.Action == "settings":
		state.Edit = true
		state.Panel = ""
	case ui.Action == "items":
		state.Panel = "items"
		state.Edit = false
	case ui.Action == "import":
		state.Panel = "import"
		state.Edit = false
	case ui.Action == "close" || ui.Action == "back":
		state.Panel = ""
		state.Edit = false
	case ui.Action == "kind.water", ui.Action == "kind.protein":
		state.Kind = strings.TrimPrefix(ui.Action, "kind.")
	case ui.Action == "range":
		if values["days"] == "30" {
			state.Days = 30
		} else {
			state.Days = 7
		}
	case ui.Action == "older":
		if state.Offset > math.MaxInt-40 {
			state.Offset = math.MaxInt
		} else {
			state.Offset += 40
		}
	case ui.Action == "latest":
		state.Offset = 0
	case ui.Action == "drink", ui.Action == "log":
		entry, err := in.recordAction(ctx, state, values, ui.Action)
		if err != nil {
			return nil, in.actionError(lang, err)
		}
		dashboard, err := in.dashboard(ctx, in.clock.Now(), in.locationFor(ui), 1)
		if err != nil {
			return nil, in.actionError(lang, err)
		}
		today, goal := dashboard.Water.Today, dashboard.Water.Goal
		if entry.Kind == KindWater && today.Float64() >= float64(goal) {
			toast = tr(lang, "toast.goal")
		} else {
			kind := entry.Kind
			if kind == KindWater {
				toast = tr(lang, "toast.recorded", "amount", entry.Amount.String(), "today", today.String(), "goal", goal)
			} else {
				toast = tr(lang, "toast.recorded", "amount", entry.Amount.String(), "today", dashboard.Protein.Today.String(), "goal", dashboard.Protein.Goal)
			}
		}
		rotate = true
	case ui.Action == "undo" || strings.HasPrefix(ui.Action, "undo:"):
		id := values["id"]
		if strings.HasPrefix(ui.Action, "undo:") {
			id = strings.TrimPrefix(ui.Action, "undo:")
		}
		if !validEntryID(EntryID(id)) {
			return nil, invalidError(lang, "toast.invalid_entry")
		}
		dashboard, err := in.dashboard(ctx, in.clock.Now(), in.locationFor(ui), 1)
		if err != nil {
			return nil, in.actionError(lang, err)
		}
		entries := dashboard.Water.Entries
		if state.Kind == string(KindProtein) {
			entries = dashboard.Protein.Entries
		}
		found := false
		for _, entry := range entries {
			if string(entry.ID) == id {
				found = true
				break
			}
		}
		if found {
			if _, _, err := in.Undo(ctx, EntryID(id)); err != nil {
				return nil, in.actionError(lang, err)
			}
			toast = tr(lang, "toast.undone")
		} else {
			toast = tr(lang, "toast.not_found")
		}
		rotate = true
	case ui.Action == "snooze" || ui.Action == "reminder.snooze":
		if _, err := in.Snooze(ctx, in.clock.Now()); err != nil {
			return nil, in.actionError(lang, err)
		}
		toast = tr(lang, "toast.snoozed")
		rotate = true
	case ui.Action == "reminder.drink" || ui.Action == "reminder.log":
		reminderID := values["reminder"]
		if reminderID == "" {
			reminderID = values["reminder_id"]
		}
		result, err := in.RespondToReminder(ctx, ReminderResponse{
			ReminderID: reminderID,
			Action:     ReminderAction(strings.TrimPrefix(ui.Action, "reminder.")),
			Amount:     values["amount"],
		})
		if err != nil {
			return nil, in.actionError(lang, err)
		}
		toast = tr(lang, "toast.recorded", "amount", result.Entry.Amount.String(),
			"today", result.Today.String(), "goal", result.Goal)
		rotate = true
	case ui.Action == "save" || ui.Action == "settings.save":
		settings, err := in.loadSettings(ctx)
		if err != nil {
			return nil, in.actionError(lang, err)
		}
		if err := applySettingsValues(&settings, values); err != nil {
			return nil, invalidError(lang, "toast.invalid_settings")
		}
		if err := in.SaveSettings(ctx, settings); err != nil {
			return nil, in.actionError(lang, err)
		}
		state.Edit = false
		toast = tr(lang, "toast.saved")
		rotate = true
	case ui.Action == "items.save":
		rawItems, present := values["items"]
		if !present {
			return nil, invalidError(lang, "toast.invalid_items")
		}
		requested, err := parseItemList(rawItems)
		if err != nil {
			return nil, invalidError(lang, "toast.invalid_items")
		}
		expected := state.Revision
		if values["revision"] != "" {
			expected, err = strconv.ParseInt(values["revision"], 10, 64)
			if err != nil || expected < 0 {
				return nil, invalidError(lang, "toast.invalid_items")
			}
		}
		saved, conflict, err := in.saveItemsAction(ctx, expected, requested)
		if err != nil {
			return nil, in.actionError(lang, err)
		}
		state.Revision = saved.Revision
		if conflict {
			toast = tr(lang, "toast.conflict")
		} else {
			toast = tr(lang, "toast.saved")
		}
		rotate = true
	case ui.Action == "item.move", ui.Action == "item.add", ui.Action == "item.remove":
		expected := state.Revision
		current, err := in.Items(ctx)
		if err != nil {
			return nil, in.actionError(lang, err)
		}
		requested := current.Items
		id := ItemID(values["id"])
		switch ui.Action {
		case "item.move":
			delta := 0
			switch values["direction"] {
			case "up":
				delta = -1
			case "down":
				delta = 1
			default:
				return nil, invalidError(lang, "toast.invalid_items")
			}
			requested = moveItem(requested, id, delta)
		case "item.add":
			if !KnownItem(id) {
				return nil, invalidError(lang, "toast.invalid_items")
			}
			if !containsItem(requested, id) {
				requested = append(requested, id)
			}
		case "item.remove":
			requested = removeItem(requested, id)
		}
		saved := current
		conflict := false
		if !slices.Equal(requested, current.Items) {
			var err error
			saved, conflict, err = in.saveItemsAction(ctx, expected, requested)
			if err != nil {
				return nil, in.actionError(lang, err)
			}
		}
		state.Revision = saved.Revision
		if conflict {
			toast = tr(lang, "toast.conflict")
		} else {
			toast = tr(lang, "toast.saved")
		}
		rotate = true
	case ui.Action == "import.water":
		if values["confirm"] != "true" {
			return nil, invalidError(lang, "toast.import_confirm")
		}
		result, err := in.ImportWater(ctx, req.Access, true)
		if err != nil {
			return nil, in.importActionError(lang, err)
		}
		state.Panel = ""
		if result.Already && result.Imported == 0 {
			toast = tr(lang, "toast.already_imported")
		} else {
			toast = tr(lang, "toast.imported", "count", result.Imported)
		}
		rotate = true
	default:
		return nil, invalidError(lang, "toast.unknown_action")
	}

	if rotate {
		state.Op = string(newOperationID())
	}
	view, err := in.render(ctx, req, state, lang)
	if err != nil {
		return nil, err
	}
	if !req.Can(healthapi.CapabilityIntakeWrite) {
		stripWriteControls(view)
	}
	return &wire.ActionResult{View: view, Toast: toast}, nil
}

func (in *Intake) recordAction(ctx context.Context, state pageState, values map[string]string, action string) (Entry, error) {
	kind := Kind(state.Kind)
	amount := Amount{}
	var err error
	if action == "drink" && kind == KindWater {
		settings, loadErr := in.loadSettings(ctx)
		if loadErr != nil {
			return Entry{}, loadErr
		}
		amount = AmountFromTenths(int64(settings.Water.Cup) * 10)
	} else {
		amount, err = ParseAmount(kind, values["amount"])
		if err != nil {
			return Entry{}, err
		}
	}
	entry, _, err := in.Log(ctx, AddEntry{
		Operation: OperationID(state.Op),
		Kind:      kind,
		Amount:    amount,
		Note:      values["note"],
	})
	return entry, err
}

func (in *Intake) saveItemsAction(ctx context.Context, expected int64, requested []ItemID) (ItemState, bool, error) {
	saved, err := in.SaveItems(ctx, expected, requested)
	var conflict *RevisionConflict
	if errors.As(err, &conflict) {
		return conflict.Current, true, nil
	}
	return saved, false, err
}

func (in *Intake) actionError(lang string, err error) *ext.Error {
	switch {
	case errors.Is(err, ErrInvalidEntry), errors.Is(err, ErrOperationConflict):
		return invalidError(lang, "toast.invalid_entry")
	case errors.Is(err, ErrInvalidSettings):
		return invalidError(lang, "toast.invalid_settings")
	case errors.Is(err, ErrInvalidItems):
		return invalidError(lang, "toast.invalid_items")
	case errors.Is(err, ErrPermission):
		return permissionError(lang)
	default:
		return &ext.Error{Code: "unavailable", Message: tr(lang, "toast.unavailable")}
	}
}

func (in *Intake) importActionError(lang string, err error) *ext.Error {
	switch {
	case errors.Is(err, ErrPermission):
		return permissionError(lang)
	case errors.Is(err, ErrImportConfirmation):
		return invalidError(lang, "toast.import_confirm")
	case errors.Is(err, ErrSourceChanged), errors.Is(err, ErrReceiptMismatch):
		return &ext.Error{Code: "water_import_failed", Message: tr(lang, "toast.import_source")}
	case errors.Is(err, ErrLegacyUnavailable):
		return &ext.Error{Code: "water_import_failed", Message: tr(lang, "toast.import_source")}
	default:
		var detail *ImportError
		if errors.As(err, &detail) {
			return &ext.Error{Code: "water_import_failed", Message: tr(lang, "toast.import_corrupt",
				"stage", detail.Stage, "record", detail.Record)}
		}
		return &ext.Error{Code: "unavailable", Message: tr(lang, "toast.unavailable")}
	}
}

func applySettingsValues(settings *Settings, values map[string]string) error {
	if len(values) == 0 {
		return ErrInvalidSettings
	}
	for key, raw := range values {
		switch key {
		case "goal_ml", "cup_ml", "interval_minutes", "goal_g":
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil {
				return ErrInvalidSettings
			}
			switch key {
			case "goal_ml":
				settings.Water.Goal = n
			case "cup_ml":
				settings.Water.Cup = n
			case "interval_minutes":
				settings.Water.Interval = n
			case "goal_g":
				settings.Protein.Goal = n
			}
		case "start":
			settings.Water.Start = raw
		case "end":
			settings.Water.End = raw
		case "remind", "weekends", "stop_when_done":
			if raw != "true" && raw != "false" {
				return ErrInvalidSettings
			}
			on := raw == "true"
			switch key {
			case "remind":
				settings.Water.Remind = on
			case "weekends":
				settings.Water.Weekends = on
			case "stop_when_done":
				settings.Water.StopWhenDone = on
			}
		default:
			return ErrInvalidSettings
		}
	}
	return settings.Validate()
}

func parseItemList(raw string) ([]ItemID, error) {
	if strings.TrimSpace(raw) == "" {
		return []ItemID{}, nil
	}
	var values []string
	if strings.HasPrefix(strings.TrimSpace(raw), "[") {
		if err := json.Unmarshal([]byte(raw), &values); err != nil {
			return nil, ErrInvalidItems
		}
	} else {
		values = strings.Split(raw, ",")
	}
	items := make([]ItemID, 0, len(values))
	for _, value := range values {
		id := ItemID(strings.TrimSpace(value))
		if id == "" {
			return nil, ErrInvalidItems
		}
		items = append(items, id)
	}
	if err := validateRequestedItems(items); err != nil {
		return nil, err
	}
	return items, nil
}

func containsItem(items []ItemID, id ItemID) bool {
	for _, candidate := range items {
		if candidate == id {
			return true
		}
	}
	return false
}

func removeItem(items []ItemID, id ItemID) []ItemID {
	out := make([]ItemID, 0, len(items))
	for _, candidate := range items {
		if candidate != id {
			out = append(out, candidate)
		}
	}
	return out
}
