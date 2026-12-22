package toolcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	secretStoreManifestMost    = 128 << 10
	secretStoreBatchItemsMost  = 16
	secretStoreBatchFieldsMost = 64
)

type storeFileField struct {
	Name   string `json:"name"`
	Type   string `json:"type,omitempty"`
	File   string `json:"file,omitempty"`
	Delete bool   `json:"delete,omitempty"`
}
type storeFileManifest struct {
	Operation string           `json:"operation"`
	Vault     string           `json:"vault"`
	Item      string           `json:"item,omitempty"`
	Title     string           `json:"title,omitempty"`
	Category  string           `json:"category,omitempty"`
	Fields    []storeFileField `json:"fields"`
}
type storeBatchFileManifest struct {
	Items   []storeFileManifest `json:"items"`
	OnError string              `json:"on_error,omitempty"`
}
type storeBatchPrepareResp struct {
	BatchID     string                   `json:"batch_id"`
	BatchDigest string                   `json:"batch_digest"`
	Targets     []wire.SecretStoreTarget `json:"targets"`
}
type storeBatchItemResult struct {
	Index      int               `json:"index"`
	Operation  string            `json:"operation"`
	Vault      string            `json:"vault"`
	Item       string            `json:"item,omitempty"`
	Title      string            `json:"title,omitempty"`
	Status     string            `json:"status"`
	References map[string]string `json:"references,omitempty"`
	Deleted    []string          `json:"deleted,omitempty"`
	Error      string            `json:"error,omitempty"`
	ErrorKind  string            `json:"error_kind,omitempty"`
}
type storeBatchSummary struct {
	Total     int    `json:"total"`
	Succeeded int    `json:"succeeded"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped"`
	OnError   string `json:"on_error"`
	Aborted   bool   `json:"aborted"`
}
type storeBatchOutput struct {
	BatchID     string                 `json:"batch_id"`
	BatchDigest string                 `json:"batch_digest"`
	Results     []storeBatchItemResult `json:"results"`
	Summary     storeBatchSummary      `json:"summary"`
}

// readPrivateFile refuses links, devices and group/world-readable files (where the mode says so: osproc.PosixFileMode)
// before reading, and verifies that the opened file is the one inspected. Errors are deliberately constant (no file
// contents or OS messages).
func readPrivateFile(path string, most int) ([]byte, error) {
	bad := errors.New("could not read a private regular source file (0600 required)")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || osproc.PosixFileMode && st.Mode().Perm()&0077 != 0 {
		return nil, bad
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) || !actual.Mode().IsRegular() || osproc.PosixFileMode && actual.Mode().Perm()&0077 != 0 {
		return nil, bad
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(most+1)))
	if err != nil || len(b) > most {
		clear(b)
		return nil, bad
	}
	return b, nil
}
func buildStoreTarget(m storeFileManifest) (wire.SecretStoreTarget, error) {
	t := wire.SecretStoreTarget{Operation: m.Operation, Vault: m.Vault, Item: m.Item, Title: m.Title, Category: m.Category}
	for _, f := range m.Fields {
		if f.Delete {
			if m.Operation != "edit" || f.File != "" || f.Type != "" {
				return t, errors.New("delete fields are allowed only on edit without type or file")
			}
			t.Fields = append(t.Fields, wire.SecretStoreField{Name: f.Name, Delete: true})
			continue
		}
		if f.File == "" {
			if m.Operation != "edit" || f.Type == "" {
				return t, errors.New("every secret field requires a local file, or on edit an explicit type to update in place")
			}
			t.Fields = append(t.Fields, wire.SecretStoreField{Name: f.Name, Type: f.Type, KeepValue: true})
			continue
		}
		typ := f.Type
		if typ == "" {
			typ = "CONCEALED"
		}
		t.Fields = append(t.Fields, wire.SecretStoreField{Name: f.Name, Type: typ})
	}
	return t, t.Validate()
}

func storeManifest(raw []byte) (storeFileManifest, wire.SecretStoreTarget, error) {
	var m storeFileManifest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF {
		return m, wire.SecretStoreTarget{}, errors.New("invalid secret storage file manifest; fields accept name, type, file and delete only")
	}
	t, err := buildStoreTarget(m)
	return m, t, err
}

func isBatchManifest(raw []byte) bool {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return false
	}
	_, hasItems := top["items"]
	return hasItems
}

func validateBatchEditUniqueness(targets []wire.SecretStoreTarget) error {
	seenEdits := map[string]bool{}
	for _, t := range targets {
		if t.Operation != "edit" {
			continue
		}
		k := strings.ToLower(t.Vault) + "\x00" + strings.ToLower(t.Item)
		if seenEdits[k] {
			return errors.New("duplicate edit target for the same vault and item in batch manifest")
		}
		seenEdits[k] = true
	}
	return nil
}

func storeBatchManifest(raw []byte) (storeBatchFileManifest, []wire.SecretStoreTarget, error) {
	var m storeBatchFileManifest
	if len(raw) > secretStoreManifestMost {
		return m, nil, errors.New("secret storage batch manifest exceeds 128 KiB limit")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF {
		return m, nil, errors.New("invalid secret storage batch manifest; accepted keys are items and on_error")
	}
	if m.OnError == "" {
		m.OnError = "continue"
	}
	if m.OnError != "continue" && m.OnError != "stop" {
		return m, nil, errors.New("invalid batch on_error policy; must be continue or stop")
	}
	if len(m.Items) < 1 || len(m.Items) > secretStoreBatchItemsMost {
		return m, nil, errors.New("secret storage batch manifest must contain between 1 and 16 items")
	}
	targets := make([]wire.SecretStoreTarget, 0, len(m.Items))
	totalFields := 0
	for _, item := range m.Items {
		t, err := buildStoreTarget(item)
		if err != nil {
			return m, nil, err
		}
		totalFields += len(t.Fields)
		if totalFields > secretStoreBatchFieldsMost {
			return m, nil, errors.New("secret storage batch manifest exceeds 64 total fields")
		}
		targets = append(targets, t)
	}
	if err := validateBatchEditUniqueness(targets); err != nil {
		return m, nil, err
	}
	return m, targets, nil
}

func secretStoreBatchDigest(targets []wire.SecretStoreTarget) string {
	b, _ := json.Marshal(targets)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func isBatchLeaseStopMessage(msg string) bool {
	return strings.Contains(msg, "batch secret storage approval")
}

func errorKindForCode(code int) string {
	if kind := kinds[code]; kind != "" {
		return kind
	}
	return "failed"
}

const secretStoreUsage = `personad tool secret_store --from-file <private metadata manifest | ->
Create or edit one or more 1Password items through the configured resident 1Password computer after phone approval.
Manifest and every field file must be private regular files (0600, no symlinks). Values are read only after approval and HPKE-encrypted to the resident computer.

Create example:
  {"operation":"create","vault":"Personal","title":"Service key","category":"API_CREDENTIAL","fields":[{"name":"credential","type":"CONCEALED","file":"/private/path/key"}]}

Edit example:
  {"operation":"edit","vault":"<vault-id>","item":"<item-id>","fields":[{"name":"credential","type":"CONCEALED","file":"/private/path/key"}]}

Batch example (single-card approval for 1..16 items, <=64 total fields):
  {"items":[{"operation":"create","vault":"Personal","title":"Key A","category":"API_CREDENTIAL","fields":[{"name":"credential","file":"/private/path/a"}]}],"on_error":"continue"}

Read-only metadata tools (never prompt or return secret values):
  personad tool onepassword_vaults '{}'
  personad tool onepassword_search '{"vault":"<vault-id>","query":"<title>"}'
  personad tool onepassword_item '{"vault":"<vault-id>","item":"<item-id>"}'`

func secretStore(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprintln(stdout, secretStoreUsage)
		return exitOK
	}
	fail := failer{name: "personad tool secret_store", stderr: stderr}
	var raw []byte
	var err error
	switch {
	case len(args) == 2 && args[0] == "--from-file":
		if args[1] == "-" {
			raw, err = readStdin(stdin)
		} else {
			raw, err = readPrivateFile(args[1], secretStoreManifestMost)
		}
	case len(args) == 1:
		if args[0] == "-" {
			raw, err = readStdin(stdin)
		} else {
			raw = []byte(args[0])
		}
	default:
		return fail.fail(exitUsage, "personad tool secret_store --from-file <private metadata manifest | ->", 0)
	}
	if err != nil {
		return fail.fail(exitUsage, "could not read the secret storage manifest", 0)
	}
	defer clear(raw)
	if len(raw) > secretStoreManifestMost {
		return fail.fail(exitUsage, "secret storage manifest exceeds 128 KiB limit", 0)
	}
	if isBatchManifest(raw) {
		return secretStoreBatch(ctx, raw, stdout, fail)
	}
	m, target, err := storeManifest(raw)
	if err != nil {
		return fail.fail(exitUsage, err.Error(), 0)
	}
	res, err := call(ctx, "secret_store", map[string]any{"phase": "prepare", "target": target})
	if err != nil {
		if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fail.unreachable(ctx, err)
		}
		return fail.fail(exitUnavailable, "secret storage approval could not be reached", 0)
	}
	if res.IsError {
		code, retry := classify(res)
		return fail.fail(code, firstText(res), retry)
	}
	var key wire.SecretStoreResult
	if json.Unmarshal([]byte(firstText(res)), &key) != nil || key.KeyID == "" || key.Key == "" ||
		key.Target.Operation != target.Operation || key.Target.Validate() != nil {
		return fail.fail(exitFailed, "invalid secret storage preparation", 0)
	}
	// Only the metadata may have been canonicalized; fields must be exactly those whose files were named.
	wanted, _ := json.Marshal(target.Fields)
	got, _ := json.Marshal(key.Target.Fields)
	if !bytes.Equal(wanted, got) {
		return fail.fail(exitFailed, "secret storage fields changed", 0)
	}
	values := make([]proto.SecretStoreValue, 0, len(m.Fields))
	defer func() {
		for _, v := range values {
			clear(v.Value)
		}
	}()
	for _, f := range m.Fields {
		if f.Delete || f.File == "" {
			continue
		}
		b, e := readPrivateFile(f.File, wire.SecretStoreValueMost)
		if e != nil || len(b) == 0 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			clear(b)
			return fail.fail(exitUsage, "a field file is unavailable, empty, too large or not UTF-8 text; no values were sent", 0)
		}
		values = append(values, proto.SecretStoreValue{Name: f.Name, Value: b})
	}
	sealed, err := proto.SealSecretStore(key.Key, key.KeyID, values)
	if err != nil {
		return fail.fail(exitFailed, "secret storage encryption failed", 0)
	}
	defer clear(sealed)
	res, err = call(ctx, "secret_store", map[string]any{"phase": "commit", "target": key.Target, "key_id": key.KeyID, "sealed": base64.StdEncoding.EncodeToString(sealed)})
	if err != nil {
		if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fail.fail(exitInterrupted, "interrupted: secret storage result unavailable; check metadata before retrying", 0)
		}
		return fail.fail(exitUnavailable, "secret storage result unavailable; check metadata before retrying", 0)
	}
	if res.IsError {
		code, retry := classify(res)
		return fail.fail(code, firstText(res), retry)
	}
	fmt.Fprintln(stdout, firstText(res))
	return exitOK
}

func secretStoreBatch(ctx context.Context, raw []byte, stdout io.Writer, fail failer) int {
	m, reqTargets, err := storeBatchManifest(raw)
	if err != nil {
		return fail.fail(exitUsage, err.Error(), 0)
	}
	res, err := call(ctx, "secret_store", map[string]any{"phase": "prepare_batch", "targets": reqTargets})
	if err != nil {
		if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fail.unreachable(ctx, err)
		}
		return fail.fail(exitUnavailable, "secret storage approval could not be reached", 0)
	}
	if res.IsError {
		code, retry := classify(res)
		return fail.fail(code, firstText(res), retry)
	}
	var prep storeBatchPrepareResp
	if json.Unmarshal([]byte(firstText(res)), &prep) != nil || prep.BatchID == "" || prep.BatchDigest == "" ||
		len(prep.Targets) != len(reqTargets) {
		return fail.fail(exitFailed, "invalid batch secret storage preparation", 0)
	}
	if secretStoreBatchDigest(prep.Targets) != prep.BatchDigest {
		return fail.fail(exitFailed, "batch secret storage digest mismatch", 0)
	}
	if validateBatchEditUniqueness(prep.Targets) != nil {
		return fail.fail(exitFailed, "invalid batch secret storage preparation", 0)
	}
	for i := range reqTargets {
		if prep.Targets[i].Operation != reqTargets[i].Operation || prep.Targets[i].Validate() != nil {
			return fail.fail(exitFailed, "invalid batch secret storage preparation", 0)
		}
		wanted, _ := json.Marshal(reqTargets[i].Fields)
		got, _ := json.Marshal(prep.Targets[i].Fields)
		if !bytes.Equal(wanted, got) {
			return fail.fail(exitFailed, "secret storage fields changed", 0)
		}
	}

	results := make([]storeBatchItemResult, 0, len(prep.Targets))
	succeeded, failed, skipped := 0, 0, 0
	aborted := false
	abortCode := 0
	allFailedUsage := true

	markSkipped := func(start int, reason string) {
		for j := start; j < len(prep.Targets); j++ {
			t := prep.Targets[j]
			results = append(results, storeBatchItemResult{
				Index:     j,
				Operation: t.Operation,
				Vault:     t.Vault,
				Item:      t.Item,
				Title:     t.Title,
				Status:    "skipped",
				Error:     reason,
			})
			skipped++
		}
	}

	for i := range prep.Targets {
		if ctx.Err() != nil {
			aborted = true
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				abortCode = exitUnavailable
				markSkipped(i, "aborted after timeout")
			} else {
				abortCode = exitInterrupted
				markSkipped(i, "aborted after interruption")
			}
			break
		}
		itemRes, code, globalStop := executeBatchItem(ctx, prep.BatchID, prep.BatchDigest, i, m.Items[i], prep.Targets[i])
		results = append(results, itemRes)
		if itemRes.Status == "ok" {
			succeeded++
			continue
		}
		failed++
		if code != exitUsage {
			allFailedUsage = false
		}
		if globalStop {
			aborted = true
			abortCode = code
			markSkipped(i+1, "aborted after global failure")
			break
		}
		if m.OnError == "stop" {
			aborted = true
			markSkipped(i+1, "skipped after prior item failure")
			break
		}
	}

	out := storeBatchOutput{
		BatchID:     prep.BatchID,
		BatchDigest: prep.BatchDigest,
		Results:     results,
		Summary: storeBatchSummary{
			Total:     len(prep.Targets),
			Succeeded: succeeded,
			Failed:    failed,
			Skipped:   skipped,
			OnError:   m.OnError,
			Aborted:   aborted,
		},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(out)
	_, _ = stdout.Write(buf.Bytes())

	if failed == 0 && skipped == 0 {
		return exitOK
	}
	if abortCode != 0 {
		return abortCode
	}
	if allFailedUsage && succeeded == 0 {
		return exitUsage
	}
	return exitFailed
}

func executeBatchItem(ctx context.Context, batchID, batchDigest string, index int, itemManifest storeFileManifest, target wire.SecretStoreTarget) (storeBatchItemResult, int, bool) {
	base := storeBatchItemResult{
		Index:     index,
		Operation: target.Operation,
		Vault:     target.Vault,
		Item:      target.Item,
		Title:     target.Title,
	}
	failItem := func(code int, msg string, globalStop bool) (storeBatchItemResult, int, bool) {
		base.Status = "failed"
		base.Error = msg
		base.ErrorKind = errorKindForCode(code)
		return base, code, globalStop
	}

	res, err := call(ctx, "secret_store", map[string]any{
		"phase":        "prepare_batch_item",
		"batch_id":     batchID,
		"batch_digest": batchDigest,
		"index":        index,
		"target":       target,
	})
	if err != nil {
		if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return failItem(exitInterrupted, "interrupted: secret storage item preparation was stopped", true)
		}
		return failItem(exitUnavailable, "secret storage item preparation could not be reached", true)
	}
	if res.IsError {
		code, _ := classify(res)
		msg := firstText(res)
		globalStop := code == exitUnavailable || code == exitRateLimited || code == exitInterrupted || isBatchLeaseStopMessage(msg)
		return failItem(code, msg, globalStop)
	}
	var key wire.SecretStoreResult
	if json.Unmarshal([]byte(firstText(res)), &key) != nil || key.KeyID == "" || key.Key == "" || key.Target.Validate() != nil {
		return failItem(exitFailed, "invalid secret storage item preparation", true)
	}
	wantTarget, _ := json.Marshal(target)
	gotTarget, _ := json.Marshal(key.Target)
	if !bytes.Equal(wantTarget, gotTarget) {
		return failItem(exitFailed, "secret storage target changed after batch approval", true)
	}

	values := make([]proto.SecretStoreValue, 0, len(itemManifest.Fields))
	defer func() {
		for _, v := range values {
			clear(v.Value)
		}
	}()
	for _, f := range itemManifest.Fields {
		if f.Delete || f.File == "" {
			continue
		}
		b, e := readPrivateFile(f.File, wire.SecretStoreValueMost)
		if e != nil || len(b) == 0 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			clear(b)
			return failItem(exitUsage, "a field file is unavailable, empty, too large or not UTF-8 text; no values were sent", false)
		}
		values = append(values, proto.SecretStoreValue{Name: f.Name, Value: b})
	}
	sealed, err := proto.SealSecretStore(key.Key, key.KeyID, values)
	if err != nil {
		return failItem(exitFailed, "secret storage encryption failed", false)
	}
	defer clear(sealed)

	res, err = call(ctx, "secret_store", map[string]any{
		"phase":    "commit",
		"target":   key.Target,
		"key_id":   key.KeyID,
		"sealed":   base64.StdEncoding.EncodeToString(sealed),
		"batch_id": batchID,
		"index":    index,
	})
	if err != nil {
		if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return failItem(exitInterrupted, "interrupted: secret storage result unavailable; check metadata before retrying", true)
		}
		return failItem(exitUnavailable, "secret storage result unavailable; check metadata before retrying", true)
	}
	if res.IsError {
		code, _ := classify(res)
		msg := firstText(res)
		globalStop := code == exitUnavailable || code == exitRateLimited || code == exitInterrupted
		return failItem(code, msg, globalStop)
	}
	var committed struct {
		References map[string]string `json:"references"`
		Deleted    []string          `json:"deleted"`
	}
	if json.Unmarshal([]byte(firstText(res)), &committed) != nil {
		return failItem(exitFailed, "invalid secret storage commit response", false)
	}
	base.Status = "ok"
	base.References = committed.References
	base.Deleted = committed.Deleted
	return base, exitOK, false
}
