package assistantwire

import (
	"net/url"
	"testing"
)

func TestValidUIPlacementOptionalQueries(t *testing.T) {
	for _, tc := range []struct {
		key   string
		valid func(url.Values) bool
	}{
		{UIPlacementTimelineQuery, ValidUIPlacementTimelineQuery},
		{UIPlacementComposerSlotsQuery, ValidUIPlacementComposerSlotsQuery},
	} {
		for _, query := range []url.Values{{}, {tc.key: {"1"}}} {
			if !tc.valid(query) {
				t.Errorf("%s rejected %q", tc.key, query)
			}
		}
		for _, query := range []url.Values{{tc.key: {""}}, {tc.key: {"0"}}, {tc.key: {"true"}}, {tc.key: {"1", "1"}}} {
			if tc.valid(query) {
				t.Errorf("%s accepted %q", tc.key, query)
			}
		}
	}
}

func TestUIPlacementCapabilitiesIncludesNegotiatedExtrasOnlyWhenPresent(t *testing.T) {
	all := []string{
		CapabilityUIPlacementsEntryPresentationV1, CapabilityUIPlacementsTimelineV1, CapabilityUIPlacementsComposerSlotsV1,
	}
	if got := UIPlacementCapabilities(all); len(got) != 4 {
		t.Fatalf("capabilities = %v", got)
	}
	if got := UIPlacementCapabilities(nil); len(got) != 1 || got[0] != CapabilityUIPlacementsV1 {
		t.Fatalf("base capabilities = %v", got)
	}
}
