package exttools

import (
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// fakeOffered is the manager predicate for the boundary tests: it offers exactly
// extx_find.
type fakeOffered struct{ offered map[string]bool }

func (f *fakeOffered) ExtensionAssistantTool(name string) bool { return f.offered[name] }

func TestFilterMainSpace(t *testing.T) {
	tools := []proto.Tool{{Name: "extx_find"}, {Name: "connector_mail"}, {Name: "extx_other"}}
	offered := &fakeOffered{offered: map[string]bool{"extx_find": true, "extx_other": true}}

	// The main space (callerSpace == "") keeps every tool.
	main := FilterMainSpace(tools, offered, "")
	if len(main) != 3 {
		t.Fatalf("main-space filter must keep all tools, got %d: %v", len(main), main)
	}

	// A health/domain space drops every offered extension tool but keeps the rest.
	health := FilterMainSpace(tools, offered, "health")
	names := map[string]bool{}
	for _, tl := range health {
		names[tl.Name] = true
	}
	if names["extx_find"] || names["extx_other"] {
		t.Fatalf("non-main space must drop extension tools: %v", names)
	}
	if !names["connector_mail"] {
		t.Fatalf("non-main space must keep non-extension tools: %v", names)
	}

	// A nil owner (no extension seam) leaves the list untouched.
	if got := FilterMainSpace(tools, nil, "health"); len(got) != 3 {
		t.Fatalf("nil owner must leave the list unchanged, got %d", len(got))
	}
}

func TestRefuseCallAndBeforeCall(t *testing.T) {
	offered := &fakeOffered{offered: map[string]bool{"extx_find": true}}

	// An extension tool from a non-main space is refused with the exact sentence.
	res, refuse := RefuseCall(offered, true, "extx_find", "health")
	if !refuse || !res.IsError {
		t.Fatalf("health-space ext call must be refused as an error: refuse=%v res=%+v", refuse, res)
	}
	if got := res.Content[0].Text; got != "extx_find is not offered in this conversation" {
		t.Fatalf("refusal text = %q", got)
	}

	// The same tool in the main space is not refused and is reported as an ext tool.
	if res, refuse := RefuseCall(offered, true, "extx_find", ""); refuse {
		t.Fatalf("main-space ext call must not be refused: %+v", res)
	}
	if !IsExtensionTool(offered, true, "extx_find") {
		t.Fatal("IsExtensionTool must be true for an offered assistant tool")
	}

	// Coding-Agent callers (assistant=false) do not take the assistant space boundary.
	if IsExtensionTool(offered, false, "extx_find") {
		t.Fatal("IsExtensionTool must be false for non-assistant callers")
	}
	if _, refuse := RefuseCall(offered, false, "extx_find", "health"); refuse {
		t.Fatal("agent callers are governed by the manager agents eligibility, not this refusal")
	}

	// An unknown name is neither an ext tool nor refused.
	if IsExtensionTool(offered, true, "other") {
		t.Fatal("an unoffered name must not be an extension tool")
	}
	if _, refuse := RefuseCall(offered, true, "other", "health"); refuse {
		t.Fatal("an unoffered name must not be refused by the extension boundary")
	}

	// BeforeCall bundles the ext flag and the refusal for the call route.
	extTool, res, refuse := BeforeCall(offered, true, "extx_find", "domain")
	if !extTool || !refuse || !res.IsError {
		t.Fatalf("BeforeCall health/domain = ext=%v refuse=%v res=%+v", extTool, refuse, res)
	}
	extTool, _, refuse = BeforeCall(offered, true, "extx_find", "")
	if !extTool || refuse {
		t.Fatalf("BeforeCall main = ext=%v refuse=%v, want ext true refuse false", extTool, refuse)
	}
}

// fakeConnectorOwner records current connector ownership for the guest-authorization helper.
type fakeConnectorOwner struct{ connectors map[string]bool }

func (f *fakeConnectorOwner) ConnectorTool(name string) bool { return f.connectors[name] }

type fakeSpaceOwner struct {
	fakeOffered
	extension    string
	installation string
	spaceTools   map[string]bool
}

func (f *fakeSpaceOwner) ExtensionSpaceTool(name string, b SpaceBinding) bool {
	return b.Valid() && b.Extension() == f.extension && b.Installation() == f.installation && f.spaceTools[name]
}

func (f *fakeSpaceOwner) ExtensionSpaceBoundTool(name string) bool { return f.spaceTools[name] }

func TestSpaceCallAllowedMatchesDiscoveryAndInvocation(t *testing.T) {
	owner := &fakeSpaceOwner{
		fakeOffered: fakeOffered{offered: map[string]bool{"healthx_log": true, "extx_find": true}},
		extension:   "healthx", installation: "healthx@1700000000000000",
		spaceTools: map[string]bool{"healthx_log": true},
	}
	binding := NewSpaceBinding("qa-health", "health", "healthx", "healthx@1700000000000000")
	tools := []proto.Tool{{Name: "healthx_log"}, {Name: "extx_find"}, {Name: "connector_mail"}}
	cases := []struct {
		name      string
		assistant bool
		space     string
		known     bool
		binding   SpaceBinding
		allowed   bool
	}{
		{"verified binding", true, "qa-health", true, binding, true},
		{"main has no space fallback", true, "", true, SpaceBinding{}, false},
		{"another space cannot carry the binding", true, "qa-other", true, binding, false},
		{"unbound other space", true, "qa-other", true, SpaceBinding{}, false},
		{"unknown space", true, "", false, SpaceBinding{}, false},
		{"coding agent", false, "qa-health", true, binding, false},
		{"revoked installation", true, "qa-health", true,
			NewSpaceBinding("qa-health", "health", "healthx", "healthx@old"), false},
		{"same-name squatter", true, "qa-health", true,
			NewSpaceBinding("qa-health", "health", "healthx-lookalike", "healthx@1700000000000000"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filtered := FilterSpaceTools(tools, owner, tc.assistant, tc.space, tc.known, tc.binding)
			listed := false
			for _, tool := range filtered {
				if tool.Name == "healthx_log" {
					listed = true
				}
				if tool.Name == "extx_find" && tc.space != "" {
					t.Fatalf("an unrelated extension tool survived in a space: %+v", filtered)
				}
			}
			if listed != tc.allowed {
				t.Fatalf("listing allowed=%v, want %v: %+v", listed, tc.allowed, filtered)
			}
			_, _, refused := BeforeSpaceCall(owner, tc.assistant, "healthx_log", tc.space, tc.known, tc.binding)
			if refused == tc.allowed {
				t.Fatalf("direct call refused=%v, want allowed=%v", refused, tc.allowed)
			}
		})
	}

	// Ordinary main tools and non-extension tools keep their existing behavior.
	if !SpaceCallAllowed(owner, true, "extx_find", "", true, SpaceBinding{}) {
		t.Fatal("an ordinary extension tool must remain available in main")
	}
	if !SpaceCallAllowed(owner, true, "connector_mail", "", false, SpaceBinding{}) {
		t.Fatal("the space boundary does not own connector tools")
	}
}

func TestPlainGuestConnectorOnly(t *testing.T) {
	owner := &fakeConnectorOwner{connectors: map[string]bool{"mail_read": true}}

	// A plain guest's allowlisted name must still be a current connector tool.
	if !PlainGuestConnectorOnly(owner, "", "mail_read") {
		t.Fatal("a plain guest's currently-connector-owned name must be authorized")
	}
	// A persisted name that rebound to an extension tool (no longer a connector) is denied.
	if PlainGuestConnectorOnly(owner, "", "extx_find") {
		t.Fatal("a plain guest's stale name no longer connector-owned must be denied")
	}
	// A nil owner fails closed for a plain guest.
	if PlainGuestConnectorOnly(nil, "", "mail_read") {
		t.Fatal("a nil owner must fail closed for a plain guest")
	}
	// Non-plain guest kinds have their own reply/module dispatchers and bypass the connector-only check.
	for _, kind := range []string{"bot_group", "bot_handoff", "meeting"} {
		if !PlainGuestConnectorOnly(owner, kind, "some_reply_tool") {
			t.Fatalf("guest kind %q must be governed by its own dispatcher, not the plain-guest connector check", kind)
		}
	}
}

func TestChangesCursorRotates(t *testing.T) {
	c := &Changes{}
	cursor, changed := c.Snapshot()
	if cursor == "" || changed == nil {
		t.Fatal("Snapshot must mint a cursor and watch channel")
	}
	// A second snapshot returns the same cursor/channel until Notify.
	cursor2, changed2 := c.Snapshot()
	if cursor2 != cursor || changed2 != changed {
		t.Fatal("Snapshot must be stable between rotations")
	}
	c.Notify()
	select {
	case <-changed:
	default:
		t.Fatal("Notify must close the previous watch channel")
	}
	next, nextChanged := c.Snapshot()
	if next == cursor {
		t.Fatal("Notify must rotate the cursor")
	}
	if nextChanged == changed {
		t.Fatal("Notify must replace the watch channel")
	}
}
