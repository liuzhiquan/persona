package uiplacements_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/uiplacements"
	"github.com/nwverse/persona/server/internal/domainkit/opt"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
	"pgregory.net/rapid"
)

type rpTimelineLayer struct {
	position   string
	disclosure string
	grouping   string
	style      string
}

type rpTimelineProjection struct {
	position        uiplacements.TimelinePosition
	disclosure      uiplacements.TimelineDisclosure
	grouping        uiplacements.TimelineGrouping
	style           uiplacements.TimelineStyle
	positionScope   uiplacements.Scope
	disclosureScope uiplacements.Scope
	groupingScope   uiplacements.Scope
	styleScope      uiplacements.Scope
}

func (v *rpTimelineProjection) VisitTimelinePosition(class uiplacements.TimelineClass, value uiplacements.TimelinePosition, scope uiplacements.Scope) {
	if class == rpTimelineClass("mode_change") {
		v.position, v.positionScope = value, scope
	}
}

func (v *rpTimelineProjection) VisitTimelineDisclosure(class uiplacements.TimelineClass, value uiplacements.TimelineDisclosure, scope uiplacements.Scope) {
	if class == rpTimelineClass("mode_change") {
		v.disclosure, v.disclosureScope = value, scope
	}
}

func (v *rpTimelineProjection) VisitTimelineGrouping(class uiplacements.TimelineClass, value uiplacements.TimelineGrouping, scope uiplacements.Scope) {
	if class == rpTimelineClass("mode_change") {
		v.grouping, v.groupingScope = value, scope
	}
}

func (v *rpTimelineProjection) VisitTimelineStyle(class uiplacements.TimelineClass, value uiplacements.TimelineStyle, scope uiplacements.Scope) {
	if class == rpTimelineClass("mode_change") {
		v.style, v.styleScope = value, scope
	}
}

func rpTimelineClass(raw string) uiplacements.TimelineClass {
	class, _ := outcome.Unpack(uiplacements.ParseStoredTimelineClass(raw))
	return class
}

func rpTimelinePosition(raw string) uiplacements.TimelinePosition {
	return outcome.Must("timeline position", uiplacements.ParseTimelinePosition(raw))
}

func rpTimelineDisclosure(raw string) uiplacements.TimelineDisclosure {
	return outcome.Must("timeline disclosure", uiplacements.ParseTimelineDisclosure(raw))
}

func rpTimelineGrouping(raw string) uiplacements.TimelineGrouping {
	return outcome.Must("timeline grouping", uiplacements.ParseTimelineGrouping(raw))
}

func rpTimelineStyle(raw string) uiplacements.TimelineStyle {
	return outcome.Must("timeline style", uiplacements.ParseTimelineStyle(raw))
}

func rpTimelinePositionOption(raw string) opt.Option[uiplacements.TimelinePosition] {
	if raw == "" {
		return opt.None[uiplacements.TimelinePosition]()
	}
	return opt.Some(rpTimelinePosition(raw))
}

func rpTimelineDisclosureOption(raw string) opt.Option[uiplacements.TimelineDisclosure] {
	if raw == "" {
		return opt.None[uiplacements.TimelineDisclosure]()
	}
	return opt.Some(rpTimelineDisclosure(raw))
}

func rpTimelineGroupingOption(raw string) opt.Option[uiplacements.TimelineGrouping] {
	if raw == "" {
		return opt.None[uiplacements.TimelineGrouping]()
	}
	return opt.Some(rpTimelineGrouping(raw))
}

func rpTimelineStyleOption(raw string) opt.Option[uiplacements.TimelineStyle] {
	if raw == "" {
		return opt.None[uiplacements.TimelineStyle]()
	}
	return opt.Some(rpTimelineStyle(raw))
}

func rpTimelineBucket(scope string, layer rpTimelineLayer) uiplacements.TimelineBucket {
	var entries []uiplacements.TimelineEntry
	if layer.position != "" {
		entries = append(entries, uiplacements.NewTimelineEntry(
			rpTimelineClass("mode_change"), rpTimelinePositionOption(layer.position)))
	}
	return uiplacements.NewTimelineBucket(uiplacements.ParseScope(scope), entries, uiplacements.NewTimelineScene(
		rpTimelineDisclosureOption(layer.disclosure), rpTimelineGroupingOption(layer.grouping), rpTimelineStyleOption(layer.style)))
}

func rpTimelineLayerDraw(t *rapid.T, prefix string) rpTimelineLayer {
	draw := func(name string, values []string) string {
		if !rapid.Bool().Draw(t, prefix+"-set-"+name) {
			return ""
		}
		return rapid.SampledFrom(values).Draw(t, prefix+"-"+name)
	}
	return rpTimelineLayer{
		position:   draw("position", []string{"inside", "outside"}),
		disclosure: draw("disclosure", []string{"collapsed", "expanded"}),
		grouping:   draw("grouping", []string{"adjacent", "same_class", "single"}),
		style:      draw("style", []string{"compact", "card"}),
	}
}

// TestTimelineRapidInheritanceIsMonotonicPerLeaf applies random independent leaves through global -> form factor ->
// client in baseline and then overrides. The narrowest later writer must win each leaf without disturbing siblings.
func TestTimelineRapidInheritanceIsMonotonicPerLeaf(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		form := rapid.SampledFrom([]string{"compact", "regular"}).Draw(t, "form")
		scopes := []string{"global", form, "web:" + form}
		var baseline, overrides []uiplacements.TimelineBucket
		var baselineModel, overrideModel [3]rpTimelineLayer
		for i, scope := range scopes {
			baselineModel[i] = rpTimelineLayerDraw(t, "baseline-"+scope)
			if baselineModel[i] != (rpTimelineLayer{}) {
				baseline = append(baseline, rpTimelineBucket(scope, baselineModel[i]))
			}
			overrideModel[i] = rpTimelineLayerDraw(t, "override-"+scope)
			if overrideModel[i] != (rpTimelineLayer{}) {
				overrides = append(overrides, rpTimelineBucket(scope, overrideModel[i]))
			}
		}
		timeline, failure := outcome.Unpack(uiplacements.RestoreTimeline(
			uiplacements.ParseTimelineAdoption("adopted"), baseline, overrides))
		if failure != nil {
			t.Fatalf("restore: %v", failure)
		}
		recommendation := uiplacements.NewTimelineRecommendation(nil, nil)
		view, failure := outcome.Unpack(uiplacements.ProjectTimeline(timeline, recommendation, uiplacements.ParseScope(scopes[2])))
		if failure != nil {
			t.Fatalf("project: %v", failure)
		}
		got := &rpTimelineProjection{}
		view.Accept(got)

		want := rpTimelineProjection{}
		apply := func(scope string, layer rpTimelineLayer) {
			if layer.position != "" {
				want.position, want.positionScope = rpTimelinePosition(layer.position), uiplacements.ParseScope(scope)
			}
			if layer.disclosure != "" {
				want.disclosure, want.disclosureScope = rpTimelineDisclosure(layer.disclosure), uiplacements.ParseScope(scope)
			}
			if layer.grouping != "" {
				want.grouping, want.groupingScope = rpTimelineGrouping(layer.grouping), uiplacements.ParseScope(scope)
			}
			if layer.style != "" {
				want.style, want.styleScope = rpTimelineStyle(layer.style), uiplacements.ParseScope(scope)
			}
		}
		for i, scope := range scopes {
			apply(scope, baselineModel[i])
		}
		for i, scope := range scopes {
			apply(scope, overrideModel[i])
		}
		if *got != want {
			t.Fatalf("projection mismatch:\n got %+v\nwant %+v", *got, want)
		}
	})
}

func TestTimelineRapidHardLockedClassesAlwaysRejected(t *testing.T) {
	owner := mustRPOwner("hub_public", "example-hub", "layout-manager")
	emptySheet, failure := outcome.Unpack(uiplacements.RestoreSheet(nil))
	if failure != nil {
		t.Fatal(failure)
	}
	layout := uiplacements.NewLayout(owner, mustRPRevision("timeline-base"), emptySheet, emptySheet)
	digest, failure := outcome.Unpack(uiplacements.ParseDigest("timeline-digest"))
	if failure != nil {
		t.Fatal(failure)
	}
	choices, failure := outcome.Unpack(uiplacements.NewChoices(nil, nil, nil))
	if failure != nil {
		t.Fatal(failure)
	}
	recommendation := uiplacements.NewRecommendation(digest, emptySheet, choices)
	rapid.Check(t, func(t *rapid.T) {
		class := rapid.SampledFrom([]string{"protected", "unknown", "future_unregistered", ""}).Draw(t, "class")
		command := uiplacements.NewSetTimelinePosition(
			uiplacements.ParseScope("global"), rpTimelineClass(class),
			outcome.Must("timeline position", uiplacements.ParseTimelinePosition("inside")))
		batch := uiplacements.NewBatch(owner, mustRPRevision("timeline-base"), []uiplacements.Command{command})
		if _, failure := outcome.Unpack(uiplacements.Decide(layout, recommendation, batch, mustRPRevision("timeline-next"))); failure == nil {
			t.Fatalf("class %q was accepted", class)
		}
	})
}
