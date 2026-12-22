package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func renderPage(t *testing.T, program ext.Program, page, locale, state string) *wire.View {
	t.Helper()
	renderer := program.UI[page].Render
	if renderer == nil {
		t.Fatalf("missing renderer for %s", page)
	}
	view, err := renderer(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{
		Contribution: page,
		Locale:       locale,
		State:        state,
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertValidView(t, view)
	return view
}

func assertValidView(t *testing.T, view *wire.View) {
	t.Helper()
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.CheckViewJSON(raw); err != nil {
		t.Fatalf("invalid declarative view: %v\n%s", err, raw)
	}
}

func TestUnavailableStoreNeverShowsSuccess(t *testing.T) {
	program := Program()
	for _, locale := range []string{"en", "zh-Hans", "ja"} {
		view := renderPage(t, program, InboxPage, locale, "")
		raw, _ := json.Marshal(view)
		words := wordsFor(locale)
		if !strings.Contains(string(raw), words.text("unavailable")) {
			t.Fatalf("%s missing unavailable message: %s", locale, raw)
		}
		if strings.Contains(string(raw), words.text("saved")) || !view.NoCache {
			t.Fatalf("%s advertises a save or allows caching: %s", locale, raw)
		}
		result, err := program.UI[InboxPage].Action(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{
			Contribution: InboxPage, Action: actionSave, Locale: locale,
			Values: map[string]string{"note": "must not disappear into memory"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if result.Toast != "" || result.Conversation != nil {
			t.Fatalf("%s unavailable action reported success: %+v", locale, result)
		}
	}
}

func TestLocalizedDeclarativeViewAndIdempotentAction(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans", "ja"} {
		t.Run(locale, func(t *testing.T) {
			store := newFixtureStore()
			service := newTestService(t, store)
			program := programWithService(service)
			words := wordsFor(locale)
			initial := renderPage(t, program, InboxPage, locale, "")
			if initial.Title != words.text("title") || !initial.NoCache {
				t.Fatalf("initial view=%+v", initial)
			}
			if raw, _ := json.Marshal(initial); !strings.Contains(string(raw), words.text("form_note")) ||
				!strings.Contains(string(raw), words.text("save")) {
				t.Fatalf("form labels missing: %s", raw)
			}

			secret := "sensitive-note-" + locale
			params := wire.UIParams{
				Contribution: InboxPage,
				Action:       actionSave,
				Locale:       locale,
				State:        initial.State,
				Values: map[string]string{
					"note":         secret,
					"owner":        "owner-b",
					"installation": "installation-b",
				},
			}
			action := program.UI[InboxPage].Action
			first, err := action(context.Background(), &ext.UIRequest{UIParams: params})
			if err != nil {
				t.Fatal(err)
			}
			if first.Toast != words.text("saved") || first.Conversation != nil || first.View == nil {
				t.Fatalf("first action=%+v", first)
			}
			assertValidView(t, first.View)

			// The same request models a lost action reply: same state operation ID and same field values.
			second, err := action(context.Background(), &ext.UIRequest{UIParams: params})
			if err != nil {
				t.Fatal(err)
			}
			if second.Toast != words.text("duplicate") || second.Conversation != nil {
				t.Fatalf("duplicate action=%+v", second)
			}
			assertValidView(t, second.View)
			if store.count(testScope) != 1 || store.count(otherOwner) != 0 || store.count(otherInstall) != 0 {
				t.Fatalf("wrong scope or duplicate rows: main=%d other-owner=%d other-install=%d",
					store.count(testScope), store.count(otherOwner), store.count(otherInstall))
			}
			for _, resultView := range []*wire.View{first.View, second.View} {
				raw, _ := json.Marshal(resultView)
				if strings.Contains(string(raw), secret) {
					t.Fatalf("saved sensitive note leaked into the active view: %s", raw)
				}
				if !strings.Contains(string(raw), words.count("sensitive_count", 1)) {
					t.Fatalf("sensitive count missing: %s", raw)
				}
			}

			card := renderPage(t, program, ActiveCard, locale, "")
			cardRaw, _ := json.Marshal(card)
			if strings.Contains(string(cardRaw), secret) || !strings.Contains(string(cardRaw), words.count("card_private", 1)) {
				t.Fatalf("card leaked content or missed count: %s", cardRaw)
			}
			reopened := renderPage(t, program, InboxPage, locale, first.View.State)
			if raw, _ := json.Marshal(reopened); strings.Contains(string(raw), secret) {
				t.Fatalf("reopened page leaked the note: %s", raw)
			}
		})
	}
}

func TestFailedSaveKeepsTheDraftAndNeverSaysSaved(t *testing.T) {
	store := newFixtureStore()
	store.insertErr = errFixtureUnavailable
	service := newTestService(t, store)
	program := programWithService(service)
	initial := renderPage(t, program, InboxPage, "en", "")
	const draft = "keep this draft after a failure"
	result, err := program.UI[InboxPage].Action(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{
		Contribution: InboxPage, Action: actionSave, Locale: "en", State: initial.State,
		Values: map[string]string{"note": draft},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Toast != "" || result.Conversation != nil {
		t.Fatalf("failed save reported success: %+v", result)
	}
	raw, _ := json.Marshal(result.View)
	if !strings.Contains(string(raw), draft) || !strings.Contains(string(raw), wordsFor("en").text("save_failed")) {
		t.Fatalf("draft or failure message missing: %s", raw)
	}
	if !result.View.NoCache {
		t.Fatal("a view carrying a draft must not be cached")
	}
}

func TestInvalidInputDoesNotCreateOrAdvanceOperation(t *testing.T) {
	store := newFixtureStore()
	service := newTestService(t, store)
	program := programWithService(service)
	initial := renderPage(t, program, InboxPage, "en", "")
	result, err := program.UI[InboxPage].Action(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{
		Contribution: InboxPage, Action: actionSave, Locale: "en", State: initial.State,
		Values: map[string]string{"note": "   ", "link": "ftp://example.com/note"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Toast != "" || store.count(testScope) != 0 {
		t.Fatalf("invalid input stored or toasted: toast=%q count=%d", result.Toast, store.count(testScope))
	}
	if result.View.State != initial.State {
		t.Fatal("operation advanced after validation failure; a corrected retry must reuse it")
	}
	raw, _ := json.Marshal(result.View)
	if !strings.Contains(string(raw), wordsFor("en").text("invalid")) {
		t.Fatalf("validation message missing: %s", raw)
	}
}

func fieldValue(view *wire.View, name string) (string, bool) {
	for _, section := range view.Sections {
		for _, item := range section.Items {
			if item.Type == wire.ComponentField && item.Name == name {
				return item.Value, true
			}
		}
	}
	return "", false
}

func TestOversizedFailedDraftIsOmittedFromLegacyView(t *testing.T) {
	linkBase := "https://example.com/"
	tests := []struct {
		name      string
		field     string
		note      string
		link      string
		oversized string
	}{
		{
			name: "note", field: "note",
			note:      strings.Repeat("長", fieldValueMost+1),
			oversized: strings.Repeat("長", fieldValueMost+1),
		},
		{
			name: "link", field: "link",
			link:      linkBase + strings.Repeat("a", fieldValueMost+1-len(linkBase)),
			oversized: linkBase + strings.Repeat("a", fieldValueMost+1-len(linkBase)),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := newFixtureStore()
			store.insertErr = errFixtureUnavailable
			service := newTestService(t, store)
			program := programWithService(service)
			initial := renderPage(t, program, InboxPage, "en", "")
			result, err := program.UI[InboxPage].Action(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{
				Contribution: InboxPage, Action: actionSave, Locale: "en", State: initial.State, UIVersion: 3,
				Values: map[string]string{"note": test.note, "link": test.link},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if result.View == nil {
				t.Fatal("legacy client did not receive a full view")
			}
			assertValidView(t, result.View)
			value, found := fieldValue(result.View, test.field)
			if !found || value != "" {
				t.Fatalf("oversized %s value was restored: found=%v value bytes=%d", test.field, found, len(value))
			}
			raw, _ := json.Marshal(result.View)
			if strings.Contains(string(raw), test.oversized) {
				t.Fatalf("oversized draft leaked into the rejected field value: %s", raw)
			}
			if !strings.Contains(string(raw), wordsFor("en").text("draft_too_large")) {
				t.Fatalf("missing draft-size explanation: %s", raw)
			}
		})
	}
}

func TestOversizedFailedDraftUsesPartialErrorUpdate(t *testing.T) {
	store := newFixtureStore()
	store.insertErr = errFixtureUnavailable
	service := newTestService(t, store)
	program := programWithService(service)
	initial := renderPage(t, program, InboxPage, "en", "")
	note := strings.Repeat("a", fieldValueMost+1)
	result, err := program.UI[InboxPage].Action(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{
		Contribution: InboxPage, Action: actionSave, Locale: "en", State: initial.State, UIVersion: 5,
		Values: map[string]string{"note": note},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.View != nil || len(result.Items) != 1 || result.Items[0].Key != "capture-problem" {
		t.Fatalf("expected only the error row to update: %+v", result)
	}
	raw, _ := json.Marshal(result)
	if err := wire.ValidateJSON("ActionResult", raw); err != nil {
		var validation *wire.ValidationError
		if errors.As(err, &validation) {
			t.Fatalf("invalid partial action result: %v\n%s", validation.Errors, raw)
		}
		t.Fatalf("invalid partial action result: %v\n%s", err, raw)
	}
	if strings.Contains(string(raw), note) {
		t.Fatalf("partial update echoed the oversized draft: %s", raw)
	}
}

func TestServiceReturnsStoreErrorsAsValues(t *testing.T) {
	service := newTestService(t, newFixtureStore())
	if _, err := service.Active(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := newFixtureStore()
	store.listErr = errors.New("read failed")
	service = newTestService(t, store)
	if _, err := service.Active(context.Background()); err == nil {
		t.Fatal("Active hid a store failure")
	}
	if _, err := service.Brief(context.Background(), testCurrentTime.Add(-time.Hour)); err == nil {
		t.Fatal("Brief hid a store failure")
	}
}
