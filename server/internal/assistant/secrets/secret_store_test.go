package secrets

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extmgr"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestSecretStoreAuthorizationRequiredMessageDoesNotClaimADesktopPrompt(t *testing.T) {
	msg := secretStoreErrMessage(&extmgr.SecretError{Code: "authorization_required"}, "fallback", false)
	for _, want := range []string{
		"Settings › Extensions › 1Password › Connection",
		"Check again",
		"approve the 1Password prompt",
		"no desktop prompt was triggered by the store check",
		"nothing was written",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q missing %q", msg, want)
		}
	}
	if strings.Contains(msg, "desktop prompt was shown") || strings.Contains(msg, "already prompted") {
		t.Fatalf("message falsely reports a desktop prompt: %q", msg)
	}
}

type batchStorageFake struct {
	models.LauncherSecrets
	mu         sync.Mutex
	phases     []string
	keySeq     int
	describeFn func(in wire.SecretStoreParams) (wire.SecretStoreResult, error)
	prepareFn  func(in wire.SecretStoreParams) (wire.SecretStoreResult, error)
	commitFn   func(in wire.SecretStoreParams) (wire.SecretStoreResult, error)
}

func (f *batchStorageFake) SecretProviderOf(string) (extension.SecretProvider, bool) {
	return extension.SecretProvider{Extension: "onepassword", Name: "1Password"}, true
}

func (f *batchStorageFake) StoreSecret(_ context.Context, _ extension.SecretProvider, in wire.SecretStoreParams, _ string) (wire.SecretStoreResult, error) {
	f.mu.Lock()
	f.phases = append(f.phases, in.Phase)
	seq := f.keySeq
	if in.Phase == "prepare" {
		f.keySeq++
	}
	describeFn, prepareFn, commitFn := f.describeFn, f.prepareFn, f.commitFn
	f.mu.Unlock()

	switch in.Phase {
	case "describe":
		if describeFn != nil {
			return describeFn(in)
		}
		t := in.Target
		if t.Vault == "Dev" {
			t.Vault = "vlt-dev"
		}
		if t.Operation == "edit" && t.Title == "" {
			t.Title = "Existing item " + t.Item
		}
		return wire.SecretStoreResult{Target: t, VaultName: "Dev"}, nil
	case "prepare":
		if prepareFn != nil {
			return prepareFn(in)
		}
		return wire.SecretStoreResult{
			Target: in.Target,
			KeyID:  "key-" + strconv.Itoa(seq),
			Key:    "recipient-key-" + strconv.Itoa(seq),
		}, nil
	case "commit":
		if commitFn != nil {
			return commitFn(in)
		}
		refs := map[string]string{}
		for _, field := range in.Target.Fields {
			if field.Delete {
				continue
			}
			refs[field.Name] = "op://" + in.Target.Vault + "/" + in.Target.Title + "/" + field.Name
		}
		return wire.SecretStoreResult{Target: in.Target, References: refs}, nil
	default:
		return wire.SecretStoreResult{}, &extmgr.SecretError{Code: "refused"}
	}
}

func newBatchStoreHost(t *testing.T, prov *batchStorageFake) *fakeHost {
	t.Helper()
	h := newFakeHost(t)
	h.SetHello(assistantwire.Hello{SecretHandoffGate: true})
	h.SetSessions("mac",
		proto.Session{MachineID: "mac", SessionID: "writer", Title: "Write agent"},
		proto.Session{MachineID: "mac", SessionID: "other", Title: "Other agent"},
	)
	h.refs = prov
	yes := true
	h.answer = proto.Resolution{Allow: &yes}
	h.approver = "phone-1"
	return h
}

func TestBatchStoreSingleCardApprovalAndPerItemLease(t *testing.T) {
	prov := &batchStorageFake{}
	h := newBatchStoreHost(t, prov)
	var book Approvals

	targets := []wire.SecretStoreTarget{
		{
			Operation: "create",
			Vault:     "Dev",
			Title:     "Service Alpha",
			Category:  "API_CREDENTIAL",
			Fields:    []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}},
		},
		{
			Operation: "edit",
			Vault:     "Dev",
			Item:      "item-beta",
			Fields: []wire.SecretStoreField{
				{Name: "credential", Type: "CONCEALED"},
				{Name: "totp", Type: "OTP", KeepValue: true},
				{Name: "legacy", Delete: true},
			},
		},
	}

	prepRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch", Targets: targets})
	res := h.secrets(&book).Store(t.Context(), "mac", "writer", prepRaw, false)
	if res.IsError {
		t.Fatalf("prepare_batch failed: %+v", res)
	}
	var prep storeBatchPrepareResult
	if err := json.Unmarshal([]byte(res.Content[0].Text), &prep); err != nil {
		t.Fatalf("unmarshal prepare_batch result: %v", err)
	}
	if prep.BatchID == "" || len(prep.BatchDigest) != 64 || len(prep.Targets) != 2 {
		t.Fatalf("unexpected prepare_batch result: %+v", prep)
	}
	if got := batchDigest(prep.Targets); got != prep.BatchDigest {
		t.Fatalf("digest mismatch: got %s, want %s", prep.BatchDigest, got)
	}

	// Exactly one approval card, with StoreOperation in {create, edit}, unique #1/#2 variable names, and digest prefix.
	cards, _, _ := h.seen()
	if len(cards) != 1 {
		t.Fatalf("cards = %d, want 1", len(cards))
	}
	ix := cards[0]
	if ix.ToolName != proto.SecretHandoffTool || !strings.Contains(ix.Summary, prep.BatchDigest[:12]) {
		t.Fatalf("card summary missing digest prefix: %+v", ix)
	}
	var cardIn proto.SecretHandoffInput
	if err := json.Unmarshal(ix.ToolInput, &cardIn); err != nil {
		t.Fatalf("unmarshal card input: %v", err)
	}
	if cardIn.StoreOperation != "edit" {
		t.Fatalf("mixed batch StoreOperation = %q, want edit", cardIn.StoreOperation)
	}
	if !strings.Contains(cardIn.Prompt, prep.BatchDigest[:12]) {
		t.Fatalf("card prompt missing digest prefix: %q", cardIn.Prompt)
	}
	if len(cardIn.Variables) != 4 {
		t.Fatalf("variables = %d, want 4", len(cardIn.Variables))
	}
	seenNames := map[string]bool{}
	for _, v := range cardIn.Variables {
		if seenNames[v.Name] {
			t.Fatalf("duplicate SwiftUI variable id: %q", v.Name)
		}
		seenNames[v.Name] = true
	}
	if cardIn.Variables[0].Name != "#1 credential" || cardIn.Variables[1].Name != "#2 credential" {
		t.Fatalf("unexpected variable names: %+v", cardIn.Variables)
	}
	if !strings.Contains(cardIn.Variables[0].Title, "[1/2]") || !strings.Contains(cardIn.Variables[1].Title, "[2/2]") {
		t.Fatalf("missing item index prefix in variable titles: %+v", cardIn.Variables)
	}
	if !strings.Contains(cardIn.Variables[2].Title, "[keep value, type=OTP]") || !strings.Contains(cardIn.Variables[3].Title, "[delete]") {
		t.Fatalf("missing keep/delete markers in titles: %+v", cardIn.Variables)
	}

	// Stage 2: prepare_batch_item -> commit for each item.
	for i, target := range prep.Targets {
		idx := i
		itemPrepRaw, _ := json.Marshal(storeToolArgs{
			Phase:       "prepare_batch_item",
			BatchID:     prep.BatchID,
			BatchDigest: prep.BatchDigest,
			Index:       &idx,
			Target:      target,
		})
		itemPrepRes := h.secrets(&book).Store(t.Context(), "mac", "writer", itemPrepRaw, false)
		if itemPrepRes.IsError {
			t.Fatalf("prepare_batch_item[%d]: %+v", i, itemPrepRes)
		}
		var key wire.SecretStoreResult
		if err := json.Unmarshal([]byte(itemPrepRes.Content[0].Text), &key); err != nil {
			t.Fatalf("unmarshal key[%d]: %v", i, err)
		}
		commitRaw, _ := json.Marshal(storeToolArgs{
			Phase:   "commit",
			Target:  key.Target,
			KeyID:   key.KeyID,
			Sealed:  "encrypted",
			BatchID: prep.BatchID,
			Index:   &idx,
		})
		commitRes := h.secrets(&book).Store(t.Context(), "mac", "writer", commitRaw, false)
		if commitRes.IsError {
			t.Fatalf("commit[%d]: %+v", i, commitRes)
		}
		if !strings.Contains(commitRes.Content[0].Text, "op://") {
			t.Fatalf("commit[%d] missing op:// reference: %s", i, commitRes.Content[0].Text)
		}
		if i == 1 && !strings.Contains(commitRes.Content[0].Text, `"deleted":["legacy"]`) {
			t.Fatalf("commit[1] missing deleted list: %s", commitRes.Content[0].Text)
		}
	}

	// Lease is removed once all slots reach terminal state.
	book.mu.Lock()
	remaining := len(book.batches)
	book.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("remaining batch leases = %d, want 0", remaining)
	}

	// All-create batch sets StoreOperation to "create".
	allCreateRaw, _ := json.Marshal(storeToolArgs{
		Phase: "prepare_batch",
		Targets: []wire.SecretStoreTarget{
			{Operation: "create", Vault: "Dev", Title: "Only Create", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
		},
	})
	if res := h.secrets(&book).Store(t.Context(), "mac", "writer", allCreateRaw, false); res.IsError {
		t.Fatalf("single-item create batch failed: %+v", res)
	}
	cards, _, _ = h.seen()
	var singleCardIn proto.SecretHandoffInput
	_ = json.Unmarshal(cards[1].ToolInput, &singleCardIn)
	if singleCardIn.StoreOperation != "create" {
		t.Fatalf("all-create batch StoreOperation = %q, want create", singleCardIn.StoreOperation)
	}
	if len(singleCardIn.Variables) != 1 || singleCardIn.Variables[0].Name != "credential" {
		t.Fatalf("1-item batch should keep unprefixed field name: %+v", singleCardIn.Variables)
	}
}

func TestBatchStorePrecheckFailsWithoutCard(t *testing.T) {
	prov := &batchStorageFake{
		describeFn: func(in wire.SecretStoreParams) (wire.SecretStoreResult, error) {
			if in.Target.Title == "Bad" {
				return wire.SecretStoreResult{}, &extmgr.SecretError{Code: "locked"}
			}
			return wire.SecretStoreResult{Target: in.Target, VaultName: "Dev"}, nil
		},
	}
	h := newBatchStoreHost(t, prov)
	prepRaw, _ := json.Marshal(storeToolArgs{
		Phase: "prepare_batch",
		Targets: []wire.SecretStoreTarget{
			{Operation: "create", Vault: "Dev", Title: "Good", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
			{Operation: "create", Vault: "Dev", Title: "Bad", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
		},
	})
	res := h.secrets(&Approvals{}).Store(t.Context(), "mac", "writer", prepRaw, false)
	if !res.IsError || res.ErrorKind != proto.ToolErrorUnavailable {
		t.Fatalf("expected unavailable error on locked describe: %+v", res)
	}
	if cards, _, _ := h.seen(); len(cards) != 0 {
		t.Fatalf("expected 0 approval cards on precheck failure, got %d", len(cards))
	}
}

func TestBatchStoreValidationLimitsAndCanonicalDuplicateEdit(t *testing.T) {
	prov := &batchStorageFake{}
	h := newBatchStoreHost(t, prov)

	// 0 items rejected.
	emptyRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch", Targets: []wire.SecretStoreTarget{}})
	if res := h.secrets(&Approvals{}).Store(t.Context(), "mac", "writer", emptyRaw, false); !res.IsError {
		t.Fatal("accepted empty batch")
	}

	// 17 items rejected.
	tooMany := make([]wire.SecretStoreTarget, 17)
	for i := range tooMany {
		tooMany[i] = wire.SecretStoreTarget{Operation: "create", Vault: "Dev", Title: "Item " + strconv.Itoa(i), Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}}
	}
	tooManyRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch", Targets: tooMany})
	if res := h.secrets(&Approvals{}).Store(t.Context(), "mac", "writer", tooManyRaw, false); !res.IsError {
		t.Fatal("accepted 17-item batch")
	}

	// >64 total fields rejected (5 items x 13 fields = 65).
	tooManyFields := make([]wire.SecretStoreTarget, 5)
	for i := range tooManyFields {
		fields := make([]wire.SecretStoreField, 13)
		for j := range fields {
			fields[j] = wire.SecretStoreField{Name: "f_" + strconv.Itoa(j), Type: "CONCEALED"}
		}
		tooManyFields[i] = wire.SecretStoreTarget{Operation: "create", Vault: "Dev", Title: "F " + strconv.Itoa(i), Category: "API_CREDENTIAL", Fields: fields}
	}
	tooManyFieldsRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch", Targets: tooManyFields})
	if res := h.secrets(&Approvals{}).Store(t.Context(), "mac", "writer", tooManyFieldsRaw, false); !res.IsError {
		t.Fatal("accepted batch exceeding 64 total fields")
	}

	// Duplicate edit target after canonicalization (vault name "Dev" vs vault ID "vlt-dev") rejected before card.
	canonDupRaw, _ := json.Marshal(storeToolArgs{
		Phase: "prepare_batch",
		Targets: []wire.SecretStoreTarget{
			{Operation: "edit", Vault: "Dev", Item: "same-item", Fields: []wire.SecretStoreField{{Name: "a", Type: "CONCEALED"}}},
			{Operation: "edit", Vault: "vlt-dev", Item: "same-item", Fields: []wire.SecretStoreField{{Name: "b", Type: "CONCEALED"}}},
		},
	})
	if res := h.secrets(&Approvals{}).Store(t.Context(), "mac", "writer", canonDupRaw, false); !res.IsError {
		t.Fatal("accepted canonical duplicate edit target")
	}
	if cards, _, _ := h.seen(); len(cards) != 0 {
		t.Fatalf("canonical duplicate edit should fail before showing a card; got %d cards", len(cards))
	}
}

func TestBatchStoreLeaseSecurityReplayCrossSessionTamperAndExpiry(t *testing.T) {
	prov := &batchStorageFake{}
	h := newBatchStoreHost(t, prov)
	var book Approvals

	targets := []wire.SecretStoreTarget{
		{Operation: "create", Vault: "Dev", Title: "One", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
		{Operation: "create", Vault: "Dev", Title: "Two", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
	}
	prepRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch", Targets: targets})
	prepRes := h.secrets(&book).Store(t.Context(), "mac", "writer", prepRaw, false)
	if prepRes.IsError {
		t.Fatalf("prepare_batch: %+v", prepRes)
	}
	var prep storeBatchPrepareResult
	_ = json.Unmarshal([]byte(prepRes.Content[0].Text), &prep)

	idx0 := 0
	// Wrong session cannot use or invalidate the lease.
	otherRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx0, Target: prep.Targets[0]})
	if res := h.secrets(&book).Store(t.Context(), "mac", "other", otherRaw, false); !res.IsError {
		t.Fatal("other session prepared batch item")
	}

	// Wrong digest rejected.
	badDigestRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: strings.Repeat("0", 64), Index: &idx0, Target: prep.Targets[0]})
	if res := h.secrets(&book).Store(t.Context(), "mac", "writer", badDigestRaw, false); !res.IsError {
		t.Fatal("accepted wrong batch_digest")
	}

	// Tampered target rejected.
	tampered := prep.Targets[0]
	tampered.Title = "Swapped"
	tamperedRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx0, Target: tampered})
	if res := h.secrets(&book).Store(t.Context(), "mac", "writer", tamperedRaw, false); !res.IsError {
		t.Fatal("accepted tampered target")
	}

	// Out-of-bounds index rejected (cannot append extra items).
	idx2 := 2
	oobRaw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx2, Target: prep.Targets[0]})
	if res := h.secrets(&book).Store(t.Context(), "mac", "writer", oobRaw, false); !res.IsError {
		t.Fatal("accepted out-of-bounds batch index")
	}

	// Concurrent prepare_batch_item on slot 0: exactly one succeeds (atomic monotonic transition).
	var okCount atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := h.secrets(&book).Store(t.Context(), "mac", "writer", otherRaw, false)
			if !r.IsError {
				okCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 1 {
		t.Fatalf("concurrent slot 0 prepares succeeded %d times, want 1", okCount.Load())
	}

	// Replay slot 0 rejected.
	if res := h.secrets(&book).Store(t.Context(), "mac", "writer", otherRaw, false); !res.IsError {
		t.Fatal("replayed slot 0 succeeded")
	}

	// Expire lease before slot 1.
	book.mu.Lock()
	book.batches[prep.BatchID].until = time.Now().Add(-time.Second)
	book.mu.Unlock()
	idx1 := 1
	slot1Raw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx1, Target: prep.Targets[1]})
	expRes := h.secrets(&book).Store(t.Context(), "mac", "writer", slot1Raw, false)
	if !expRes.IsError || !strings.Contains(expRes.Content[0].Text, "expired") {
		t.Fatalf("expired lease response = %+v, want expired error", expRes)
	}
}

func TestBatchStorePreparedKeyUntilCappedByBatchLease(t *testing.T) {
	prov := &batchStorageFake{}
	h := newBatchStoreHost(t, prov)
	var book Approvals

	prepRaw, _ := json.Marshal(storeToolArgs{
		Phase: "prepare_batch",
		Targets: []wire.SecretStoreTarget{
			{Operation: "create", Vault: "Dev", Title: "Capped", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
		},
	})
	prepRes := h.secrets(&book).Store(t.Context(), "mac", "writer", prepRaw, false)
	if prepRes.IsError {
		t.Fatalf("prepare_batch: %+v", prepRes)
	}
	var prep storeBatchPrepareResult
	_ = json.Unmarshal([]byte(prepRes.Content[0].Text), &prep)

	shortUntil := time.Now().Add(20 * time.Second)
	book.mu.Lock()
	book.batches[prep.BatchID].until = shortUntil
	book.mu.Unlock()

	idx0 := 0
	itemPrepRaw, _ := json.Marshal(storeToolArgs{
		Phase:       "prepare_batch_item",
		BatchID:     prep.BatchID,
		BatchDigest: prep.BatchDigest,
		Index:       &idx0,
		Target:      prep.Targets[0],
	})
	itemPrepRes := h.secrets(&book).Store(t.Context(), "mac", "writer", itemPrepRaw, false)
	if itemPrepRes.IsError {
		t.Fatalf("prepare_batch_item: %+v", itemPrepRes)
	}
	var key wire.SecretStoreResult
	_ = json.Unmarshal([]byte(itemPrepRes.Content[0].Text), &key)

	book.mu.Lock()
	p, ok := book.pending[key.KeyID]
	if !ok {
		book.mu.Unlock()
		t.Fatal("expected pending key in book")
	}
	if p.until.After(shortUntil) {
		book.mu.Unlock()
		t.Fatalf("pending key until %v exceeds batch lease until %v", p.until, shortUntil)
	}
	// Simulate batch lease expiry before commit.
	p.until = time.Now().Add(-time.Second)
	book.pending[key.KeyID] = p
	book.mu.Unlock()

	commitRaw, _ := json.Marshal(storeToolArgs{
		Phase:   "commit",
		Target:  key.Target,
		KeyID:   key.KeyID,
		Sealed:  "encrypted",
		BatchID: prep.BatchID,
		Index:   &idx0,
	})
	commitRes := h.secrets(&book).Store(t.Context(), "mac", "writer", commitRaw, false)
	if !commitRes.IsError || !strings.Contains(commitRes.Content[0].Text, "expired") {
		t.Fatalf("expired capped key commit = %+v, want expired error", commitRes)
	}
}

func TestBatchStoreGlobalStopRevokesRemainingPendingSlots(t *testing.T) {
	var failItem1 error
	prov := &batchStorageFake{
		commitFn: func(in wire.SecretStoreParams) (wire.SecretStoreResult, error) {
			if in.Target.Title == "Two" && failItem1 != nil {
				return wire.SecretStoreResult{}, failItem1
			}
			return wire.SecretStoreResult{
				Target:     in.Target,
				References: map[string]string{"credential": "op://vlt-dev/" + in.Target.Title + "/credential"},
			}, nil
		},
	}
	h := newBatchStoreHost(t, prov)

	makeBatch := func(t *testing.T, book *Approvals) storeBatchPrepareResult {
		t.Helper()
		raw, _ := json.Marshal(storeToolArgs{
			Phase: "prepare_batch",
			Targets: []wire.SecretStoreTarget{
				{Operation: "create", Vault: "Dev", Title: "One", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
				{Operation: "create", Vault: "Dev", Title: "Two", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
				{Operation: "create", Vault: "Dev", Title: "Three", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
			},
		})
		res := h.secrets(book).Store(t.Context(), "mac", "writer", raw, false)
		if res.IsError {
			t.Fatalf("prepare_batch: %+v", res)
		}
		var prep storeBatchPrepareResult
		_ = json.Unmarshal([]byte(res.Content[0].Text), &prep)
		return prep
	}

	// Case 1: global stop error (locked) on item 1 revokes pending slot 2.
	t.Run("global_stop_revokes_pending", func(t *testing.T) {
		failItem1 = &extmgr.SecretError{Code: "locked"}
		var book Approvals
		prep := makeBatch(t, &book)

		idx1 := 1
		p1Raw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx1, Target: prep.Targets[1]})
		p1Res := h.secrets(&book).Store(t.Context(), "mac", "writer", p1Raw, false)
		var key1 wire.SecretStoreResult
		_ = json.Unmarshal([]byte(p1Res.Content[0].Text), &key1)

		c1Raw, _ := json.Marshal(storeToolArgs{Phase: "commit", Target: key1.Target, KeyID: key1.KeyID, Sealed: "enc", BatchID: prep.BatchID, Index: &idx1})
		c1Res := h.secrets(&book).Store(t.Context(), "mac", "writer", c1Raw, false)
		if !c1Res.IsError || c1Res.ErrorKind != proto.ToolErrorUnavailable {
			t.Fatalf("expected unavailable on locked commit: %+v", c1Res)
		}

		// Slot 2 MUST be revoked now.
		idx2 := 2
		p2Raw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx2, Target: prep.Targets[2]})
		if p2Res := h.secrets(&book).Store(t.Context(), "mac", "writer", p2Raw, false); !p2Res.IsError {
			t.Fatal("slot 2 succeeded after global stop revocation")
		}
	})

	// Case 2: single-item error (refused) on item 1 leaves slot 2 pending.
	t.Run("single_item_error_keeps_slot_pending", func(t *testing.T) {
		failItem1 = &extmgr.SecretError{Code: "refused"}
		var book Approvals
		prep := makeBatch(t, &book)

		idx1 := 1
		p1Raw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx1, Target: prep.Targets[1]})
		p1Res := h.secrets(&book).Store(t.Context(), "mac", "writer", p1Raw, false)
		var key1 wire.SecretStoreResult
		_ = json.Unmarshal([]byte(p1Res.Content[0].Text), &key1)

		c1Raw, _ := json.Marshal(storeToolArgs{Phase: "commit", Target: key1.Target, KeyID: key1.KeyID, Sealed: "enc", BatchID: prep.BatchID, Index: &idx1})
		if c1Res := h.secrets(&book).Store(t.Context(), "mac", "writer", c1Raw, false); !c1Res.IsError {
			t.Fatal("expected refused error on item 1")
		}

		// Slot 2 still prepares and commits.
		idx2 := 2
		p2Raw, _ := json.Marshal(storeToolArgs{Phase: "prepare_batch_item", BatchID: prep.BatchID, BatchDigest: prep.BatchDigest, Index: &idx2, Target: prep.Targets[2]})
		p2Res := h.secrets(&book).Store(t.Context(), "mac", "writer", p2Raw, false)
		if p2Res.IsError {
			t.Fatalf("slot 2 should remain pending after single-item error: %+v", p2Res)
		}
	})
}

func TestBatchStoreLeaseCapAndExpiredSweep(t *testing.T) {
	prov := &batchStorageFake{}
	h := newBatchStoreHost(t, prov)
	var book Approvals
	book.batches = map[string]*batchPending{}
	now := time.Now()
	for i := range secretStorePendingCap {
		book.batches["old-"+strconv.Itoa(i)] = &batchPending{
			id:    "old-" + strconv.Itoa(i),
			until: now.Add(time.Minute),
		}
	}
	raw, _ := json.Marshal(storeToolArgs{
		Phase: "prepare_batch",
		Targets: []wire.SecretStoreTarget{
			{Operation: "create", Vault: "Dev", Title: "CapTest", Category: "API_CREDENTIAL", Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
		},
	})
	if res := h.secrets(&book).Store(t.Context(), "mac", "writer", raw, false); !res.IsError || !strings.Contains(res.Content[0].Text, "too many pending") {
		t.Fatalf("expected cap rejection at 128 active leases, got %+v", res)
	}
	// Expire one entry -> sweep reclaims it and new batch succeeds.
	book.batches["old-0"].until = now.Add(-time.Second)
	if res := h.secrets(&book).Store(t.Context(), "mac", "writer", raw, false); res.IsError {
		t.Fatalf("expected sweep to reclaim expired batch lease, got %+v", res)
	}
}

func TestBatchStoreI18nLocales(t *testing.T) {
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		summary := i18n.T(lang, "assistant-secret_store.batch_summary", i18n.Args{
			"agent":   "Agent",
			"machine": "Box",
			"items":   3,
			"fields":  5,
			"preview": "A, B, C",
			"digest":  "abcdef123456",
		})
		note := i18n.T(lang, "assistant-secret_store.batch_note", i18n.Args{
			"items":  3,
			"fields": 5,
			"digest": "abcdef123456",
		})
		for _, text := range []string{summary, note} {
			if strings.Contains(text, "assistant-secret_store.") || strings.Contains(text, "{") || !strings.Contains(text, "abcdef123456") {
				t.Fatalf("lang %s rendered invalid batch text: %q", lang, text)
			}
		}
	}
}
