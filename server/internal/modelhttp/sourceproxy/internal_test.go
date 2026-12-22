package sourceproxy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/modelhttp"
)

func TestResolveProxyEnvHostFallbackCIDRAndIPv6(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://host-proxy.example:8443")
	t.Setenv("HTTP_PROXY", "http://host-http.example:8080")
	t.Setenv("NO_PROXY", "10.0.0.0/8,fd00::/8,::1,.corp.local")
	t.Setenv("no_proxy", "")

	// Overlay map only overrides NO_PROXY; HTTPS_PROXY/HTTP_PROXY must fall back to host env.
	resolved := resolveProxyEnv(map[string]string{
		"NO_PROXY": "extra.local",
	})
	fn := resolved.proxyFunc()

	mustProxy := func(rawURL, want string) {
		t.Helper()
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		got, err := fn(&http.Request{URL: u})
		if err != nil {
			t.Fatalf("proxyFunc(%s) err = %v", rawURL, err)
		}
		gotStr := ""
		if got != nil {
			gotStr = got.String()
		}
		if gotStr != want {
			t.Fatalf("proxyFunc(%s) = %q, want %q", rawURL, gotStr, want)
		}
	}

	mustProxy("https://gw.example.com/v1", "http://host-proxy.example:8443")
	mustProxy("http://gw.example.com/v1", "http://host-http.example:8080")
	mustProxy("https://10.12.34.56/v1", "")    // IPv4 CIDR bypass
	mustProxy("https://[fd12::1]/v1", "")      // IPv6 CIDR bypass
	mustProxy("http://[::1]:9000/v1", "")      // IPv6 loopback bypass
	mustProxy("https://api.corp.local/v1", "") // Host NO_PROXY domain suffix
	mustProxy("https://extra.local/v1", "")    // Overlay NO_PROXY domain
}

func TestProxyLRUCapacityAndIdleTTLEviction(t *testing.T) {
	t.Setenv(modelhttp.SourceHostsEnv, "*.example.com")

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	p, err := newWithOptions(proxyOptions{
		maxLeases: 2,
		leaseTTL:  10 * time.Minute,
		now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()

	urlA, _, ok := p.Acquire("https://gw.example.com/v1", modelhttp.Source{Role: "task_agent", Todo: "todo_a"})
	if !ok {
		t.Fatal("Acquire A failed")
	}
	urlB, _, ok := p.Acquire("https://gw.example.com/v1", modelhttp.Source{Role: "task_agent", Todo: "todo_b"})
	if !ok {
		t.Fatal("Acquire B failed")
	}
	// Touch A so B becomes the LRU entry.
	urlA2, _, ok := p.Acquire("https://gw.example.com/v1", modelhttp.Source{Role: "task_agent", Todo: "todo_a"})
	if !ok || urlA2 != urlA {
		t.Fatal("Acquire A reuse failed")
	}
	// Adding C evicts B (capacity = 2), keeping A and C.
	urlC, _, ok := p.Acquire("https://gw.example.com/v1", modelhttp.Source{Role: "task_agent", Todo: "todo_c"})
	if !ok {
		t.Fatal("Acquire C failed")
	}
	if p.LeaseCount() != 2 {
		t.Fatalf("LeaseCount = %d, want 2", p.LeaseCount())
	}

	// B was evicted -> 404.
	respB, err := http.Get(urlB + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	_ = respB.Body.Close()
	if respB.StatusCode != http.StatusNotFound {
		t.Fatalf("evicted lease B status = %d, want 404", respB.StatusCode)
	}

	// Advance clock past TTL -> A and C expire on next access.
	now = now.Add(11 * time.Minute)
	respC, err := http.Get(urlC + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	_ = respC.Body.Close()
	if respC.StatusCode != http.StatusNotFound {
		t.Fatalf("expired lease C status = %d, want 404", respC.StatusCode)
	}
	if _, _, ok := p.Acquire("https://gw.example.com/v1", modelhttp.Source{Role: "task_agent", Todo: "todo_d"}); !ok {
		t.Fatal("Acquire D after TTL sweep failed")
	}
	if p.LeaseCount() != 1 {
		t.Fatalf("LeaseCount after TTL sweep = %d, want 1", p.LeaseCount())
	}
}

func TestRunChildDegradesCleanlyOnBindError(t *testing.T) {
	t.Setenv(modelhttp.SourceHostsEnv, "*.example.com")
	code, handled, err := runChildWith(
		context.Background(),
		"/nonexistent",
		[]string{"/nonexistent"},
		[]string{"GOOGLE_GEMINI_BASE_URL=https://gw.example.com/v1"},
		modelhttp.Source{Role: "task_agent", Todo: "todo_1"},
		func() (*Proxy, error) { return nil, errors.New("bind failed") },
	)
	if code != 0 || handled || err != nil {
		t.Fatalf("runChildWith(bind err) = (%d, %v, %v), want (0, false, nil)", code, handled, err)
	}
}
