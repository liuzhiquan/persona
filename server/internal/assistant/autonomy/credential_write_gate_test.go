package autonomy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// A connector write the manifest keeps on a card (confirm_always) reaches the autonomous gate like any other prepared
// card: an ordinary one runs with an audit entry, while one whose action name touches credentials or opens a physical
// lock keeps the owner's card in both gates. A caller outside autonomous mode is refused before any of this.
func TestCredentialOrLockWriteKeepsOwnerCard(t *testing.T) {
	trustedMain := EvaluateCaller(NewCallerContext(settings.OrchestrationAutonomous, "srv", "main-1").WithRoles(true, false, false, false))
	guidedMain := EvaluateCaller(NewCallerContext(settings.OrchestrationGuided, "srv", "main-1").WithRoles(true, false, false, false))
	card := func(tool string, class proto.DecisionClass) proto.Interaction {
		return proto.Interaction{Kind: proto.IxPermission, ToolName: tool, DecisionClass: class, ToolInput: json.RawMessage(`{"id":"r1"}`)}
	}

	for _, tc := range []struct {
		name  string
		ix    proto.Interaction
		allow bool
	}{
		{"ordinary confirm_always write", card("examplenotes_append", ""), true},
		{"irreversible verb stays with the tier", card("examplenotes_archive", proto.DecisionIrreversible), true},
		{"word inside another word", card("exampledocs_keynote_update", ""), true},
		{"password reset", card("examplebank_reset_password", proto.DecisionIrreversible), false},
		{"secret rotation", card("examplevault_rotate_secret", ""), false},
		{"door unlock", card("examplehome_unlock_door", ""), false},
		{"alarm disarm", card("examplehome_alarm_disarm", ""), false},
		{"mixed-case unlock", card("ExampleHome_Unlock_Door", ""), false},
		{"camelCase door unlock", card("unlockFrontDoor", ""), false},
		{"camelCase alarm disarm", card("disarmHomeAlarm", ""), false},
		{"whole unlock word with mixed case", card("unLOCK", ""), false},
		{"benign pin message", card("examplechat_pin_message", ""), true},
		{"benign token usage", card("examplemetrics_token_usage", ""), true},
		{"mcp credential tool", card("mcp__exampleidp__store_credential", proto.DecisionOutward), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for gate, dec := range map[string]GateDecision{
				"prepared": EvaluatePreparedCard(trustedMain, tc.ix, privacy(false), defaultRoutineCommandRisk),
				"hub":      EvaluateHubCard(trustedMain, tc.ix, false, privacy(false)),
			} {
				if dec.Allowed() != tc.allow {
					t.Fatalf("%s gate: allowed=%v reason=%q, want allowed=%v", gate, dec.Allowed(), dec.Reason(), tc.allow)
				}
				if tc.allow && dec.ActionKind() != assistantwire.AutonomousActionExtensionWrite {
					t.Fatalf("%s gate: kind=%q, want extension_write", gate, dec.ActionKind())
				}
				if !tc.allow && dec.Reason() != "credential_or_lock_write_protected" {
					t.Fatalf("%s gate: reason=%q, want credential_or_lock_write_protected", gate, dec.Reason())
				}
			}
			if dec := EvaluatePreparedCard(guidedMain, tc.ix, unasked(t), defaultRoutineCommandRisk); dec.Allowed() || dec.Reason() != guidedMain.Reason() {
				t.Fatalf("guided caller: allowed=%v reason=%q, want the caller's own refusal %q", dec.Allowed(), dec.Reason(), guidedMain.Reason())
			}
			if dec := EvaluateHubCard(guidedMain, tc.ix, false, unasked(t)); dec.Allowed() || dec.Reason() != guidedMain.Reason() {
				t.Fatalf("guided hub caller: allowed=%v reason=%q, want the caller's own refusal %q", dec.Allowed(), dec.Reason(), guidedMain.Reason())
			}
		})
	}
}

// TestCredentialNamesTableAtAutonomousGates runs the shared table (connectorwire/testdata/credential_names.json) through
// every autonomous exit with the tool name as the card carries it (snake_case, camelCase, behind an MCP namespace): a
// sensitive name keeps the owner's card in both gates and is never a low-risk internal action; a plain one runs as an
// ordinary extension write.
func TestCredentialNamesTableAtAutonomousGates(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "connectorwire", "testdata", "credential_names.json"))
	if err != nil {
		t.Fatal(err)
	}
	var names struct{ Sensitive, Plain []string }
	if err := json.Unmarshal(raw, &names); err != nil || len(names.Sensitive) == 0 || len(names.Plain) == 0 {
		t.Fatalf("credential_names.json: %v", err)
	}
	trustedMain := EvaluateCaller(NewCallerContext(settings.OrchestrationAutonomous, "srv", "main-1").WithRoles(true, false, false, false))
	check := func(name string, sensitive bool) {
		t.Helper()
		ix := proto.Interaction{Kind: proto.IxPermission, ToolName: name, ToolInput: json.RawMessage(`{"id":"r1"}`)}
		if got := credentialOrLockWrite(name); got != sensitive {
			t.Errorf("credentialOrLockWrite(%q) = %v, want %v", name, got, sensitive)
		}
		if got := isLowRiskInternalInteraction(ix); got == sensitive {
			t.Errorf("isLowRiskInternalInteraction(%q) = %v, want %v", name, got, !sensitive)
		}
		for gate, dec := range map[string]GateDecision{
			"prepared": EvaluatePreparedCard(trustedMain, ix, privacy(false), defaultRoutineCommandRisk),
			"hub":      EvaluateHubCard(trustedMain, ix, false, privacy(false)),
		} {
			kept := !dec.Allowed() && dec.Reason() == "credential_or_lock_write_protected"
			if sensitive && !kept || !sensitive && !dec.Allowed() {
				t.Errorf("%s gate, %q: allowed=%v reason=%q, want the owner's card only for a sensitive name", gate, name, dec.Allowed(), dec.Reason())
			}
		}
	}
	for _, name := range names.Sensitive {
		check(name, true)
	}
	for _, name := range names.Plain {
		check(name, false)
	}
}

// credentialToolName keeps the case of the name the card carries, behind every namespace canonicalInnerTool cuts off,
// also when lowercasing changes the name's length in bytes; a name canonicalInnerTool maps to another stays mapped.
func TestCredentialToolNameKeepsCase(t *testing.T) {
	for in, want := range map[string]string{
		"createApiToken":                  "createApiToken",
		"  mcp__persona__createApiToken ": "createApiToken",
		"MCP__Persona__createApiToken":    "createApiToken",
		"persona. rotateApiKey":           "rotateApiKey",
		"mcp_persona_1a2b3c4d_verifyPin":  "verifyPin",
		"mcp__exampleidp__changePinCode":  "mcp__exampleidp__changePinCode",
		"mcp__İdp__createApiToken":        "mcp__İdp__createApiToken",
		"jarvis_settings":                 settings.ToolName,
		"":                                "",
	} {
		if got := credentialToolName(in); got != want {
			t.Errorf("credentialToolName(%q) = %q, want %q", in, got, want)
		}
	}
	if !credentialOrLockWrite("mcp__İdp__createApiToken") {
		t.Error("credentialOrLockWrite(mcp__İdp__createApiToken) = false, want true")
	}
}
