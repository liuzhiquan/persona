package modelswitch

import (
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestVisitorExecutionFingerprintSeparationAndOwnerParity(t *testing.T) {
	owner := FingerprintFields(Execution{Model: "claude-sonnet-4-6", Effort: "high"}, true)
	visitor := FingerprintFields(Execution{Model: "claude-sonnet-4-6", Effort: "high", Visitor: true}, true)

	ownerFP := FingerprintBytes(owner, owner.Model, proto.ManagedLauncher{}, false)
	visitorFP := FingerprintBytes(visitor, visitor.Model, proto.ManagedLauncher{}, false)
	if ownerFP == visitorFP {
		t.Fatalf("visitor and owner execution fingerprints collided: %s", ownerFP)
	}

	ownerProc := FingerprintBytes(FingerprintFields(Execution{Model: "claude-sonnet-4-6"}, false), "", proto.ManagedLauncher{}, false)
	visitorProc := FingerprintBytes(FingerprintFields(Execution{Model: "claude-sonnet-4-6", Visitor: true}, false), "", proto.ManagedLauncher{}, false)
	if ownerProc == visitorProc {
		t.Fatalf("visitor and owner process keys collided: %s", ownerProc)
	}

	// Owner fingerprint is unaffected by Visitor's zero value (omitempty parity).
	ownerExplicitFalse := FingerprintFields(Execution{Model: "claude-sonnet-4-6", Effort: "high", Visitor: false}, true)
	if got := FingerprintBytes(ownerExplicitFalse, ownerExplicitFalse.Model, proto.ManagedLauncher{}, false); got != ownerFP {
		t.Fatalf("owner fingerprint parity broke: got %s want %s", got, ownerFP)
	}
}
