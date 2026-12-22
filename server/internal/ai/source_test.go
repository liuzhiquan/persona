package ai

import (
	"context"
	"net/http"
	"testing"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/spendcap"
)

type sourceTransport func(*http.Request) (*http.Response, error)

func (f sourceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDirectModelSourceAllProtocolsAndDestinations(t *testing.T) {
	for _, api := range []string{"messages", "responses", "chat"} {
		for _, tc := range []struct{ hosts, base, role string }{
			{"", "https://gw.example.com", ""},
			{"*.example.com", "https://gw.example.com", "background"},
			{"*.example.com", "https://api.anthropic.com", ""},
			{"*.example.com", "https://api.openai.com", ""},
		} {
			t.Run(api+"/"+tc.hosts+"/"+tc.base, func(t *testing.T) {
				t.Setenv(modelhttp.SourceHostsEnv, tc.hosts)
				calls := 0
				c := NewWith(Config{API: api, BaseURL: tc.base, APIKey: "example-key", Model: "model", Headers: map[string]string{"X-Team": "blue", "x-persona-role": "stale", "X-Persona-Todo": "todo_old"}}, sourceTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Header.Get(modelhttp.RoleHeader) != tc.role || r.Header.Get(modelhttp.TodoHeader) != "" || r.Header.Get("X-Team") != "blue" {
						t.Fatalf("headers=%v", r.Header)
					}
					return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
				}))
				_, _ = c.Complete(context.Background(), "system", "example", 8)
				if calls != 1 {
					t.Fatalf("calls=%d", calls)
				}
			})
		}
	}
}

func TestSourceHeadersDoNotFollowCrossOriginRedirect(t *testing.T) {
	t.Setenv(modelhttp.SourceHostsEnv, "*.example.com")
	previous, _ := http.NewRequest("POST", "https://gw.example.com/v1/messages", nil)
	next, _ := http.NewRequest("GET", "https://api.anthropic.com/", nil)
	modelhttp.Source{Role: "routine", Todo: "todo_1", Routine: "routine_1"}.Apply(next.Header)
	if err := checkRedirect(next, []*http.Request{previous}); err != nil {
		t.Fatal(err)
	}
	for name := range next.Header {
		if modelhttp.SourceHeader(name) {
			t.Fatal("source leaked across origins")
		}
	}
}

func TestDirectModelSourcePurposeFromSpendCapCaller(t *testing.T) {
	t.Setenv(modelhttp.SourceHostsEnv, "*.example.com")
	for _, tc := range []struct {
		name, api, base, caller, wantRole, wantPurpose string
	}{
		{"extension caller messages", "messages", "https://gw.example.com", "extension:demo-ext", "background", "extension.demo-ext"},
		{"purpose caller responses", "responses", "https://gw.example.com", "purpose:triage_sort", "background", "triage_sort"},
		{"direct caller chat", "chat", "https://gw.example.com", "models.probe", "background", "models.probe"},
		{"official destination strips", "messages", "https://api.anthropic.com", "extension:demo-ext", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := NewWith(Config{API: tc.api, BaseURL: tc.base, APIKey: "example-key", Model: "model"}, sourceTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get(modelhttp.RoleHeader) != tc.wantRole ||
					r.Header.Get(modelhttp.PurposeHeader) != tc.wantPurpose ||
					r.Header.Get(modelhttp.RoutineHeader) != "" {
					t.Fatalf("headers=%v", r.Header)
				}
				return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
			}))
			ctx := spendcap.WithCaller(context.Background(), "api", tc.caller)
			_, _ = c.Complete(ctx, "system", "example", 8)
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
}
