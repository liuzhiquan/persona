package db

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRecordingOwnerActionConsumeBindingExpiryAndReplay(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	action := RecordingOwnerAction{
		RecordingID: "rec-1", Purpose: "handoff", MachineID: "m1", SessionID: "agent-1",
		ApproverDevice: "phone-1", ExtensionKey: "storage-rec", Generation: "3", ExpiresAt: now.Add(5 * time.Minute),
	}
	if err := d.PutOwnerActionGrant(ctx, "ref-secret", action); err != nil {
		t.Fatal(err)
	}
	consume := func(raw, rec, mac, ses, key, gen string, at time.Time) error {
		_, err := d.ConsumeOwnerActionGrant(ctx, raw, rec, "handoff", mac, ses, key, gen, at)
		return err
	}
	cases := []struct {
		name string
		raw  string
		rec  string
		mac  string
		ses  string
		key  string
		gen  string
		at   time.Time
	}{
		{"unknown", "nope", "rec-1", "m1", "agent-1", "storage-rec", "3", now},
		{"recording", "ref-secret", "rec-2", "m1", "agent-1", "storage-rec", "3", now},
		{"machine", "ref-secret", "rec-1", "m2", "agent-1", "storage-rec", "3", now},
		{"session", "ref-secret", "rec-1", "m1", "agent-2", "storage-rec", "3", now},
		{"installation", "ref-secret", "rec-1", "m1", "agent-1", "other-key", "3", now},
		{"generation", "ref-secret", "rec-1", "m1", "agent-1", "storage-rec", "4", now},
		{"expired", "ref-secret", "rec-1", "m1", "agent-1", "storage-rec", "3", now.Add(6 * time.Minute)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := consume(tc.raw, tc.rec, tc.mac, tc.ses, tc.key, tc.gen, tc.at)
			if !errors.Is(err, ErrRecordingOwnerActionInvalid) {
				t.Fatalf("err = %v, want invalid", err)
			}
		})
	}
	claim, err := d.ConsumeOwnerActionGrant(ctx, "ref-secret", "rec-1", "handoff", "m1", "agent-1",
		"storage-rec", "3", now.Add(time.Minute))
	if err != nil || claim.ApproverDevice != "phone-1" || claim.SessionID != "agent-1" {
		t.Fatalf("valid consume: %+v %v", claim, err)
	}
	if err := consume("ref-secret", "rec-1", "m1", "agent-1", "storage-rec", "3", now.Add(2*time.Minute)); !errors.Is(err, ErrRecordingOwnerActionInvalid) {
		t.Fatalf("replay after consume = %v, want invalid", err)
	}
}

func TestRecordingOwnerActionConcurrentSingleConsumer(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := d.PutOwnerActionGrant(ctx, "ref-race", RecordingOwnerAction{
		RecordingID: "rec-1", Purpose: "handoff", MachineID: "m1", SessionID: "agent-1",
		ApproverDevice: "phone-1", ExtensionKey: "storage-rec", Generation: "9", ExpiresAt: now.Add(5 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := d.ConsumeOwnerActionGrant(ctx, "ref-race", "rec-1", "handoff", "m1", "agent-1",
				"storage-rec", "9", now)
			if err == nil {
				won.Add(1)
			} else if !errors.Is(err, ErrRecordingOwnerActionInvalid) {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := won.Load(); got != 1 {
		t.Fatalf("successful consumers = %d, want exactly 1", got)
	}
}

func TestRecordingOwnerActionRejectsUnknownPurpose(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	action := RecordingOwnerAction{
		RecordingID: "rec-1", Purpose: RecordingOwnerActionPurposeHandoff, MachineID: "m1", SessionID: "agent-1",
		ApproverDevice: "phone-1", ExtensionKey: "storage-rec", Generation: "3", ExpiresAt: now.Add(5 * time.Minute),
	}
	invalid := action
	invalid.Purpose = "other"
	if err := d.PutOwnerActionGrant(ctx, "ref-invalid-purpose", invalid); err == nil {
		t.Fatal("PutOwnerActionGrant accepted an unknown purpose")
	}
	if err := d.PutOwnerActionGrant(ctx, "ref-valid-purpose", action); err != nil {
		t.Fatal(err)
	}
	_, err := d.ConsumeOwnerActionGrant(ctx, "ref-valid-purpose", "rec-1", "other", "m1", "agent-1",
		"storage-rec", "3", now)
	if !errors.Is(err, ErrRecordingOwnerActionInvalid) {
		t.Fatalf("consume with unknown purpose err = %v, want invalid", err)
	}
	claim, err := d.ConsumeOwnerActionGrant(ctx, "ref-valid-purpose", "rec-1", RecordingOwnerActionPurposeHandoff,
		"m1", "agent-1", "storage-rec", "3", now)
	if err != nil || claim.ApproverDevice != "phone-1" {
		t.Fatalf("valid consume after rejected purpose: %+v %v", claim, err)
	}
}
