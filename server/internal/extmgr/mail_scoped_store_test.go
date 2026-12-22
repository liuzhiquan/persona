package extmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	sdk "github.com/nwverse/persona/sdk/go/mailwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extmgr/mailhost"
	"github.com/nwverse/persona/server/internal/secretkey"
)

// A fresh installation uses its own worker wrapping key and database scope. A legacy mail_accounts.json in the
// manager directory must not be imported, and another installation's worker ciphertext cannot be replayed.
func TestMailScopedStoreCallIsolationAndReinstall(t *testing.T) {
	ctx := t.Context()
	database := storagePostgres(t)
	dir := t.TempDir()
	box := secretkey.NewWithFallback(filepath.Join(dir, "secret.key"))
	installed := time.Date(2026, 12, 23, 2, 3, 4, 0, time.UTC)
	first := db.ExtensionInstallationScope("mail-scoped-test", installed)
	second := db.ExtensionInstallationScope("mail-scoped-test", installed.Add(time.Microsecond))
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = database.ReplaceMailAccountsScoped(cleanup, first, nil)
		_ = database.ReplaceMailAccountsScoped(cleanup, second, nil)
	})

	// If the scoped store tried the legacy import this malformed file would fail the load.
	if err := os.WriteFile(filepath.Join(dir, "mail_accounts.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	callStore := func(scope, method string, body json.RawMessage) (any, error) {
		scoped, err := database.ForInstallation(scope)
		if err != nil {
			return nil, err
		}
		return mailhost.StoreCall(ctx, "", scoped, box, sdk.RuntimeConfig{}, method, body, scope)
	}
	load := func(scope string) sdk.AccountSnapshot {
		t.Helper()
		out, err := callStore(scope, "mailstore.load", nil)
		if err != nil {
			t.Fatalf("load %s: %v", scope, err)
		}
		return out.(sdk.AccountSnapshot)
	}
	firstLoad := load(first)
	if len(firstLoad.Rows) != 0 || len(firstLoad.Config.Key) != 32 {
		t.Fatalf("first install: %d rows, key %d bytes", len(firstLoad.Rows), len(firstLoad.Config.Key))
	}
	secondLoad := load(second)
	if len(secondLoad.Rows) != 0 || bytes.Equal(firstLoad.Config.Key, secondLoad.Config.Key) {
		t.Fatal("two installations shared a worker wrapping key")
	}

	const id, email, password = "same-id", "same@example.com", "scoped-password"
	workerSecret, err := secretkey.SealWith(firstLoad.Config.Key, password)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]sdk.AccountRow{{
		ID: id, Email: email,
		Data:        json.RawMessage(`{"id":"same-id","email":"same@example.com","username":"same@example.com","provider":"imap","auth":"password"}`),
		PasswordEnc: workerSecret,
	}})
	if err != nil {
		t.Fatal(err)
	}
	call := func(scope, method string, body json.RawMessage) error {
		t.Helper()
		_, err := callStore(scope, method, body)
		return err
	}
	if err := call(first, "mailstore.replace", raw); err != nil {
		t.Fatal(err)
	}
	stored, err := database.MailAccountsScoped(ctx, first)
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored rows: %+v %v", stored, err)
	}
	plain, err := box.Open(stored[0].PasswordEnc)
	if err != nil || plain != password {
		t.Fatalf("database ciphertext did not seal with the manager key: %q %v", plain, err)
	}

	// The second installation starts empty and cannot unwrap the first installation's worker ciphertext.
	if rows, err := database.MailAccountsScoped(ctx, second); err != nil || len(rows) != 0 {
		t.Fatalf("second install saw first install rows: %+v %v", rows, err)
	}
	if err := call(second, "mailstore.replace", raw); err == nil {
		t.Fatal("second installation accepted another installation's worker ciphertext")
	}
	if rows, err := database.MailAccountsScoped(ctx, second); err != nil || len(rows) != 0 {
		t.Fatalf("failed cross-scope write left rows: %+v %v", rows, err)
	}

	again := load(first)
	if len(again.Rows) != 1 {
		t.Fatalf("first install lost its account: %d rows", len(again.Rows))
	}
	workerPlain, err := secretkey.OpenWith(again.Config.Key, again.Rows[0].PasswordEnc)
	if err != nil || workerPlain != password {
		t.Fatalf("first install could not reopen its credential: %q %v", workerPlain, err)
	}

	// Microsoft settings use the same scope boundary and worker key.
	clientSecret, err := secretkey.SealWith(firstLoad.Config.Key, "first-client")
	if err != nil {
		t.Fatal(err)
	}
	clientRaw, _ := json.Marshal(sdk.ClientSetting{Enc: clientSecret})
	if err := call(first, "mailstore.microsoft.set", clientRaw); err != nil {
		t.Fatal(err)
	}
	out, err := callStore(first, "mailstore.microsoft", nil)
	if err != nil {
		t.Fatal(err)
	}
	firstSetting := out.(sdk.ClientSetting)
	if !firstSetting.Found {
		t.Fatal("first install lost its Microsoft setting row")
	}
	clientPlain, err := secretkey.OpenWith(firstLoad.Config.Key, firstSetting.Enc)
	if err != nil || clientPlain != "first-client" {
		t.Fatalf("first Microsoft setting: %q %v", clientPlain, err)
	}
	out, err = callStore(second, "mailstore.microsoft", nil)
	if err != nil {
		t.Fatal(err)
	}
	if secondSetting := out.(sdk.ClientSetting); secondSetting.Found || secondSetting.Enc != "" {
		t.Fatalf("second install read the first Microsoft setting: %+v", secondSetting)
	}
}
