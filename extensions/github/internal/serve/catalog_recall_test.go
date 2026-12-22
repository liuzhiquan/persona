package serve

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/github/internal/connector"
	"github.com/nwverse/persona-extensions/extensions/github/internal/proto"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

type catalogRecallFake struct {
	fake
	recallCalls int
	recallErr   error
}

func (f *catalogRecallFake) Manifest() connector.Manifest {
	return connector.Manifest{
		Capabilities: []connector.Capability{connector.CapStatus, connector.CapCatalog, connector.CapRecall},
		Unlisted:     []string{"github_ci_snapshot_v1"},
		Autolinks:    []string{"#"},
		VisibleWrites: []connector.VisibleWrite{{
			Action: "github_comment", Audience: "human_external", Format: "markdown", VisibleTextFields: []string{"body"},
		}},
	}
}

func (f *catalogRecallFake) CatalogTools() []proto.Tool {
	return []proto.Tool{{Name: "github_search", Description: "Search", InputSchema: json.RawMessage(`{"type":"object"}`)}}
}

func (f *catalogRecallFake) CatalogCall(_ context.Context, tool string, _ json.RawMessage) (string, error) {
	if tool == "bad" {
		return "", connector.ErrUnknownCatalogTool
	}
	return "ran " + tool, nil
}

func (f *catalogRecallFake) CanRecall(action string) bool { return action == "github_comment" }

func (f *catalogRecallFake) Recall(context.Context, string, string, json.RawMessage) error {
	f.recallCalls++
	return f.recallErr
}

func TestCatalogMethodsAndMetadata(t *testing.T) {
	f := &catalogRecallFake{}
	s := &server{c: f}
	got, err := call(t, s, MCatalog, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	catalog := got.(wire.ConnectorCatalog)
	if len(catalog.Sources) != 1 || catalog.Sources[0].ID != "github" || len(catalog.Sources[0].Tools) != 1 {
		t.Fatalf("catalog %+v", catalog)
	}
	tool := catalog.Sources[0].Tools[0]
	if tool.Name != "search" || !tool.ReadOnly || tool.Description != "Search" {
		t.Fatalf("catalog tool %+v", tool)
	}
	if got, err := call(t, s, MCatalogDo, `{"source":"github","tool":"search","args":{"query":"x"}}`); err != nil || got.(CallResult).Text != "ran search" {
		t.Fatalf("catalog.call: %+v %v", got, err)
	}
	for _, params := range []string{`{"source":"other","tool":"search"}`, `{"source":"github","tool":"bad"}`} {
		_, err := call(t, s, MCatalogDo, params)
		var e *ext.Error
		if !errors.As(err, &e) || e.Code != wire.ErrorCodeNoContribution {
			t.Errorf("%s: %v", params, err)
		}
	}

	m := ManifestOf(f)
	item := ItemOf(m)
	if len(item.VisibleWrites) != 1 || item.VisibleWrites[0].Action != "github_comment" || len(item.Autolinks) != 1 || item.Autolinks[0] != "#" {
		t.Fatalf("item metadata %+v", item)
	}
	proxy := m.Of()
	if len(proxy.VisibleWrites) != 1 || len(proxy.Autolinks) != 1 {
		t.Fatalf("proxy metadata %+v", proxy)
	}
}

func TestRecallMethodsMapOutcomesAndDeduplicateRequestIDs(t *testing.T) {
	f := &catalogRecallFake{}
	s := &server{c: f}
	got, err := call(t, s, MRecallCan, `{"action":"github_comment"}`)
	if err != nil || !got.(wire.ConnectorRecallCanResult).Can {
		t.Fatalf("recall.can: %+v %v", got, err)
	}
	params := `{"request_id":"recall-1","action":"github_comment","message_ref":"9001","target":{"ref":"o/r#1"}}`
	for range 2 {
		got, err = call(t, s, MRecallDo, params)
		if err != nil {
			t.Fatal(err)
		}
		result := got.(wire.ConnectorRecallDoResult)
		if result.Status != wire.ConnectorRecallOutcomeDone {
			t.Fatalf("recall result %+v", result)
		}
	}
	if f.recallCalls != 1 {
		t.Fatalf("the same recall request id ran %d times", f.recallCalls)
	}
	if _, err := call(t, s, MRecallDo, `{"action":"github_comment"}`); err == nil {
		t.Fatal("recall.do without a request_id was accepted")
	}

	for i, tc := range []struct {
		err  error
		want string
	}{
		{connector.ErrRecallCannot, wire.ConnectorRecallOutcomeNotRecallable},
		{connector.ErrRecallUnknown, wire.ConnectorRecallOutcomeUnknown},
		{connector.ErrRecallUnavailable, wire.ConnectorRecallOutcomeUnavailable},
		{errors.New("refused"), wire.ConnectorRecallOutcomeRefused},
	} {
		f.recallErr = tc.err
		got, err = call(t, s, MRecallDo, `{"request_id":"outcome-`+strconv.Itoa(i)+`","action":"github_comment","message_ref":"1"}`)
		if err != nil || got.(wire.ConnectorRecallDoResult).Status != tc.want {
			t.Errorf("%v: %+v %v, want %s", tc.err, got, err, tc.want)
		}
	}
}
