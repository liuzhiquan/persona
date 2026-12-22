package uiplacements_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/uiplacements"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

func TestTimelineWriteParsersAcceptOnlyClosedValues(t *testing.T) {
	parsers := []struct {
		name  string
		valid []string
		parse func(string) bool
	}{
		{"class", []string{"mode_change"}, func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseTimelineClass(raw))
			return failure == nil
		}},
		{"position", []string{"inside", "outside"}, func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseTimelinePosition(raw))
			return failure == nil
		}},
		{"disclosure", []string{"collapsed", "expanded"}, func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseTimelineDisclosure(raw))
			return failure == nil
		}},
		{"grouping", []string{"adjacent", "same_class", "single"}, func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseTimelineGrouping(raw))
			return failure == nil
		}},
		{"style", []string{"compact", "card"}, func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseTimelineStyle(raw))
			return failure == nil
		}},
		{"leaf", []string{"position", "initial_disclosure", "grouping", "style"}, func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseTimelineLeaf(raw))
			return failure == nil
		}},
	}
	for _, parser := range parsers {
		t.Run(parser.name, func(t *testing.T) {
			for _, raw := range parser.valid {
				if !parser.parse(raw) {
					t.Fatalf("known value %q rejected", raw)
				}
			}
			for _, raw := range []string{"", "future_value", "unknown"} {
				if parser.parse(raw) {
					t.Fatalf("unknown value %q accepted for a write", raw)
				}
			}
		})
	}
}

func TestTimelineStoredParsersPreserveUnknownButRejectEmpty(t *testing.T) {
	parsers := []struct {
		name  string
		parse func(string) bool
	}{
		{"class", func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseStoredTimelineClass(raw))
			return failure == nil
		}},
		{"position", func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseStoredTimelinePosition(raw))
			return failure == nil
		}},
		{"disclosure", func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseStoredTimelineDisclosure(raw))
			return failure == nil
		}},
		{"grouping", func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseStoredTimelineGrouping(raw))
			return failure == nil
		}},
		{"style", func(raw string) bool {
			_, failure := outcome.Unpack(uiplacements.ParseStoredTimelineStyle(raw))
			return failure == nil
		}},
	}
	for _, parser := range parsers {
		t.Run(parser.name, func(t *testing.T) {
			if parser.parse("") {
				t.Fatal("empty stored value accepted")
			}
			if !parser.parse("future_value_from_a_newer_peer") {
				t.Fatal("non-empty unknown stored value was rejected")
			}
		})
	}
}
