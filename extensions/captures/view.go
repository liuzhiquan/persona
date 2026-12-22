package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	// InboxPage is the full extension page. It is intentionally not a nav_page: this staging change does not alter
	// the apps' navigation or replace the existing capture entry.
	InboxPage = "inbox"
	// ActiveCard is the overview projection. It shows counts and only entries that may be named outside the list.
	ActiveCard = "active"

	actionSave = "save"

	// view.schema.json caps one field value at 2,000 characters. Capture notes may be larger, so a legacy full
	// re-render must omit an oversized draft rather than return a view the hub rejects.
	fieldValueMost = 2000
)

type pageState struct {
	// Operation is generated with the form's first render and sent back with every submit. A lost action reply can be
	// retried with the same page state and therefore the same client operation ID.
	Operation string `json:"operation,omitempty"`
}

type page struct {
	service     *Service
	operationID func() (string, error)
}

func newPage(service *Service) *page {
	return &page{service: service, operationID: newPageOperationID}
}

func (p *page) renderInbox(ctx context.Context, request *ext.UIRequest) (*wire.View, error) {
	state, err := p.state(request.State)
	if err != nil {
		return nil, err
	}
	return p.inboxView(ctx, request.Locale, state, "", "", "")
}

func (p *page) actionInbox(ctx context.Context, request *ext.UIRequest) (*wire.ActionResult, error) {
	state, err := p.state(request.State)
	if err != nil {
		return nil, err
	}
	note := request.Values["note"]
	link := request.Values["link"]
	if request.Action != actionSave {
		view, err := p.inboxView(ctx, request.Locale, state, note, link, "")
		return &wire.ActionResult{View: view}, err
	}
	if p.service == nil || !p.service.Available() {
		view, err := p.inboxView(ctx, request.Locale, state, note, link, "unavailable")
		return &wire.ActionResult{View: view}, err
	}
	kind := KindText
	if strings.TrimSpace(note) == "" && strings.TrimSpace(link) != "" {
		kind = KindURL
	}
	receipt, createErr := p.service.Create(ctx, CreateInput{
		ClientOperationID: state.Operation,
		Source:            string(SourceWeb),
		Kind:              string(kind),
		Text:              note,
		URL:               link,
	})
	if createErr != nil {
		problem := "save_failed"
		if errors.Is(createErr, ErrInvalidCapture) {
			problem = "invalid"
		}
		if request.UIVersion >= 5 {
			// Update only the error row. The existing fields stay exactly as the client has them, including drafts
			// longer than the field-value limit; a full view would have to omit or truncate them.
			words := wordsFor(request.Locale)
			return &wire.ActionResult{Items: []wire.Component{problemComponent(words.text(problem))}}, nil
		}
		view, err := p.inboxView(ctx, request.Locale, state, note, link, problem)
		return &wire.ActionResult{View: view}, err
	}

	next, err := p.state("")
	if err != nil {
		return nil, err
	}
	view, err := p.inboxView(ctx, request.Locale, next, "", "", "")
	if err != nil {
		return nil, err
	}
	words := wordsFor(request.Locale)
	toast := words.text("saved")
	if receipt.Duplicate {
		toast = words.text("duplicate")
	}
	return &wire.ActionResult{View: view, Toast: toast}, nil
}

func (p *page) state(raw string) (pageState, error) {
	var state pageState
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &state) // Malformed or old state simply starts a new operation.
	}
	if !clientOperationIDPattern.MatchString(state.Operation) {
		id, err := p.operationID()
		if err != nil {
			return pageState{}, err
		}
		state.Operation = id
	}
	return state, nil
}

func (p *page) inboxView(ctx context.Context, locale string, state pageState, note, link, problem string) (*wire.View, error) {
	words := wordsFor(locale)
	view := &wire.View{Title: words.text("title"), State: ext.EncodeState(state), NoCache: true}
	if p.service == nil || !p.service.Available() {
		view.Sections = []wire.Section{{Items: []wire.Component{{Type: wire.ComponentText, Text: words.text("unavailable")}}}}
		return view, nil
	}

	formItems := []wire.Component{
		{
			Type: wire.ComponentField, Kind: wire.FieldKindMultiline, Key: "capture-note", Name: "note",
			Label: words.text("form_note"), Value: boundedFieldValue(note), Placeholder: words.text("form_note_placeholder"),
		},
		{
			Type: wire.ComponentField, Kind: wire.FieldKindText, Key: "capture-link", Name: "link",
			Label: words.text("form_link"), Value: boundedFieldValue(link), Placeholder: words.text("form_link_placeholder"),
		},
		{
			Type: wire.ComponentButton, Key: "capture-save", Title: words.text("save"),
			Action: &wire.Action{ID: actionSave, Submit: true},
		},
	}
	problemText := ""
	if problem != "" {
		problemText = words.text(problem)
	}
	if draftOversized(note, link) {
		warning := words.text("draft_too_large")
		if problemText == "" {
			problemText = warning
		} else if problem != "draft_too_large" {
			problemText += " " + warning
		}
	}
	if problemText == "" {
		// Keep a stable key so UI version 5+ can replace this row in place after a failed action. A blank paragraph
		// is valid in every protocol version and avoids relying on the newer Visible binding.
		formItems = append(formItems, wire.Component{Type: wire.ComponentText, Key: "capture-problem", Text: " "})
	} else {
		formItems = append(formItems, problemComponent(problemText))
	}
	view.Sections = append(view.Sections, wire.Section{Key: "capture-compose", Items: formItems})

	active, err := p.service.Active(ctx)
	if err != nil {
		view.Sections = append(view.Sections, wire.Section{Items: []wire.Component{{
			Type: wire.ComponentText, Text: words.text("list_failed"),
		}}})
		return view, nil
	}
	view.Sections = append(view.Sections, activeSection(words, active))
	return view, nil
}

func draftOversized(note, link string) bool {
	return utf8.RuneCountInString(note) > fieldValueMost || utf8.RuneCountInString(link) > fieldValueMost
}

func boundedFieldValue(value string) string {
	if utf8.RuneCountInString(value) > fieldValueMost {
		return ""
	}
	return value
}

func problemComponent(text string) wire.Component {
	return wire.Component{Type: wire.ComponentText, Key: "capture-problem", Text: text}
}

func activeSection(words messages, active ActiveList) wire.Section {
	section := wire.Section{Key: "capture-active", Title: words.text("active_title")}
	if active.Waiting == 0 {
		section.Items = []wire.Component{{Type: wire.ComponentText, Text: words.text("active_empty")}}
		return section
	}
	section.Items = append(section.Items, wire.Component{
		Type: wire.ComponentRow, Key: "capture-waiting", Title: words.count("waiting_count", active.Waiting),
	})
	if active.New > 0 {
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentText, Key: "capture-pending", Style: wire.TextStyleSecondary,
			Text: words.count("pending_count", active.New),
		})
	}
	if active.Failed > 0 {
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentText, Key: "capture-failed", Style: wire.TextStyleSecondary,
			Text: words.count("failed_count", active.Failed),
		})
	}
	if active.Sensitive > 0 {
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentText, Key: "capture-sensitive", Style: wire.TextStyleSecondary,
			Text: words.count("sensitive_count", active.Sensitive),
		})
	}
	shown := min(len(active.Entries), 5)
	for _, entry := range active.Entries[:shown] {
		subtitle := words.text("status_" + string(entry.Status))
		if entry.Track != "" {
			subtitle = entry.Track + " · " + subtitle
		}
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentRow, Key: "capture-entry-" + string(entry.ID), Title: entry.Title, Subtitle: subtitle,
		})
	}
	if len(active.Entries) > shown {
		section.Footer = words.count("more_entries", len(active.Entries)-shown)
	}
	if active.More {
		section.Footer = joinFooter(section.Footer, words.text("showing_newest"))
	}
	return section
}

func joinFooter(first, second string) string {
	if first == "" {
		return second
	}
	return first + " " + second
}

func (p *page) renderCard(ctx context.Context, request *ext.UIRequest) (*wire.View, error) {
	words := wordsFor(request.Locale)
	view := &wire.View{Title: words.text("title"), NoCache: true}
	if p.service == nil || !p.service.Available() {
		view.Sections = []wire.Section{{Items: []wire.Component{{Type: wire.ComponentText, Text: words.text("unavailable")}}}}
		return view, nil
	}
	active, err := p.service.Active(ctx)
	if err != nil {
		view.Sections = []wire.Section{{Items: []wire.Component{{Type: wire.ComponentText, Text: words.text("list_failed")}}}}
		return view, nil
	}
	section := wire.Section{}
	switch {
	case active.Waiting == 0:
		section.Items = []wire.Component{{Type: wire.ComponentText, Text: words.text("card_empty")}}
	default:
		section.Items = []wire.Component{{
			Type: wire.ComponentMetric, Label: words.text("active_title"), Value: itoa(active.Waiting),
			Detail: words.count("card_waiting", active.Waiting),
		}}
		if active.Sensitive > 0 {
			section.Items = append(section.Items, wire.Component{
				Type: wire.ComponentText, Style: wire.TextStyleSecondary,
				Text: words.count("card_private", active.Sensitive),
			})
		}
	}
	view.Sections = []wire.Section{section}
	return view, nil
}

// BriefLines renders the privacy-safe briefing. It is deliberately independent of the owner-only list view: only
// entries already judged safe have a title or track, and every other row is represented by a count.
func BriefLines(brief Brief, locale string) []string {
	words := wordsFor(locale)
	var lines []string
	if brief.Waiting > 0 {
		lines = append(lines, words.count("brief_waiting", brief.Waiting))
	}
	for _, entry := range brief.Entries {
		if entry.Track != "" {
			lines = append(lines, words.format("brief_filed_track", "{title}", entry.Title, "{track}", entry.Track))
		} else {
			lines = append(lines, words.format("brief_filed", "{title}", entry.Title))
		}
	}
	if brief.More > 0 {
		lines = append(lines, words.count("brief_more", brief.More))
	}
	if brief.Sensitive > 0 {
		lines = append(lines, words.count("brief_count", brief.Sensitive))
	}
	return lines
}
