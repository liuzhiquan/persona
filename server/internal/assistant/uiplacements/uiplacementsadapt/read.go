package uiplacementsadapt

import (
	"github.com/nwverse/persona/server/internal/assistant/uiplacements"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

// Read prepares the canonical layout and its effective buckets from one committed setting.
func Read(current Record, recommendation assistantwire.UIPlacementRecommendation) (assistantwire.UIPlacementState, error) {
	row, layout, err := decodeRow(current)
	if err != nil {
		return assistantwire.UIPlacementState{}, err
	}
	rec, err := readRecommendation(recommendation)
	if err != nil {
		return assistantwire.UIPlacementState{}, err
	}
	state := assistantwire.UIPlacementState{
		Layout: row.Value().receipt(current.EntryPresentation, current.ComposerSlots), Recommendation: recommendation, Effective: []assistantwire.UIPlacementBucket{},
		ProtectedUndo: ProtectedUndoProjection(row.Value()),
	}
	projectTimelineMembership(&state.Layout, current.IncludeTimeline)
	scopes := projectionScopes(state.Layout, recommendation)
	if current.IncludeTimeline {
		scopes = timelineProjectionScopes(scopes, state.Layout.Timeline, recommendation.Timeline)
	}
	for _, scope := range scopes {
		view, failure := outcome.Unpack(uiplacements.Project(layout, rec, uiplacements.ParseScope(string(scope))))
		if failure == nil {
			state.Effective = append(state.Effective, sheetToWire(view)...)
		}
		// Scopes this domain version cannot project remain in the accepted layout and stored row.
		if !current.IncludeTimeline {
			continue
		}
		timelineView, failure := outcome.Unpack(uiplacements.ProjectLayoutTimeline(layout, rec, uiplacements.ParseScope(string(scope))))
		if failure != nil {
			continue
		}
		visitor := effectiveTimelineVisitor{value: assistantwire.UIPlacementTimelineBucket{Scope: scope}}
		timelineView.Accept(&visitor)
		state.EffectiveTimeline = append(state.EffectiveTimeline, visitor.value)
	}
	row.Value().effectiveComposer(state.Effective, current.EntryPresentation)
	if current.EntryPresentation && !current.ComposerSlots {
		state.Recommendation.Baseline = legacyComposerSlots(state.Recommendation.Baseline)
		state.Effective = legacyComposerSlots(state.Effective)
	}
	return state, nil
}

// timelineProjectionScopes adds every scope named by accepted or recommended timeline buckets without changing the
// inherited global, form-factor and client order already produced by projectionScopes.
func timelineProjectionScopes(scopes []assistantwire.UIPlacementScope, section *assistantwire.UIPlacementTimelineSection, recommendation *assistantwire.UIPlacementTimelineRecommendation) []assistantwire.UIPlacementScope {
	seen := make(map[assistantwire.UIPlacementScope]bool, len(scopes))
	for _, scope := range scopes {
		seen[scope] = true
	}
	add := func(buckets []assistantwire.UIPlacementTimelineBucket) {
		for _, bucket := range buckets {
			if bucket.Scope == "" || seen[bucket.Scope] {
				continue
			}
			seen[bucket.Scope] = true
			scopes = append(scopes, bucket.Scope)
		}
	}
	if section != nil {
		add(section.Baseline)
		add(section.Overrides)
	}
	if recommendation != nil {
		add(recommendation.Baseline)
	}
	return scopes
}

type effectiveTimelineVisitor struct {
	value assistantwire.UIPlacementTimelineBucket
}

func (v *effectiveTimelineVisitor) VisitTimelinePosition(class uiplacements.TimelineClass, position uiplacements.TimelinePosition, _ uiplacements.Scope) {
	entry := assistantwire.UIPlacementTimelineEntry{ClassID: assistantwire.UIPlacementTimelineClassID(class.Wire())}
	if raw := position.Wire(); raw != "" {
		entry.Position = assistantwire.UIPlacementTimelinePosition(raw)
	}
	v.value.Entries = append(v.value.Entries, entry)
}

func (v *effectiveTimelineVisitor) VisitTimelineDisclosure(_ uiplacements.TimelineClass, value uiplacements.TimelineDisclosure, _ uiplacements.Scope) {
	if raw := value.Wire(); raw != "" {
		v.value.InitialDisclosure = assistantwire.UIPlacementTimelineDisclosure(raw)
	}
}

func (v *effectiveTimelineVisitor) VisitTimelineGrouping(_ uiplacements.TimelineClass, value uiplacements.TimelineGrouping, _ uiplacements.Scope) {
	if raw := value.Wire(); raw != "" {
		v.value.Grouping = assistantwire.UIPlacementTimelineGrouping(raw)
	}
}

func (v *effectiveTimelineVisitor) VisitTimelineStyle(_ uiplacements.TimelineClass, value uiplacements.TimelineStyle, _ uiplacements.Scope) {
	if raw := value.Wire(); raw != "" {
		v.value.Style = assistantwire.UIPlacementTimelineStyle(raw)
	}
}

func (row storedLayout) receipt(unified, composerSlots bool) assistantwire.UIPlacementLayout {
	layout := row.layout(unified)
	if !unified {
		legacyPresentation(layout.Baseline)
		legacyPresentation(layout.Overrides)
	} else if !composerSlots {
		layout.Baseline = legacyComposerSlots(layout.Baseline)
		layout.Overrides = legacyComposerSlots(layout.Overrides)
	}
	return layout
}

func projectionScopes(layout assistantwire.UIPlacementLayout, recommendation assistantwire.UIPlacementRecommendation) []assistantwire.UIPlacementScope {
	// Shared projections also serve clients that have yet to edit their own scope. Materialize any other scope
	// named by the layout or recommendation and let the domain decide whether it can be projected.
	scopes := []assistantwire.UIPlacementScope{"global", "compact", "regular"}
	seen := make(map[assistantwire.UIPlacementScope]bool, len(scopes))
	for _, scope := range scopes {
		seen[scope] = true
	}
	add := func(scope assistantwire.UIPlacementScope) {
		if !seen[scope] {
			scopes = append(scopes, scope)
			seen[scope] = true
		}
	}
	for _, buckets := range [][]assistantwire.UIPlacementBucket{layout.Baseline, layout.Overrides, recommendation.Baseline} {
		for _, bucket := range buckets {
			add(bucket.Scope)
		}
	}
	for _, choice := range recommendation.VariantChoices {
		add(choice.Scope)
	}
	for _, choice := range recommendation.EntryChoices {
		add(choice.Scope)
	}
	for _, choice := range recommendation.IndentChoices {
		add(choice.Scope)
	}
	return scopes
}
