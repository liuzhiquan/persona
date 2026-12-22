package updateprogram_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/hub/updateprogram"
	"github.com/nwverse/persona/server/internal/update"
)

func TestWebDevelopmentBuildRespectsConfiguredUpdateSource(t *testing.T) {
	for _, tc := range []struct {
		name, configured, wantURL, wantFrom string
		invalid, privateOnly                bool
	}{
		{name: "custom", configured: "https://mirror.example.com/dl/", wantURL: "https://mirror.example.com/dl", wantFrom: "hub.json"},
		{name: "invalid", configured: "https://mirror.example.com/dl/latest.json", invalid: true},
		{name: "invalid in private network mode", configured: "https://mirror.example.com/dl/latest.json", invalid: true, privateOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := update.Make("web-dev-fixture", update.Release, "202611171200", "")
			s := updateprogram.ResolveSource(updateprogram.SourceInput{
				Build: build, Version: "web-dev-fixture", ConfiguredURL: tc.configured,
				PrivateOnly: tc.privateOnly, HasConfig: true,
			})
			if s.URL != tc.wantURL || s.From != tc.wantFrom || (s.URLErr != nil) != tc.invalid {
				t.Fatalf("update source: %+v", s)
			}
			if tc.invalid {
				if key, _ := updateprogram.WhyNotKey(build, "web-dev-fixture", func() error { return s.URLErr }, tc.privateOnly); key != "bad_source" {
					t.Fatalf("reason = %q, want bad_source", key)
				}
			}
		})
	}
}
