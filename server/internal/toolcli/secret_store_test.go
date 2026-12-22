package toolcli

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestSecretStoreReadsOnlyAfterApprovalAndSendsCiphertext(t *testing.T) {
	const value = "FAKE-STORE-ONLY-LOCAL-92494"
	path := filepath.Join(t.TempDir(), "field")
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	priv, _ := ecdh.P256().GenerateKey(rand.Reader)
	old := call
	t.Cleanup(func() { call = old })
	var calls []string
	call = func(_ context.Context, name string, args any) (proto.ToolResult, error) {
		raw, _ := json.Marshal(args)
		calls = append(calls, string(raw))
		if strings.Contains(string(raw), value) || strings.Contains(string(raw), path) {
			t.Fatal("source value or path crossed tool boundary")
		}
		var in struct {
			Phase  string                 `json:"phase"`
			Target wire.SecretStoreTarget `json:"target"`
			KeyID  string                 `json:"key_id"`
			Sealed []byte                 `json:"sealed"`
		}
		_ = json.Unmarshal(raw, &in)
		if in.Phase == "prepare" {
			b, _ := json.Marshal(wire.SecretStoreResult{Target: in.Target, KeyID: "one", Key: base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())})
			return proto.TextResult(string(b), false), nil
		}
		k, _ := hpke.NewDHKEMPrivateKey(priv)
		plain, err := hpke.Open(k, hpke.HKDFSHA256(), hpke.AES256GCM(), proto.SecretStoreInfo(in.KeyID), in.Sealed)
		if err != nil {
			t.Fatal(err)
		}
		defer clear(plain)
		var vals []proto.SecretStoreValue
		if json.Unmarshal(plain, &vals) != nil || len(vals) != 1 || string(vals[0].Value) != value {
			t.Fatal("ciphertext did not preserve the value")
		}
		return proto.TextResult(`{"references":{"credential":"op://vault/item/field"}}`, false), nil
	}
	manifest, _ := json.Marshal(storeFileManifest{Operation: "create", Vault: "Dev", Title: "test", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: path}}})
	var out, errs bytes.Buffer
	if code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("exit %d, %s", code, errs.String())
	}
	if len(calls) != 2 || !strings.Contains(out.String(), "op://") || strings.Contains(out.String()+errs.String(), value) {
		t.Fatal("unexpected boundary output")
	}
	// A denied preparation must never touch a field file: even a nonexistent source is safe until approved.
	call = func(context.Context, string, any) (proto.ToolResult, error) {
		return proto.ErrorResult(proto.ToolErrorDeclined, "The user declined", 0), nil
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errs.Reset()
	if code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs); code != exitDeclined {
		t.Fatalf("denial became a file error: %s", errs.String())
	}
}
func TestSecretStoreRefusesPlaintextAndUnsafeSources(t *testing.T) {
	for _, raw := range []string{
		`{"operation":"create","vault":"Dev","title":"x","category":"PASSWORD","fields":[{"name":"password","value":"do-not-forward"}]}`,
		`{"operation":"create","vault":"Dev","title":"x","category":"PASSWORD","fields":[{"name":"password","file":"x","type":"UNSUPPORTED"}]}`,
		`{"operation":"create","vault":"Dev","title":"x","category":"PASSWORD","fields":[{"name":"password","delete":true}]}`,
		`{"operation":"edit","vault":"Dev","item":"item1","fields":[{"name":"password","delete":true,"file":"x"}]}`,
		`{"operation":"edit","vault":"Dev","item":"item1","fields":[{"name":"password","delete":true,"type":"STRING"}]}`,
		`{"operation":"create","vault":"Dev","title":"x","category":"LOGIN","fields":[{"name":"totp_secret","type":"OTP"}]}`,
	} {
		if _, _, err := storeManifest([]byte(raw)); err == nil {
			t.Fatalf("unsafe manifest accepted: %s", raw)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "source")
	_ = os.WriteFile(path, []byte("fake"), 0600)
	if osproc.PosixFileMode { // Windows has no mode bits to widen (#32500)
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if b, err := readPrivateFile(path, 100); err == nil || b != nil {
			t.Fatal("public file accepted")
		}
		_ = os.Chmod(path, 0600)
	}
	if b, err := readPrivateFile(path, 100); err != nil || string(b) != "fake" {
		t.Fatalf("private file refused: %q, %v", b, err)
	}
	link := filepath.Join(dir, "link")
	_ = os.Symlink(path, link)
	if b, err := readPrivateFile(link, 100); err == nil || b != nil {
		t.Fatal("symlink accepted")
	}
}

func TestSecretStoreOTPEditRetypeAndDelete(t *testing.T) {
	const otpSecret = "JBSWY3DPEHPK3PXP"
	path := filepath.Join(t.TempDir(), "otp")
	if err := os.WriteFile(path, []byte(otpSecret), 0600); err != nil {
		t.Fatal(err)
	}
	priv, _ := ecdh.P256().GenerateKey(rand.Reader)
	old := call
	t.Cleanup(func() { call = old })

	call = func(_ context.Context, _ string, args any) (proto.ToolResult, error) {
		raw, _ := json.Marshal(args)
		var in struct {
			Phase  string                 `json:"phase"`
			Target wire.SecretStoreTarget `json:"target"`
			KeyID  string                 `json:"key_id"`
			Sealed []byte                 `json:"sealed"`
		}
		_ = json.Unmarshal(raw, &in)
		if in.Phase == "prepare" {
			b, _ := json.Marshal(wire.SecretStoreResult{
				Target: in.Target,
				KeyID:  "edit-key",
				Key:    base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
			})
			return proto.TextResult(string(b), false), nil
		}
		k, _ := hpke.NewDHKEMPrivateKey(priv)
		plain, err := hpke.Open(k, hpke.HKDFSHA256(), hpke.AES256GCM(), proto.SecretStoreInfo(in.KeyID), in.Sealed)
		if err != nil {
			t.Fatal(err)
		}
		defer clear(plain)
		var vals []proto.SecretStoreValue
		if err := json.Unmarshal(plain, &vals); err != nil {
			t.Fatal(err)
		}
		if len(vals) != 1 || vals[0].Name != "backup_otp" || string(vals[0].Value) != otpSecret {
			t.Fatalf("unexpected sealed values: %+v", vals)
		}
		return proto.TextResult(`{"references":{"totp_secret":"op://v/i/totp","backup_otp":"op://v/i/backup"},"deleted":["dup_field"]}`, false), nil
	}

	manifest, _ := json.Marshal(storeFileManifest{
		Operation: "edit",
		Vault:     "Dev",
		Item:      "item123",
		Fields: []storeFileField{
			{Name: "totp_secret", Type: "OTP"},
			{Name: "dup_field", Delete: true},
			{Name: "backup_otp", Type: "OTP", File: path},
		},
	})
	var out, errs bytes.Buffer
	if code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("exit %d, %s", code, errs.String())
	}
	if !strings.Contains(out.String(), `"deleted":["dup_field"]`) || strings.Contains(out.String()+errs.String(), otpSecret) {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestSecretStoreHelpAndStructuredExitCodes(t *testing.T) {
	old := call
	t.Cleanup(func() { call = old })
	called := 0
	call = func(context.Context, string, any) (proto.ToolResult, error) {
		called++
		return proto.ToolResult{}, nil
	}
	for _, flag := range []string{"--help", "-h", "help"} {
		var out, errs bytes.Buffer
		code := Main(context.Background(), []string{"secret_store", flag}, strings.NewReader(""), &out, &errs)
		if code != exitOK || errs.Len() != 0 || !strings.Contains(out.String(), "--from-file") || !strings.Contains(out.String(), "onepassword_search") {
			t.Fatalf("secret_store %s = (code=%d, out=%q, err=%q)", flag, code, out.String(), errs.String())
		}
	}
	if called != 0 {
		t.Fatalf("help triggered %d node calls, want 0", called)
	}

	manifest, _ := json.Marshal(storeFileManifest{
		Operation: "create",
		Vault:     "Dev",
		Title:     "demo",
		Category:  "API_CREDENTIAL",
		Fields:    []storeFileField{{Name: "credential", File: "/nonexistent"}},
	})
	for _, tc := range []struct {
		kind string
		want int
	}{
		{proto.ToolErrorUnavailable, exitUnavailable},
		{proto.ToolErrorRateLimited, exitRateLimited},
		{proto.ToolErrorDeclined, exitDeclined},
		{proto.ToolErrorUnanswered, exitUnanswered},
	} {
		call = func(context.Context, string, any) (proto.ToolResult, error) {
			return proto.ErrorResult(tc.kind, "synthetic failure", 0), nil
		}
		var out, errs bytes.Buffer
		if code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs); code != tc.want {
			t.Fatalf("kind %s: exit=%d, want %d (stderr=%s)", tc.kind, code, tc.want, errs.String())
		}
	}
}

func TestSecretStoreRefusesChangedOperationOnPrepare(t *testing.T) {
	priv, _ := ecdh.P256().GenerateKey(rand.Reader)
	old := call
	t.Cleanup(func() { call = old })

	var phases []string
	call = func(_ context.Context, _ string, args any) (proto.ToolResult, error) {
		raw, _ := json.Marshal(args)
		var in struct {
			Phase  string                 `json:"phase"`
			Target wire.SecretStoreTarget `json:"target"`
		}
		_ = json.Unmarshal(raw, &in)
		phases = append(phases, in.Phase)
		if in.Phase == "prepare" {
			// Mutate create -> edit with a valid item ID while keeping fields identical.
			swapped := wire.SecretStoreTarget{
				Operation: "edit",
				Vault:     in.Target.Vault,
				Item:      "item-existing",
				Fields:    in.Target.Fields,
			}
			b, _ := json.Marshal(wire.SecretStoreResult{
				Target: swapped,
				KeyID:  "k1",
				Key:    base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
			})
			return proto.TextResult(string(b), false), nil
		}
		return proto.TextResult(`{"ok":true}`, false), nil
	}

	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("LOCAL-SECRET-VALUE"), 0600); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(storeFileManifest{
		Operation: "create",
		Vault:     "Dev",
		Title:     "new-item",
		Category:  "API_CREDENTIAL",
		Fields:    []storeFileField{{Name: "credential", File: path}},
	})
	var out, errs bytes.Buffer
	code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs)
	if code != exitFailed || len(phases) != 1 {
		t.Fatalf("changed operation: exit=%d phases=%v stderr=%s, want exitFailed before commit", code, phases, errs.String())
	}
}

func TestSecretStoreBatchSingleApprovalEndToEnd(t *testing.T) {
	dir := t.TempDir()
	val0 := "FAKE-BATCH-SECRET-0-91827"
	val1 := "FAKE-BATCH-SECRET-1-73645"
	path0 := filepath.Join(dir, "f0")
	path1 := filepath.Join(dir, "f1")
	if err := os.WriteFile(path0, []byte(val0), 0600); err != nil {
		t.Fatal(err)
	}
	// path1 is created lazily only after item 0 commits, proving item 1's file is NOT read during prepare_batch.
	priv, _ := ecdh.P256().GenerateKey(rand.Reader)
	old := call
	t.Cleanup(func() { call = old })

	var phases []string
	var canonTargets []wire.SecretStoreTarget
	var digest string
	call = func(_ context.Context, _ string, args any) (proto.ToolResult, error) {
		raw, _ := json.Marshal(args)
		if strings.Contains(string(raw), val0) || strings.Contains(string(raw), val1) ||
			strings.Contains(string(raw), path0) || strings.Contains(string(raw), path1) {
			t.Fatal("secret value or file path crossed tool boundary")
		}
		var in struct {
			Phase       string                   `json:"phase"`
			Target      wire.SecretStoreTarget   `json:"target"`
			Targets     []wire.SecretStoreTarget `json:"targets"`
			BatchID     string                   `json:"batch_id"`
			BatchDigest string                   `json:"batch_digest"`
			Index       int                      `json:"index"`
			KeyID       string                   `json:"key_id"`
			Sealed      []byte                   `json:"sealed"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Fatal(err)
		}
		phases = append(phases, in.Phase)
		switch in.Phase {
		case "prepare_batch":
			canonTargets = make([]wire.SecretStoreTarget, len(in.Targets))
			for i, tgt := range in.Targets {
				tgt.Vault = "vlt-canonical"
				if tgt.Operation == "edit" && tgt.Title == "" {
					tgt.Title = "Existing Service"
				}
				canonTargets[i] = tgt
			}
			digest = secretStoreBatchDigest(canonTargets)
			b, _ := json.Marshal(storeBatchPrepareResp{BatchID: "sb_test1", BatchDigest: digest, Targets: canonTargets})
			return proto.TextResult(string(b), false), nil
		case "prepare_batch_item":
			if in.BatchID != "sb_test1" || in.BatchDigest != digest {
				t.Fatalf("unexpected batch binding: %+v", in)
			}
			b, _ := json.Marshal(wire.SecretStoreResult{
				Target: canonTargets[in.Index],
				KeyID:  "k-" + strconv.Itoa(in.Index),
				Key:    base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
			})
			return proto.TextResult(string(b), false), nil
		case "commit":
			k, _ := hpke.NewDHKEMPrivateKey(priv)
			plain, err := hpke.Open(k, hpke.HKDFSHA256(), hpke.AES256GCM(), proto.SecretStoreInfo(in.KeyID), in.Sealed)
			if err != nil {
				t.Fatal(err)
			}
			defer clear(plain)
			var vals []proto.SecretStoreValue
			if err := json.Unmarshal(plain, &vals); err != nil {
				t.Fatal(err)
			}
			if in.Index == 0 {
				if len(vals) != 1 || string(vals[0].Value) != val0 {
					t.Fatalf("item 0 decrypted mismatch: %+v", vals)
				}
				if err := os.WriteFile(path1, []byte(val1), 0600); err != nil {
					t.Fatal(err)
				}
				return proto.TextResult(`{"references":{"credential":"op://vlt-canonical/ItemA/credential"}}`, false), nil
			}
			if len(vals) != 1 || string(vals[0].Value) != val1 {
				t.Fatalf("item 1 decrypted mismatch: %+v", vals)
			}
			return proto.TextResult(`{"references":{"credential":"op://vlt-canonical/ItemB/credential","totp":"op://vlt-canonical/ItemB/totp"},"deleted":["old_key"]}`, false), nil
		default:
			t.Fatalf("unexpected phase %q", in.Phase)
			return proto.ToolResult{}, nil
		}
	}

	manifest, _ := json.Marshal(storeBatchFileManifest{
		Items: []storeFileManifest{
			{Operation: "create", Vault: "Dev", Title: "ItemA", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: path0}}},
			{Operation: "edit", Vault: "Dev", Item: "item-b", Fields: []storeFileField{
				{Name: "credential", File: path1},
				{Name: "totp", Type: "OTP"},
				{Name: "old_key", Delete: true},
			}},
		},
	})
	manifestPath := filepath.Join(dir, "batch.json")
	if err := os.WriteFile(manifestPath, manifest, 0600); err != nil {
		t.Fatal(err)
	}

	var out, errs bytes.Buffer
	code := Main(context.Background(), []string{"secret_store", "--from-file", manifestPath}, strings.NewReader(""), &out, &errs)
	if code != exitOK {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), errs.String())
	}
	wantPhases := []string{"prepare_batch", "prepare_batch_item", "commit", "prepare_batch_item", "commit"}
	if strings.Join(phases, ",") != strings.Join(wantPhases, ",") {
		t.Fatalf("phases = %v, want %v", phases, wantPhases)
	}
	if strings.Contains(out.String()+errs.String(), val0) || strings.Contains(out.String()+errs.String(), val1) {
		t.Fatal("plaintext leaked to stdout/stderr")
	}
	var got storeBatchOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid batch json output %q: %v", out.String(), err)
	}
	if got.BatchID != "sb_test1" || got.BatchDigest != digest || got.Summary.Total != 2 || got.Summary.Succeeded != 2 || got.Summary.Failed != 0 || got.Summary.Skipped != 0 || got.Summary.OnError != "continue" || got.Summary.Aborted {
		t.Fatalf("unexpected batch output: %+v", got)
	}
	if len(got.Results) != 2 || got.Results[0].Status != "ok" || got.Results[1].Status != "ok" || len(got.Results[1].Deleted) != 1 {
		t.Fatalf("unexpected item results: %+v", got.Results)
	}
}

func TestSecretStoreBatchManifestValidation(t *testing.T) {
	old := call
	t.Cleanup(func() { call = old })
	called := 0
	call = func(context.Context, string, any) (proto.ToolResult, error) {
		called++
		return proto.ToolResult{}, nil
	}

	tooManyItems := make([]storeFileManifest, 17)
	for i := range tooManyItems {
		tooManyItems[i] = storeFileManifest{Operation: "create", Vault: "Dev", Title: "T" + strconv.Itoa(i), Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: "/tmp/x"}}}
	}
	tooManyItemsJSON, _ := json.Marshal(storeBatchFileManifest{Items: tooManyItems})

	tooManyFields := make([]storeFileManifest, 5)
	for i := range tooManyFields {
		fs := make([]storeFileField, 13)
		for j := range fs {
			fs[j] = storeFileField{Name: "f" + strconv.Itoa(j), File: "/tmp/x"}
		}
		tooManyFields[i] = storeFileManifest{Operation: "create", Vault: "Dev", Title: "F" + strconv.Itoa(i), Category: "API_CREDENTIAL", Fields: fs}
	}
	tooManyFieldsJSON, _ := json.Marshal(storeBatchFileManifest{Items: tooManyFields})

	oversized := `{"items":[{"operation":"create","vault":"Dev","title":"` + strings.Repeat("a", 130<<10) + `","category":"API_CREDENTIAL","fields":[{"name":"credential","file":"/tmp/x"}]}]}`

	for _, raw := range []string{
		`{"items":[]}`,
		`{"items":null}`,
		`{"items":[{"operation":"create","vault":"Dev","title":"A","category":"API_CREDENTIAL","fields":[{"name":"credential","file":"/tmp/x"}]}],"unknown":1}`,
		`{"items":[{"operation":"create","vault":"Dev","title":"A","category":"API_CREDENTIAL","fields":[{"name":"credential","file":"/tmp/x"}]}],"operation":"create"}`,
		`{"items":[{"operation":"create","vault":"Dev","title":"A","category":"API_CREDENTIAL","fields":[{"name":"credential","file":"/tmp/x"}]}],"on_error":"ignore"}`,
		`{"items":[{"operation":"edit","vault":"Dev","item":"id1","fields":[{"name":"a","file":"/tmp/x"}]},{"operation":"edit","vault":"dev","item":"ID1","fields":[{"name":"b","file":"/tmp/y"}]}]}`,
		string(tooManyItemsJSON),
		string(tooManyFieldsJSON),
		oversized,
	} {
		var out, errs bytes.Buffer
		if code := Main(context.Background(), []string{"secret_store", raw}, strings.NewReader(""), &out, &errs); code != exitUsage {
			t.Fatalf("manifest %q: exit=%d, want exitUsage (%d); stderr=%s", raw[:min(len(raw), 120)], code, exitUsage, errs.String())
		}
	}
	if called != 0 {
		t.Fatalf("invalid manifests triggered %d calls, want 0", called)
	}
}

func TestSecretStoreBatchDigestAndFieldTamperRefused(t *testing.T) {
	old := call
	t.Cleanup(func() { call = old })

	manifest, _ := json.Marshal(storeBatchFileManifest{
		Items: []storeFileManifest{
			{Operation: "create", Vault: "Dev", Title: "A", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: "/nonexistent"}}},
		},
	})

	t.Run("digest_mismatch", func(t *testing.T) {
		call = func(_ context.Context, _ string, args any) (proto.ToolResult, error) {
			raw, _ := json.Marshal(args)
			var in struct {
				Targets []wire.SecretStoreTarget `json:"targets"`
			}
			_ = json.Unmarshal(raw, &in)
			b, _ := json.Marshal(storeBatchPrepareResp{BatchID: "sb_1", BatchDigest: strings.Repeat("a", 64), Targets: in.Targets})
			return proto.TextResult(string(b), false), nil
		}
		var out, errs bytes.Buffer
		if code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs); code != exitFailed {
			t.Fatalf("digest mismatch: exit=%d, want exitFailed", code)
		}
	})

	t.Run("mutated_fields", func(t *testing.T) {
		call = func(_ context.Context, _ string, args any) (proto.ToolResult, error) {
			raw, _ := json.Marshal(args)
			var in struct {
				Targets []wire.SecretStoreTarget `json:"targets"`
			}
			_ = json.Unmarshal(raw, &in)
			in.Targets[0].Fields[0].Name = "tampered"
			b, _ := json.Marshal(storeBatchPrepareResp{BatchID: "sb_1", BatchDigest: secretStoreBatchDigest(in.Targets), Targets: in.Targets})
			return proto.TextResult(string(b), false), nil
		}
		var out, errs bytes.Buffer
		if code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs); code != exitFailed {
			t.Fatalf("mutated fields: exit=%d, want exitFailed", code)
		}
	})
}

func TestSecretStoreBatchOnErrorAndGlobalStopMatrix(t *testing.T) {
	dir := t.TempDir()
	p0 := filepath.Join(dir, "s0")
	p1 := filepath.Join(dir, "s1")
	p2 := filepath.Join(dir, "s2")
	for _, p := range []string{p0, p1, p2} {
		if err := os.WriteFile(p, []byte("FAKE-VAL"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	priv, _ := ecdh.P256().GenerateKey(rand.Reader)
	old := call
	t.Cleanup(func() { call = old })

	runCase := func(t *testing.T, onError string, item1CommitErr proto.ToolResult, useMissingFile1 bool) (int, storeBatchOutput, int) {
		t.Helper()
		item1Path := p1
		if useMissingFile1 {
			item1Path = filepath.Join(dir, "missing")
		}
		manifest, _ := json.Marshal(storeBatchFileManifest{
			OnError: onError,
			Items: []storeFileManifest{
				{Operation: "create", Vault: "Dev", Title: "A", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: p0}}},
				{Operation: "create", Vault: "Dev", Title: "B", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: item1Path}}},
				{Operation: "create", Vault: "Dev", Title: "C", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: p2}}},
			},
		})
		var canon []wire.SecretStoreTarget
		var digest string
		item2Calls := 0
		call = func(_ context.Context, _ string, args any) (proto.ToolResult, error) {
			raw, _ := json.Marshal(args)
			var in struct {
				Phase   string                   `json:"phase"`
				Targets []wire.SecretStoreTarget `json:"targets"`
				Index   int                      `json:"index"`
			}
			_ = json.Unmarshal(raw, &in)
			switch in.Phase {
			case "prepare_batch":
				canon = in.Targets
				digest = secretStoreBatchDigest(canon)
				b, _ := json.Marshal(storeBatchPrepareResp{BatchID: "sb_m", BatchDigest: digest, Targets: canon})
				return proto.TextResult(string(b), false), nil
			case "prepare_batch_item":
				if in.Index == 2 {
					item2Calls++
				}
				b, _ := json.Marshal(wire.SecretStoreResult{
					Target: canon[in.Index],
					KeyID:  "k-" + strconv.Itoa(in.Index),
					Key:    base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
				})
				return proto.TextResult(string(b), false), nil
			case "commit":
				if in.Index == 1 && item1CommitErr.IsError {
					return item1CommitErr, nil
				}
				return proto.TextResult(`{"references":{"credential":"op://Dev/Item/credential"}}`, false), nil
			default:
				return proto.TextResult("bad phase", true), nil
			}
		}
		var out, errs bytes.Buffer
		code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs)
		var got storeBatchOutput
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("stdout json parse error: %v (stdout=%q stderr=%q)", err, out.String(), errs.String())
		}
		return code, got, item2Calls
	}

	t.Run("continue_on_single_item_error", func(t *testing.T) {
		code, got, item2Calls := runCase(t, "continue", proto.TextResult("1Password refused this storage target", true), false)
		if code != exitFailed || got.Summary.Succeeded != 2 || got.Summary.Failed != 1 || got.Summary.Skipped != 0 || got.Summary.Aborted || item2Calls != 1 {
			t.Fatalf("continue: code=%d summary=%+v item2Calls=%d", code, got.Summary, item2Calls)
		}
	})

	t.Run("stop_on_single_item_local_file_error", func(t *testing.T) {
		code, got, item2Calls := runCase(t, "stop", proto.ToolResult{}, true)
		if code != exitFailed || got.Summary.Succeeded != 1 || got.Summary.Failed != 1 || got.Summary.Skipped != 1 || !got.Summary.Aborted || item2Calls != 0 {
			t.Fatalf("stop: code=%d summary=%+v item2Calls=%d", code, got.Summary, item2Calls)
		}
		if got.Results[1].ErrorKind != "usage" || got.Results[2].Status != "skipped" {
			t.Fatalf("unexpected results: %+v", got.Results)
		}
	})

	t.Run("global_stop_locked_overrides_continue", func(t *testing.T) {
		code, got, item2Calls := runCase(t, "continue", proto.ErrorResult(proto.ToolErrorUnavailable, "1Password is locked", 0), false)
		if code != exitUnavailable || got.Summary.Succeeded != 1 || got.Summary.Failed != 1 || got.Summary.Skipped != 1 || !got.Summary.Aborted || item2Calls != 0 {
			t.Fatalf("locked: code=%d summary=%+v item2Calls=%d", code, got.Summary, item2Calls)
		}
	})

	t.Run("global_stop_rate_limited_overrides_continue", func(t *testing.T) {
		code, got, item2Calls := runCase(t, "continue", proto.ErrorResult(proto.ToolErrorRateLimited, "rate limit reached", 0), false)
		if code != exitRateLimited || got.Summary.Succeeded != 1 || got.Summary.Failed != 1 || got.Summary.Skipped != 1 || !got.Summary.Aborted || item2Calls != 0 {
			t.Fatalf("rate_limited: code=%d summary=%+v item2Calls=%d", code, got.Summary, item2Calls)
		}
	})
}

func TestSecretStoreBatchDeclinedAndLeaseExpiredExitCodes(t *testing.T) {
	old := call
	t.Cleanup(func() { call = old })

	manifest, _ := json.Marshal(storeBatchFileManifest{
		Items: []storeFileManifest{
			{Operation: "create", Vault: "Dev", Title: "A", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: "/nonexistent-1"}}},
			{Operation: "create", Vault: "Dev", Title: "B", Category: "API_CREDENTIAL", Fields: []storeFileField{{Name: "credential", File: "/nonexistent-2"}}},
		},
	})

	for _, tc := range []struct {
		kind string
		want int
	}{
		{proto.ToolErrorDeclined, exitDeclined},
		{proto.ToolErrorUnanswered, exitUnanswered},
		{proto.ToolErrorUnavailable, exitUnavailable},
		{proto.ToolErrorRateLimited, exitRateLimited},
	} {
		call = func(context.Context, string, any) (proto.ToolResult, error) {
			return proto.ErrorResult(tc.kind, "synthetic precheck error", 0), nil
		}
		var out, errs bytes.Buffer
		if code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs); code != tc.want {
			t.Fatalf("prepare_batch kind=%s: exit=%d, want %d", tc.kind, code, tc.want)
		}
	}

	// Lease expiry on item 0 aborts batch and marks item 1 skipped without calling prepare_batch_item for item 1.
	item1Calls := 0
	call = func(_ context.Context, _ string, args any) (proto.ToolResult, error) {
		raw, _ := json.Marshal(args)
		var in struct {
			Phase   string                   `json:"phase"`
			Targets []wire.SecretStoreTarget `json:"targets"`
			Index   int                      `json:"index"`
		}
		_ = json.Unmarshal(raw, &in)
		if in.Phase == "prepare_batch" {
			b, _ := json.Marshal(storeBatchPrepareResp{BatchID: "sb_exp", BatchDigest: secretStoreBatchDigest(in.Targets), Targets: in.Targets})
			return proto.TextResult(string(b), false), nil
		}
		if in.Index == 1 {
			item1Calls++
		}
		return proto.TextResult("batch secret storage approval has expired; nothing further was written", true), nil
	}
	var out, errs bytes.Buffer
	code := Main(context.Background(), []string{"secret_store", string(manifest)}, strings.NewReader(""), &out, &errs)
	if code != exitFailed || item1Calls != 0 {
		t.Fatalf("lease expired: exit=%d item1Calls=%d stdout=%s", code, item1Calls, out.String())
	}
	var got storeBatchOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal expired output: %v", err)
	}
	if got.Summary.Failed != 1 || got.Summary.Skipped != 1 || !got.Summary.Aborted {
		t.Fatalf("unexpected expired summary: %+v", got.Summary)
	}
}
