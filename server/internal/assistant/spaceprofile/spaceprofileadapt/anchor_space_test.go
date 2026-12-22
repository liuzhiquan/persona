package spaceprofileadapt_test

import (
	"reflect"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/spaceprofile/spaceprofileadapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// An archived space stays in the anchor registry with its raw projects and deny-main-read boundary: closing a space
// hides no history and does not remove the privacy constraint its shared projects still need.
func TestAnchorSpaceKeepsArchivedPrivacyBoundary(t *testing.T) {
	projects := []string{"shared-project"}
	got := spaceprofileadapt.AnchorSpace("closed", "Closed", "tracks/closed", assistantwire.TrackKindConfig{
		Projects: projects,
		Context:  "none",
	}, true, false, true)
	if !got.Archived || got.Builtin || !got.DenyMainRead || got.ContextMode != "none" || got.Title != "Closed" {
		t.Fatalf("archived anchor space lost its display or privacy facts: %+v", got)
	}
	if !reflect.DeepEqual(got.Projects, projects) || !reflect.DeepEqual(got.RawProjects, projects) {
		t.Fatalf("projects = %v / raw %v, want %v", got.Projects, got.RawProjects, projects)
	}
}
