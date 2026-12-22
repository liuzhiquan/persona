package host

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/extension/sandbox"
)

func sandboxTestEnvValues(env []string) map[string]string {
	values := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	return values
}

func TestLaunchEnvReservesExtensionSandboxMarker(t *testing.T) {
	_, legacy := compat.EnvNames(sandbox.ExtensionEnv)
	base := []string{"HOME=/tmp", sandbox.ExtensionEnv + "=1", legacy + "=1"}
	s := Spec{
		Env:      []string{"FROM_CONFIG=yes", sandbox.ExtensionEnv + "=1", legacy + "=1"},
		StartEnv: func() []string { return []string{sandbox.ExtensionEnv + "=0", legacy + "=0"} },
	}
	got := sandboxTestEnvValues(s.launchEnv(base, nil, func() int64 { return 0 }))
	if _, ok := got[sandbox.ExtensionEnv]; ok {
		t.Fatalf("inherited/configured %s survived: %q", sandbox.ExtensionEnv, got)
	}
	if _, ok := got[legacy]; ok {
		t.Fatalf("legacy alias %s survived: %q", legacy, got)
	}
	if got["FROM_CONFIG"] != "yes" {
		t.Fatalf("ordinary configuration was lost: %q", got)
	}

	for _, wrap := range [][]string{{sandbox.ExtensionEnv + "=0"}, {legacy + "=0"}} {
		got = sandboxTestEnvValues(s.launchEnv(nil, wrap, func() int64 { return 0 }))
		if _, ok := got[sandbox.ExtensionEnv]; ok {
			t.Fatalf("non-1 wrapper marker %v survived: %q", wrap, got)
		}
		if _, ok := got[legacy]; ok {
			t.Fatalf("non-1 legacy wrapper marker %v survived: %q", wrap, got)
		}
	}
}

func TestLaunchEnvSandboxedKeepsEmptyNoProxy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proxy string
	}{
		{"egress proxy", "http://127.0.0.1:3128"},
		{"strict no proxy", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := []string{"HTTP_PROXY=http://proxy.example:3128", "NO_PROXY=hub.example", "no_proxy=hub.example",
				sandbox.ExtensionEnv + "=0"}
			s := Spec{
				Env:      []string{"NO_PROXY=config.example"},
				StartEnv: func() []string { return []string{"no_proxy=start.example"} },
				Wrap:     func(string, []string) (string, []string, []string, error) { return "", nil, nil, nil },
			}
			got := sandboxTestEnvValues(s.launchEnv(base, sandbox.ProxyEnv(tc.proxy), func() int64 { return 0 }))
			if got[sandbox.ExtensionEnv] != "1" {
				t.Fatalf("sandbox marker = %q, want 1 (%q)", got[sandbox.ExtensionEnv], got)
			}
			if got["NO_PROXY"] != "" || got["no_proxy"] != "" {
				t.Fatalf("sandbox bypass lists must stay empty: %q", got)
			}
		})
	}
}

func TestLaunchEnvSandboxMarkerAloneEmptiesNoProxy(t *testing.T) {
	base := []string{"NO_PROXY=hub.example", "no_proxy=hub.example"}
	wrap := []string{sandbox.ExtensionEnv + "=1"}
	got := sandboxTestEnvValues((&Spec{}).launchEnv(base, wrap, func() int64 { return 0 }))
	if got[sandbox.ExtensionEnv] != "1" || got["NO_PROXY"] != "" || got["no_proxy"] != "" {
		t.Fatalf("sandbox environment = %q", got)
	}
}

func TestLaunchEnvUnsandboxedLoopbackNoProxy(t *testing.T) {
	const loopback = "127.0.0.1,localhost,::1"
	for _, tc := range []struct {
		name   string
		base   []string
		env    []string
		start  func() []string
		want   map[string]string
		absent []string
	}{
		{
			name:   "no proxy does not create a bypass list",
			base:   []string{"PATH=/usr/bin", "NO_PROXY=corp.example"},
			want:   map[string]string{"NO_PROXY": "corp.example"},
			absent: []string{"no_proxy"},
		},
		{
			name: "empty proxy variables do not create a bypass list",
			base: []string{"HTTP_PROXY=", "HTTPS_PROXY=", "ALL_PROXY=", "http_proxy=", "https_proxy=", "all_proxy=",
				"no_proxy=corp.example"},
			want:   map[string]string{"no_proxy": "corp.example"},
			absent: []string{"NO_PROXY"},
		},
		{
			name: "company proxy with no bypass list",
			base: []string{"HTTP_PROXY=http://proxy.example:3128"},
			want: map[string]string{"NO_PROXY": loopback, "no_proxy": loopback},
		},
		{
			name: "empty existing lists are filled",
			base: []string{"HTTPS_PROXY=http://proxy.example:3128", "NO_PROXY=", "no_proxy="},
			want: map[string]string{"NO_PROXY": loopback, "no_proxy": loopback},
		},
		{
			name: "uppercase list with existing localhost",
			base: []string{"HTTPS_PROXY=http://proxy.example:3128", "NO_PROXY=corp.example, localhost"},
			want: map[string]string{
				"NO_PROXY": "corp.example,localhost,127.0.0.1,::1",
				"no_proxy": "corp.example,localhost,127.0.0.1,::1",
			},
		},
		{
			name: "lowercase list with existing loopback IP",
			base: []string{"all_proxy=socks5://proxy.example:1080", "no_proxy=.internal,127.0.0.1"},
			want: map[string]string{
				"NO_PROXY": ".internal,127.0.0.1,localhost,::1",
				"no_proxy": ".internal,127.0.0.1,localhost,::1",
			},
		},
		{
			name: "both spellings are unioned and deduplicated",
			base: []string{"HTTP_PROXY=http://proxy.example:3128", "NO_PROXY=example.com,localhost", "no_proxy=localhost,::1"},
			want: map[string]string{
				"NO_PROXY": "example.com,localhost,::1,127.0.0.1",
				"no_proxy": "example.com,localhost,::1,127.0.0.1",
			},
		},
		{
			name: "uppercase standalone wildcard aligns lowercase spelling",
			base: []string{"HTTPS_PROXY=http://proxy.example:3128", "NO_PROXY=*", "no_proxy=example.com"},
			want: map[string]string{"NO_PROXY": "*", "no_proxy": "*"},
		},
		{
			name: "lowercase standalone wildcard aligns uppercase spelling",
			base: []string{"HTTP_PROXY=http://proxy.example:3128", "NO_PROXY=example.com", "no_proxy=*"},
			want: map[string]string{"NO_PROXY": "*", "no_proxy": "*"},
		},
		{
			name: "standalone wildcard among other entries aligns both spellings",
			base: []string{"HTTP_PROXY=http://proxy.example:3128", "NO_PROXY=*,corp.example", "no_proxy=example.com"},
			want: map[string]string{"NO_PROXY": "*", "no_proxy": "*"},
		},
		{
			name: "standalone wildcard with surrounding whitespace is still global",
			base: []string{"HTTP_PROXY=http://proxy.example:3128", "NO_PROXY= *, corp.example "},
			want: map[string]string{"NO_PROXY": "*", "no_proxy": "*"},
		},
		{
			name: "both spellings with a standalone wildcard are left as they were",
			base: []string{"HTTP_PROXY=http://proxy.example:3128", "NO_PROXY=*,corp.example", "no_proxy=*"},
			want: map[string]string{"NO_PROXY": "*,corp.example", "no_proxy": "*"},
		},
		{
			name: "suffix wildcard is preserved and still gets loopback entries",
			base: []string{"HTTPS_PROXY=http://proxy.example:3128", "NO_PROXY=*.corp.example"},
			want: map[string]string{
				"NO_PROXY": "*.corp.example,127.0.0.1,localhost,::1",
				"no_proxy": "*.corp.example,127.0.0.1,localhost,::1",
			},
		},
		{
			name: "deduplication ignores hostname case",
			base: []string{"HTTP_PROXY=http://proxy.example:3128", "NO_PROXY=LOCALHOST,127.0.0.1"},
			want: map[string]string{
				"NO_PROXY": "LOCALHOST,127.0.0.1,::1",
				"no_proxy": "LOCALHOST,127.0.0.1,::1",
			},
		},
		{
			name: "proxy from extension configuration counts",
			base: []string{"PATH=/usr/bin"},
			env:  []string{"ALL_PROXY=http://proxy.example:3128"},
			want: map[string]string{"NO_PROXY": loopback, "no_proxy": loopback},
		},
		{
			name:  "proxy from start environment counts",
			base:  []string{"PATH=/usr/bin"},
			start: func() []string { return []string{"http_proxy=http://proxy.example:3128"} },
			want:  map[string]string{"NO_PROXY": loopback, "no_proxy": loopback},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Spec{Env: tc.env, StartEnv: tc.start}
			got := sandboxTestEnvValues(s.launchEnv(tc.base, nil, func() int64 { return 0 }))
			for key, want := range tc.want {
				if got[key] != want {
					t.Errorf("%s = %q, want %q (full env %q)", key, got[key], want, got)
				}
			}
			for _, key := range tc.absent {
				if value, ok := got[key]; ok {
					t.Errorf("%s was created as %q, want absent (full env %q)", key, value, got)
				}
			}
			if _, ok := got[sandbox.ExtensionEnv]; ok {
				t.Errorf("unsandboxed launch received %s: %q", sandbox.ExtensionEnv, got)
			}
		})
	}
}
