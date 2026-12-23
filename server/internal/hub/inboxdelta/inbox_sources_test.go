package inboxdelta_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/inboxdelta"
)

type listAnswer struct {
	id     string
	status int
	header http.Header
	body   []byte
}

func (a listAnswer) ok() bool { return a.status >= 200 && a.status < 300 }

func answerBody(a listAnswer) (json.RawMessage, bool) {
	if !a.ok() {
		return nil, false
	}
	return json.RawMessage(a.body), true
}

func TestInboxSourceOptionsMergeKeepsDistinctConnectorLabels(t *testing.T) {
	answers := []listAnswer{
		{status: http.StatusNotFound, body: []byte(`{"error":"older manager"}`)},
		{status: http.StatusOK, body: []byte(`{"source_options":[{"source":"assistant","source_label":"Reports"}]}`)},
		{status: http.StatusOK, body: []byte(`{"source_options":[{"source":"github","source_label":"Reports"},{"source":"assistant","source_label":"Reports"}]}`)},
	}
	sourceOK := make([]bool, len(answers))
	sourceBodies := make([][]byte, len(answers))
	for i, a := range answers {
		sourceOK[i] = a.ok()
		sourceBodies[i] = a.body
	}
	w := httptest.NewRecorder()
	inboxdelta.WriteSourceOptions(w, sourceOK, sourceBodies, func() {})
	var decoded assistantwire.InboxSourceOptions
	want := []assistantwire.InboxSourceChoice{{Source: "assistant", SourceLabel: "Reports"}, {Source: "github", SourceLabel: "Reports"}}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &decoded) != nil || !slices.Equal(decoded.SourceOptions, want) {
		t.Fatalf("merged source options: %d %s", w.Code, w.Body)
	}
}

func TestWriteMergedCombinesStoredSourcesConservatively(t *testing.T) {
	answer := func(id, stored string) listAnswer {
		body := `{"as_of":"t","items":[]}`
		if stored != "" {
			body = `{"as_of":"t","items":[],"stored_sources":` + stored + `}`
		}
		return listAnswer{id: id, status: http.StatusOK, header: http.Header{}, body: []byte(body)}
	}
	for _, tc := range []struct {
		name    string
		answers []listAnswer
		want    string
	}{
		{"all old", []listAnswer{answer("a", ""), answer("b", "")}, "missing"},
		{"complete union", []listAnswer{
			answer("a", `{"lark":true,"mail":false}`), answer("b", `{"lark":false,"mail":true}`),
		}, "value"},
		{"known empty and stored", []listAnswer{
			answer("a", `{"lark":false,"mail":false}`), answer("b", `{"lark":true,"mail":false}`),
		}, "value"},
		{"mixed old and new", []listAnswer{answer("a", `{"lark":true,"mail":false}`), answer("b", "")}, "null"},
		{"explicit unknown", []listAnswer{answer("a", `{"lark":true,"mail":false}`), answer("b", "null")}, "null"},
		{"failed manager", []listAnswer{
			answer("a", `{"lark":true,"mail":false}`),
			{id: "b", status: http.StatusServiceUnavailable, header: http.Header{}, body: []byte(`{"error":"down"}`)},
		}, "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := inboxdelta.StoredSources(len(tc.answers), func(i int) (json.RawMessage, bool) {
				raw, ok := answerBody(tc.answers[i])
				if !ok {
					return nil, false
				}
				var answer map[string]json.RawMessage
				_ = json.Unmarshal(raw, &answer)
				stored, present := answer["stored_sources"]
				return stored, present
			})
			if set == nil {
				set = map[string]json.RawMessage{}
			}
			w := httptest.NewRecorder()
			apierr.WriteJSON(w, set)
			var top map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &top); err != nil {
				t.Fatal(err)
			}
			raw, present := top["stored_sources"]
			switch tc.want {
			case "missing":
				if present {
					t.Fatalf("stored_sources %s, want absent", raw)
				}
			case "null":
				if !present || string(raw) != "null" {
					t.Fatalf("stored_sources %s (present %v), want null", raw, present)
				}
			case "value":
				var stored assistantwire.InboxStoredSources
				if !present || json.Unmarshal(raw, &stored) != nil || !stored.Lark || !stored.Mail && tc.name == "complete union" {
					t.Fatalf("stored_sources %s, want the managers' union", raw)
				}
				if tc.name == "known empty and stored" && (!stored.Lark || stored.Mail) {
					t.Fatalf("stored_sources %s, want Lark only", raw)
				}
			}
		})
	}
}
