package uiplacementsadapt_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/uiplacements/uiplacementsadapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

const (
	mixedActionsRegion = "core/composer.actions"
	mixedModelID       = "core/composer.model"
	mixedMeterID       = "core/composer.context-meter"
	mixedSourceID      = "core/composer.status-source"
	mixedQuotaID       = "core/composer.status-quota"
	mixedWorkspaceID   = "core/composer.status-workspace"
)

func mixedComposerBaseline() []assistantwire.UIPlacementBucket {
	binding := &assistantwire.UIPlacementBinding{Hosts: []string{"web"}}
	entry := func(id assistantwire.UIPlacementID) assistantwire.UIPlacementEntry {
		return assistantwire.UIPlacementEntry{ID: id, Binding: binding, Visibility: "pinned"}
	}
	// The non-status model first makes arrangeComposer move the status group, so prepareMoves seeds a full order.
	return []assistantwire.UIPlacementBucket{{
		Scope: "global", RegionID: mixedActionsRegion,
		Entries: []assistantwire.UIPlacementEntry{
			entry(mixedModelID), entry(mixedSourceID), entry(mixedMeterID), entry(mixedQuotaID), entry(mixedWorkspaceID),
		},
	}}
}

func mixedTimelineRecommendation() assistantwire.UIPlacementRecommendation {
	return assistantwire.UIPlacementRecommendation{
		Digest:   "timeline-preview",
		Baseline: mixedComposerBaseline(),
		Timeline: &assistantwire.UIPlacementTimelineRecommendation{
			Catalog: []assistantwire.UIPlacementTimelineCatalogEntry{{
				ClassID: "supervision", DefaultPosition: "inside",
			}},
			Baseline: []assistantwire.UIPlacementTimelineBucket{{
				Scope: "global",
				Entries: []assistantwire.UIPlacementTimelineEntry{{
					ClassID: "supervision", Position: "inside",
				}},
				InitialDisclosure: "collapsed", Grouping: "adjacent", Style: "compact",
			}},
		},
	}
}

func mixedTimelineAdoption(revision assistantwire.UIPlacementRevision) assistantwire.UIPlacementOp {
	return assistantwire.UIPlacementOp{
		Op: assistantwire.UIPlacementOpAdoptTimelineBaseline, Revision: revision,
		RecommendationDigest: "timeline-preview",
	}
}

func mixedMove() assistantwire.UIPlacementOp {
	target := assistantwire.UIPlacementTarget{Scope: "web:regular", RegionID: mixedActionsRegion, ID: mixedModelID}
	return assistantwire.UIPlacementOp{Op: assistantwire.UIPlacementOpMoveBefore, Target: &target, BeforeID: mixedMeterID}
}

func mixedPosition(scope assistantwire.UIPlacementScope, class assistantwire.UIPlacementTimelineClassID, position assistantwire.UIPlacementTimelinePosition) assistantwire.UIPlacementOp {
	return assistantwire.UIPlacementOp{Op: assistantwire.UIPlacementOpSetTimelinePosition, Scope: scope, ClassID: class, Position: position}
}

func mixedScene(scope assistantwire.UIPlacementScope, disclosure assistantwire.UIPlacementTimelineDisclosure, grouping assistantwire.UIPlacementTimelineGrouping, style assistantwire.UIPlacementTimelineStyle) assistantwire.UIPlacementOp {
	return assistantwire.UIPlacementOp{
		Op: assistantwire.UIPlacementOpSetTimelineScene, Scope: scope,
		InitialDisclosure: disclosure, Grouping: grouping, Style: style,
	}
}

func mixedClearPosition(scope assistantwire.UIPlacementScope, class assistantwire.UIPlacementTimelineClassID) assistantwire.UIPlacementOp {
	leaf := assistantwire.UIPlacementTimelineLeafPosition
	return assistantwire.UIPlacementOp{
		Op: assistantwire.UIPlacementOpClearTimelineOverride, Scope: scope, ClassID: class, TimelineLeaf: &leaf,
	}
}

func storedTimeline(t *testing.T, record uiplacementsadapt.Record) *assistantwire.UIPlacementTimelineSection {
	t.Helper()
	var layout assistantwire.UIPlacementLayout
	if err := json.Unmarshal(record.Stored, &layout); err != nil {
		t.Fatal(err)
	}
	return layout.Timeline
}

func cloneTimeline(t *testing.T, section *assistantwire.UIPlacementTimelineSection) assistantwire.UIPlacementTimelineSection {
	t.Helper()
	raw, err := json.Marshal(section)
	if err != nil {
		t.Fatal(err)
	}
	var clone assistantwire.UIPlacementTimelineSection
	if err := json.Unmarshal(raw, &clone); err != nil {
		t.Fatal(err)
	}
	return clone
}

func prepareMixedTimelineRow(t *testing.T) (uiplacementsadapt.Record, assistantwire.UIPlacementRecommendation) {
	t.Helper()
	rec := mixedTimelineRecommendation()
	row, err := uiplacementsadapt.Initialize(uiplacementsadapt.Record{}, presentationOwner(), "r1", mixedComposerBaseline())
	if err != nil {
		t.Fatal(err)
	}
	row.EntryPresentation = true
	adopted := patchLayout(t, row, rec, "r2", mixedTimelineAdoption("r1"))
	withOverrides := patchLayout(t, adopted, rec, "r3",
		mixedPosition("global", "mode_change", "inside"),
		mixedScene("global", "expanded", "single", "card"),
		mixedPosition("regular", "device_handoff", "outside"),
		mixedScene("regular", "collapsed", "same_class", "compact"),
		mixedPosition("web:regular", "today_briefing", "outside"),
		mixedScene("web:regular", "expanded", "same_class", "card"),
	)
	withOverrides.IncludeTimeline = true
	// Composer writes normally split status entries into their legacy region. Restore one unsorted actions bucket so
	// the next move actually runs arrangeComposer and seeds an order through prepareMoves.
	var layout assistantwire.UIPlacementLayout
	if err := json.Unmarshal(withOverrides.Stored, &layout); err != nil {
		t.Fatal(err)
	}
	layout.Baseline = mixedComposerBaseline()
	layout.Overrides = []assistantwire.UIPlacementBucket{}
	raw, err := json.Marshal(layout)
	if err != nil {
		t.Fatal(err)
	}
	withOverrides.Stored = raw
	return withOverrides, rec
}

// A composer move rebuilds the legacy sheets. The rebuild must carry the decoded timeline through, so a mixed
// no-op timeline clear cannot replace the adopted section with an empty one.
func TestMixedComposerMoveAndNoopClearPreservesTimeline(t *testing.T) {
	current, rec := prepareMixedTimelineRow(t)
	before := storedTimeline(t, current)
	if before == nil || !before.Adopted || len(before.Baseline) != 1 || len(before.Overrides) != 3 {
		t.Fatalf("unexpected starting timeline: %+v", before)
	}

	updated := patchLayout(t, current, rec, "r4", mixedMove(), mixedClearPosition("web:regular", "draft_suggestion"))
	after := storedTimeline(t, updated)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("no-op clear changed the timeline:\nbefore %s\nafter  %s", encodeTimelineForTest(t, before), encodeTimelineForTest(t, after))
	}
}

// A real timeline write in the same mixed batch keeps every unrelated bucket and entry and adds only its own leaf.
func TestMixedComposerMoveAndPositionPreservesOtherScopes(t *testing.T) {
	current, rec := prepareMixedTimelineRow(t)
	before := storedTimeline(t, current)
	want := cloneTimeline(t, before)
	for index := range want.Overrides {
		if want.Overrides[index].Scope != "web:regular" {
			continue
		}
		want.Overrides[index].Entries = append(want.Overrides[index].Entries, assistantwire.UIPlacementTimelineEntry{
			ClassID: "draft_suggestion", Position: "inside",
		})
	}

	updated := patchLayout(t, current, rec, "r4",
		mixedClearPosition("web:regular", "draft_suggestion"),
		mixedMove(),
		mixedPosition("web:regular", "draft_suggestion", "inside"),
	)
	after := storedTimeline(t, updated)
	if !reflect.DeepEqual(after, &want) {
		t.Fatalf("mixed position did not preserve the other timeline state:\nwant %s\ngot  %s", encodeTimelineForTest(t, &want), encodeTimelineForTest(t, after))
	}
}

// Re-adoption after a composer move must see the existing adoption marker. Otherwise the rebuild makes the timeline
// look unadopted and applies the legacy fold seed a second time.
func TestMixedComposerMoveAndReadoptionDoesNotReseed(t *testing.T) {
	current, rec := prepareMixedTimelineRow(t)
	folded := false
	current.TimelineFold = &folded
	updated := patchLayout(t, current, rec, "r4", mixedMove(), mixedTimelineAdoption(current.Receipt.Layout.Revision))
	after := storedTimeline(t, updated)
	if after == nil || !after.Adopted || len(after.Overrides) != 0 || len(after.Baseline) != 1 {
		t.Fatalf("unexpected re-adoption timeline: %+v", after)
	}
	for _, entry := range after.Baseline[0].Entries {
		if entry.ClassID == "supervision" && entry.Position != "inside" {
			t.Fatalf("legacy fold seeded a second adoption: %+v", entry)
		}
	}
}

// A later command failure rejects the whole batch: no candidate row is returned and the original revision and
// timeline remain readable.
func TestMixedComposerMoveFailureRollsBackTimelineAndLayout(t *testing.T) {
	current, rec := prepareMixedTimelineRow(t)
	before := storedTimeline(t, current)
	request := assistantwire.UIPlacementPatch{
		Owner:      current.Receipt.Layout.Owner,
		Revision:   current.Receipt.Layout.Revision,
		Operations: []assistantwire.UIPlacementOp{mixedMove(), mixedPosition("not-a-scope", "mode_change", "inside")},
	}
	updated, err := uiplacementsadapt.Patch(current, rec, request, "r4")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Rejection == nil || updated.Rejection.Code != assistantwire.UIPlacementRejectCodeInvalidOperation {
		t.Fatalf("rejection=%+v", updated.Rejection)
	}
	if updated.Stored != nil || updated.Receipt != nil {
		t.Fatalf("failed batch returned a candidate: stored=%s receipt=%+v", updated.Stored, updated.Receipt)
	}
	unchanged, err := uiplacementsadapt.Read(current, rec)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Layout.Revision != current.Receipt.Layout.Revision {
		t.Fatalf("revision changed to %s", unchanged.Layout.Revision)
	}
	after := storedTimeline(t, current)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("failed batch mutated the caller's row: before %s after %s", encodeTimelineForTest(t, before), encodeTimelineForTest(t, after))
	}
}

func encodeTimelineForTest(t *testing.T, section *assistantwire.UIPlacementTimelineSection) string {
	t.Helper()
	raw, err := json.Marshal(section)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
