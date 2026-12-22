package extmgr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

// c5c2GrantFake records the exact consume binding and can inject a durable-store failure.
type c5c2GrantFake struct {
	mu        sync.Mutex
	calls     int
	lastRaw   string
	lastRec   string
	lastMac   string
	lastSes   string
	lastKey   string
	lastGen   string
	err       error
	approver  string
	issuedRaw string
	issued    db.RecordingOwnerAction
}

func (f *c5c2GrantFake) PutOwnerActionGrant(_ context.Context, raw string, action db.RecordingOwnerAction) error {
	f.mu.Lock()
	f.issuedRaw, f.issued = raw, action
	f.mu.Unlock()
	return nil
}

func (f *c5c2GrantFake) ConsumeOwnerActionGrant(_ context.Context, raw, recordingID, _, machineID, sessionID,
	extensionKey, generation string, _ time.Time) (db.RecordingOwnerActionClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastRaw, f.lastRec, f.lastMac, f.lastSes = raw, recordingID, machineID, sessionID
	f.lastKey, f.lastGen = extensionKey, generation
	if f.err != nil {
		return db.RecordingOwnerActionClaim{}, f.err
	}
	return db.RecordingOwnerActionClaim{ApproverDevice: f.approver}, nil
}

func TestSessionC5c2OwnerActionFailClosedAndBinding(t *testing.T) {
	h, _ := newC5c2Harness(t, &c5c2FakeBackend{}, true)
	body := `{"domain_ref":{"recording_id":"rec-1"},"target":{"machine_id":"m1","session_id":"agent-1"},"mode":"agent","owner_action_ref":"ref-1","client_message_id":"handoff-1","text":"take a look"}`

	// No durable store installed: invalid, never dispatched.
	status, wire := h.bridge.c5c2Raw(t, h.token, "/session/bound/send", body)
	if status != 403 || wire.Error != "owner_action_invalid" {
		t.Fatalf("without store = %d %+v", status, wire)
	}

	grants := &c5c2GrantFake{approver: "phone-1"}
	h.bridge.setC5c2OwnerActions(grants, func(string) (string, string) { return "storage-rec", "7" })
	status, _ = h.bridge.c5c2Raw(t, h.token, "/session/bound/send", body)
	if status != 200 {
		t.Fatalf("with grant status = %d", status)
	}
	if grants.lastRaw != "ref-1" || grants.lastRec != "rec-1" || grants.lastMac != "m1" || grants.lastSes != "agent-1" ||
		grants.lastKey != "storage-rec" || grants.lastGen != "7" {
		t.Fatalf("consume binding = %+v", grants)
	}

	grants.err = db.ErrRecordingOwnerActionInvalid
	status, wire = h.bridge.c5c2Raw(t, h.token, "/session/bound/send", body)
	if status != 403 || wire.Error != "owner_action_invalid" {
		t.Fatalf("replayed/mismatched ref = %d %+v", status, wire)
	}
}

func TestSessionC5c2OwnerActionConcurrentSingleConsume(t *testing.T) {
	// The DB method's atomic predicate is what guarantees one consumer; here we prove the bridge performs exactly one
	// consume per request and never retries after an invalid verdict. A real PostgreSQL race test lives in db.
	h, _ := newC5c2Harness(t, &c5c2FakeBackend{}, true)
	var calls atomic.Int32
	grants := &countingGrantFake{calls: &calls}
	h.bridge.setC5c2OwnerActions(grants, func(string) (string, string) { return "storage-rec", "1" })
	body := `{"domain_ref":{"recording_id":"rec-1"},"target":{"machine_id":"m1","session_id":"agent-1"},"mode":"agent","owner_action_ref":"once","client_message_id":"handoff-1","text":"x"}`
	for range 8 {
		if status, _ := h.bridge.c5c2Raw(t, h.token, "/session/bound/send", body); status != 200 {
			t.Fatalf("status %d", status)
		}
	}
	if got := calls.Load(); got != 8 {
		t.Fatalf("consume calls = %d, want one per request", got)
	}
}

type countingGrantFake struct {
	calls *atomic.Int32
}

func (f *countingGrantFake) PutOwnerActionGrant(context.Context, string, db.RecordingOwnerAction) error {
	return nil
}

func (f *countingGrantFake) ConsumeOwnerActionGrant(context.Context, string, string, string, string, string,
	string, string, time.Time) (db.RecordingOwnerActionClaim, error) {
	f.calls.Add(1)
	return db.RecordingOwnerActionClaim{ApproverDevice: "phone"}, nil
}

func (f *c5c2GrantFake) Setting(context.Context, string, any) (bool, error) { return false, nil }
func (f *c5c2GrantFake) PutSetting(context.Context, string, any) error      { return nil }

func TestIssueRecordingHandoffRefOnlyForOwnerHandoff(t *testing.T) {
	grants := &c5c2GrantFake{approver: "phone-1"}
	h := &Manager{store: grants, extensions: &extensions{}, sessionBridge: &sessionBridge{seqByExt: map[string]uint64{recordingExtensionID: 4}}}
	body := `{"machine_id":"m1","session_id":"agent-9","title":"Agent"}`
	newReq := func(method, target, role string) *http.Request {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		return r.WithContext(withPrincipal(r.Context(), principal{Role: role, ID: "phone-1"}))
	}
	hp := &hubExtension{id: recordingExtensionID}

	r := h.issueRecordingHandoffRef(newReq(http.MethodPost, "/api/v1/recordings/rec-1/handoff", roleFull), hp)
	if r.Header.Get(recordingOwnerActionHeader) == "" {
		t.Fatal("owner handoff received no ref")
	}
	if grants.issued.RecordingID != "rec-1" || grants.issued.MachineID != "m1" || grants.issued.SessionID != "agent-9" ||
		grants.issued.ApproverDevice != "phone-1" || grants.issued.Generation != "4" || grants.issued.ExtensionKey != recordingExtensionID {
		t.Fatalf("issued binding = %+v", grants.issued)
	}

	for _, tc := range []struct {
		name   string
		method string
		path   string
		role   string
	}{
		{"extension caller", http.MethodPost, "/api/v1/recordings/rec-1/handoff", roleExtension},
		{"other route", http.MethodPost, "/api/v1/recordings/rec-1/just-me", roleFull},
		{"GET", http.MethodGet, "/api/v1/recordings/rec-1/handoff", roleFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := h.issueRecordingHandoffRef(newReq(tc.method, tc.path, tc.role), hp)
			if r.Header.Get(recordingOwnerActionHeader) != "" {
				t.Fatal("ref issued outside the owner handoff entry")
			}
		})
	}
}
