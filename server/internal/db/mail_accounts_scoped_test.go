package db

import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/secretkey"
)

func newScopedMailDB(t *testing.T) *DB {
	t.Helper()
	url := migratedDatabase(t, ManagerSet)
	d, err := Open(t.Context(), url, ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func testMailRow(t *testing.T, id, email, passwordEnc, oauthEnc string) MailAccountRow {
	t.Helper()
	data, err := json.Marshal(struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		Username string `json:"username"`
		Provider string `json:"provider"`
		Auth     string `json:"auth"`
	}{ID: id, Email: email, Username: email, Provider: "imap", Auth: "password"})
	if err != nil {
		t.Fatal(err)
	}
	return MailAccountRow{ID: id, Email: email, Data: data, PasswordEnc: passwordEnc, OAuthEnc: oauthEnc}
}

func TestMailAccountsScopedIsolationAndConstraints(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	const (
		scopeA = "mail@1000001"
		scopeB = "mail@2000002"
		id     = "same-id"
		email  = "same@example.com"
	)
	if err := d.ReplaceMailAccounts(ctx, []MailAccountRow{testMailRow(t, id, email, "legacy-secret", "")}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceMailAccountsScoped(ctx, scopeA, []MailAccountRow{testMailRow(t, id, email, "a-secret", "")}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceMailAccountsScoped(ctx, scopeB, []MailAccountRow{testMailRow(t, id, email, "b-secret", "")}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ scope, want string }{{scopeA, "a-secret"}, {scopeB, "b-secret"}} {
		rows, err := d.MailAccountsScoped(ctx, tc.scope)
		if err != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Email != email || rows[0].PasswordEnc != tc.want {
			t.Fatalf("%s: rows %+v, err %v", tc.scope, rows, err)
		}
	}
	legacy, err := d.MailAccounts(ctx)
	if err != nil || len(legacy) != 1 || legacy[0].PasswordEnc != "legacy-secret" {
		t.Fatalf("legacy rows %+v, err %v", legacy, err)
	}

	// Both identity constraints are per installation: the same values exist in three scopes, but not twice in one.
	if _, err := d.pool.Exec(ctx, `INSERT INTO mail_accounts_scoped
		(installation_scope, id, email, data) VALUES ($1, 'other-id', $2, '{}')`, scopeA, email); err == nil {
		t.Fatal("duplicate email inside one installation was accepted")
	}
	if _, err := d.pool.Exec(ctx, `INSERT INTO mail_accounts_scoped
		(installation_scope, id, email, data) VALUES ($1, $2, 'other@example.com', '{}')`, scopeA, id); err == nil {
		t.Fatal("duplicate id inside one installation was accepted")
	}

	if err := d.ReplaceMailAccountsScoped(ctx, scopeA, nil); err != nil {
		t.Fatal(err)
	}
	if rows, err := d.MailAccountsScoped(ctx, scopeA); err != nil || len(rows) != 0 {
		t.Fatalf("empty replacement did not clear scope A: %+v %v", rows, err)
	}
	if rows, err := d.MailAccountsScoped(ctx, scopeB); err != nil || len(rows) != 1 || rows[0].PasswordEnc != "b-secret" {
		t.Fatalf("empty replacement in A touched B: %+v %v", rows, err)
	}
	if rows, err := d.MailAccounts(ctx); err != nil || len(rows) != 1 || rows[0].PasswordEnc != "legacy-secret" {
		t.Fatalf("empty replacement in A touched the legacy table: %+v %v", rows, err)
	}

	if _, err := d.MailAccountsScoped(ctx, ""); err == nil {
		t.Fatal("empty scope was accepted for read")
	}
	if err := d.ReplaceMailAccountsScoped(ctx, "", nil); err == nil {
		t.Fatal("empty scope was accepted for replace")
	}
	if _, _, err := d.MailClientSettingScoped(ctx, ""); err == nil {
		t.Fatal("empty scope was accepted for setting read")
	}
	if err := d.PutMailClientSettingScoped(ctx, "", ""); err == nil {
		t.Fatal("empty scope was accepted for setting write")
	}
}

func TestMailClientSettingScopedIsolation(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	const scopeA, scopeB = "mail@1000001", "mail@2000002"

	found, enc, err := d.MailClientSettingScoped(ctx, scopeA)
	if err != nil || found || enc != "" {
		t.Fatalf("missing setting: found=%v enc=%q err=%v", found, enc, err)
	}
	if err := d.PutMailClientSettingScoped(ctx, scopeA, "a-client"); err != nil {
		t.Fatal(err)
	}
	if found, _, err := d.MailClientSettingScoped(ctx, scopeB); err != nil || found {
		t.Fatalf("scope B saw A's setting: found=%v err=%v", found, err)
	}
	if err := d.PutMailClientSettingScoped(ctx, scopeB, "b-client"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ scope, want string }{{scopeA, "a-client"}, {scopeB, "b-client"}} {
		found, enc, err := d.MailClientSettingScoped(ctx, tc.scope)
		if err != nil || !found || enc != tc.want {
			t.Fatalf("%s: found=%v enc=%q err=%v", tc.scope, found, enc, err)
		}
	}
	var globalRows int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM settings WHERE key = 'mail.microsoft_client'`).Scan(&globalRows); err != nil {
		t.Fatal(err)
	}
	if globalRows != 0 {
		t.Fatalf("scoped Microsoft writes touched the legacy settings row: %d", globalRows)
	}
}

func TestMailAccountsScopedConcurrentReplacements(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	const scopeA, scopeB = "mail@1000001", "mail@2000002"
	if err := d.ReplaceMailAccounts(ctx, []MailAccountRow{testMailRow(t, "legacy", "legacy@example.com", "legacy", "")}); err != nil {
		t.Fatal(err)
	}
	rowsA := []MailAccountRow{testMailRow(t, "same-id", "same@example.com", "a-secret", "")}
	rowsB := []MailAccountRow{testMailRow(t, "same-id", "same@example.com", "b-secret", "")}

	const iterations = 12
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, tc := range []struct {
		scope string
		rows  []MailAccountRow
		want  string
	}{{scopeA, rowsA, "a-secret"}, {scopeB, rowsB, "b-secret"}} {
		wg.Add(1)
		go func(scope string, rows []MailAccountRow, want string) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				if err := d.ReplaceMailAccountsScoped(ctx, scope, rows); err != nil {
					errs <- fmt.Errorf("%s replace %d: %w", scope, i, err)
					return
				}
				got, err := d.MailAccountsScoped(ctx, scope)
				if err != nil {
					errs <- fmt.Errorf("%s read %d: %w", scope, i, err)
					return
				}
				if len(got) != 1 || got[0].PasswordEnc != want {
					errs <- fmt.Errorf("%s read %d: %+v", scope, i, got)
					return
				}
			}
		}(tc.scope, tc.rows, tc.want)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if rows, err := d.MailAccounts(ctx); err != nil || len(rows) != 1 || rows[0].ID != "legacy" {
		t.Fatalf("concurrent scoped writes touched legacy rows: %+v %v", rows, err)
	}
}

func TestMailScopedSecretsResealAndBackup(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	old, next := mustKey(t), mustKey(t)
	const scopeA, scopeB = "mail@1000001", "mail@2000002"
	rowsA := []MailAccountRow{{
		ID: "a", Email: "a@example.com", Data: []byte(`{"id":"a","email":"a@example.com"}`),
		PasswordEnc: mustSeal(t, old, "pw-a"), OAuthEnc: mustSeal(t, old, "oauth-a"),
	}}
	rowsB := []MailAccountRow{{
		ID: "b", Email: "b@example.com", Data: []byte(`{"id":"b","email":"b@example.com"}`),
		PasswordEnc: mustSeal(t, old, "pw-b"),
	}}
	if err := d.ReplaceMailAccountsScoped(ctx, scopeA, rowsA); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceMailAccountsScoped(ctx, scopeB, rowsB); err != nil {
		t.Fatal(err)
	}
	if err := d.PutMailClientSettingScoped(ctx, scopeA, mustSeal(t, old, "client-a")); err != nil {
		t.Fatal(err)
	}

	rep, err := d.ResealSecrets(ctx, reseal(next, old), "", &SealingKey{
		Fingerprint: secretkey.Fingerprint(next), Previous: secretkey.Fingerprint(old),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Resealed != 4 || rep.Kept != 0 || len(rep.Unreadable) != 0 {
		t.Fatalf("reseal report %+v", rep)
	}
	assertOpen := func(sealed, want string) {
		t.Helper()
		plain, err := secretkey.OpenWith(next, sealed)
		if err != nil || plain != want {
			t.Fatalf("open with next key: %q %v, want %q", plain, err, want)
		}
		if _, err := secretkey.OpenWith(old, sealed); err == nil {
			t.Fatal("ciphertext still opens with the old key")
		}
	}
	gotA, err := d.MailAccountsScoped(ctx, scopeA)
	if err != nil || len(gotA) != 1 {
		t.Fatalf("A rows: %+v %v", gotA, err)
	}
	assertOpen(gotA[0].PasswordEnc, "pw-a")
	assertOpen(gotA[0].OAuthEnc, "oauth-a")
	gotB, err := d.MailAccountsScoped(ctx, scopeB)
	if err != nil || len(gotB) != 1 {
		t.Fatalf("B rows: %+v %v", gotB, err)
	}
	assertOpen(gotB[0].PasswordEnc, "pw-b")
	found, clientEnc, err := d.MailClientSettingScoped(ctx, scopeA)
	if err != nil || !found {
		t.Fatalf("client setting: found=%v err=%v", found, err)
	}
	assertOpen(clientEnc, "client-a")

	values, err := d.SealedValues(ctx)
	if err != nil || len(values) != 4 {
		t.Fatalf("SealedValues: %d values, %v", len(values), err)
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	backup, err := BackupSealedValues(ctx, conn.Conn())
	if err != nil || len(backup) != 4 {
		t.Fatalf("BackupSealedValues: %d values, %v", len(backup), err)
	}
	for _, value := range backup {
		if _, err := secretkey.OpenWith(next, value.Sealed); err != nil {
			t.Fatalf("backup value did not rotate: %v", err)
		}
	}
}

func TestMailScopedReinstallIsolationAndLegacyReadback(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	installed := time.Date(2026, 12, 23, 1, 2, 3, 456789000, time.UTC)
	first := ExtensionInstallationScope("mail", installed)
	second := ExtensionInstallationScope("mail", installed.Add(time.Microsecond))
	if want := "mail@" + strconv.FormatInt(installed.UnixMicro(), 10); first != want {
		t.Fatalf("scope %q, want %q", first, want)
	}
	if first == second {
		t.Fatal("a new InstalledAt did not produce a new scope")
	}
	legacy := testMailRow(t, "same-id", "same@example.com", "legacy-secret", "")
	if err := d.ReplaceMailAccounts(ctx, []MailAccountRow{legacy}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceMailAccountsScoped(ctx, first, []MailAccountRow{
		testMailRow(t, "same-id", "same@example.com", "first-install-secret", ""),
	}); err != nil {
		t.Fatal(err)
	}

	// Reinstalling with a new InstalledAt starts empty and cannot read the previous scope's ciphertext.
	if rows, err := d.MailAccountsScoped(ctx, second); err != nil || len(rows) != 0 {
		t.Fatalf("reinstall inherited rows: %+v %v", rows, err)
	}
	if err := d.ReplaceMailAccountsScoped(ctx, second, nil); err != nil {
		t.Fatal(err)
	}
	if rows, err := d.MailAccountsScoped(ctx, first); err != nil || len(rows) != 1 || rows[0].PasswordEnc != "first-install-secret" {
		t.Fatalf("reinstall's empty replacement touched the previous install: %+v %v", rows, err)
	}

	// An older manager still reads and writes the unchanged global table, even with identical IDs and emails in
	// scoped tables.
	legacy.PasswordEnc = "legacy-written-by-old-version"
	if err := d.ReplaceMailAccounts(ctx, []MailAccountRow{legacy}); err != nil {
		t.Fatal(err)
	}
	got, err := d.MailAccounts(ctx)
	if err != nil || len(got) != 1 || got[0].PasswordEnc != "legacy-written-by-old-version" {
		t.Fatalf("legacy readback: %+v %v", got, err)
	}
	if rows, err := d.MailAccountsScoped(ctx, first); err != nil || len(rows) != 1 || rows[0].PasswordEnc != "first-install-secret" {
		t.Fatalf("legacy write touched scoped rows: %+v %v", rows, err)
	}
}

const purgeMailID = "mail"

func seedMailPurgeScope(t *testing.T, d *DB, scope, secret string) {
	t.Helper()
	if err := d.ReplaceMailAccountsScoped(t.Context(), scope, []MailAccountRow{
		testMailRow(t, "same-id", "same@example.com", secret, ""),
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutMailClientSettingScoped(t.Context(), scope, "client-"+secret); err != nil {
		t.Fatal(err)
	}
}

func requireMailPurgeScope(t *testing.T, d *DB, scope, secret string, want bool) {
	t.Helper()
	rows, err := d.MailAccountsScoped(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	found, enc, err := d.MailClientSettingScoped(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if !want {
		if len(rows) != 0 || found {
			t.Fatalf("scope %q survived purge: %+v setting=%v %q", scope, rows, found, enc)
		}
		return
	}
	if len(rows) != 1 || rows[0].PasswordEnc != secret || !found || enc != "client-"+secret {
		t.Fatalf("scope %q was damaged: rows=%+v setting=%v %q err=%v", scope, rows, found, enc, err)
	}
}

func seedLegacyMailPurgeRow(t *testing.T, d *DB) {
	t.Helper()
	if err := d.ReplaceMailAccounts(t.Context(), []MailAccountRow{
		testMailRow(t, "legacy-id", "legacy@example.com", "legacy-global-secret", ""),
	}); err != nil {
		t.Fatal(err)
	}
}

func requireLegacyMailPurgeRow(t *testing.T, d *DB) {
	t.Helper()
	rows, err := d.MailAccounts(t.Context())
	if err != nil || len(rows) != 1 || rows[0].PasswordEnc != "legacy-global-secret" {
		t.Fatalf("legacy global table changed: %+v %v", rows, err)
	}
}

func TestMailScopedPurgeFollowsUninstallDataChoice(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	at := time.Date(2026, 12, 23, 3, 4, 5, 0, time.UTC)
	row, _ := StorageFixtureAt(t, d, purgeMailID, at)
	scope := ExtensionInstallationScope(purgeMailID, at)
	otherGeneration := ExtensionInstallationScope(purgeMailID, at.Add(time.Hour))
	otherInstallation := ExtensionInstallationScope("mail-other", at)
	for item, secret := range map[string]string{
		scope:             "live-secret",
		otherGeneration:   "other-generation-secret",
		otherInstallation: "other-installation-secret",
	} {
		seedMailPurgeScope(t, d, item, secret)
	}
	seedLegacyMailPurgeRow(t, d)

	// keep_data=1 retains both the registry row and the scoped credentials.
	if err := d.DeleteExtensionRecordRetainingData(ctx, row, true); err != nil {
		t.Fatal(err)
	}
	requireMailPurgeScope(t, d, scope, "live-secret", true)

	// Explicitly purge the settings generation (no business space in this fixture).
	purged, err := d.PurgeRetainedSpace(ctx, extension.StorageScope{PublicID: purgeMailID, Owner: true, InstalledAt: at}, "settings", func(string) error { return nil })
	if err != nil || !purged {
		t.Fatalf("settings purge: %v %v", purged, err)
	}
	requireMailPurgeScope(t, d, scope, "live-secret", false)
	requireMailPurgeScope(t, d, otherGeneration, "other-generation-secret", true)
	requireMailPurgeScope(t, d, otherInstallation, "other-installation-secret", true)
	requireLegacyMailPurgeRow(t, d)
}

func TestMailScopedRowsDeletedByUninstallWithoutData(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	at := time.Date(2026, 12, 23, 4, 5, 6, 0, time.UTC)
	row, _ := StorageFixtureAt(t, d, purgeMailID, at)
	scope := ExtensionInstallationScope(purgeMailID, at)
	otherGeneration := ExtensionInstallationScope(purgeMailID, at.Add(time.Hour))
	otherInstallation := ExtensionInstallationScope("mail-other", at)
	seedMailPurgeScope(t, d, scope, "live-secret")
	seedMailPurgeScope(t, d, otherGeneration, "retained-secret")
	seedMailPurgeScope(t, d, otherInstallation, "other-installation-secret")
	seedLegacyMailPurgeRow(t, d)

	if err := d.DeleteExtensionRecordRetainingData(ctx, row, false); err != nil {
		t.Fatal(err)
	}
	requireMailPurgeScope(t, d, scope, "live-secret", false)
	// Explicit no-retention uninstall erases every generation under this stable storage key, even when reinstall
	// consumed the metadata that once identified an older generation.
	requireMailPurgeScope(t, d, otherGeneration, "retained-secret", false)
	requireMailPurgeScope(t, d, otherInstallation, "other-installation-secret", true)
	requireLegacyMailPurgeRow(t, d)
}

func TestMailScopedPurgeSingleGenerationAndFullRetention(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	firstAt := time.Date(2026, 12, 23, 5, 6, 7, 0, time.UTC)
	first, firstScope := StorageFixtureAt(t, d, purgeMailID, firstAt)
	if _, err := d.ExtensionStorage(ctx, firstScope, fixtureInitial(), fixtureStorageUpdate("first")); err != nil {
		t.Fatal(err)
	}
	firstMailScope := ExtensionInstallationScope(purgeMailID, firstAt)
	seedMailPurgeScope(t, d, firstMailScope, "first-secret")
	if err := d.DeleteExtensionRecordRetainingData(ctx, first, true); err != nil {
		t.Fatal(err)
	}

	secondAt := firstAt.Add(time.Hour)
	second, secondScope := StorageFixtureAt(t, d, purgeMailID, secondAt)
	if _, err := d.ExtensionStorage(ctx, secondScope, fixtureInitial(), fixtureStorageUpdate("second")); err != nil {
		t.Fatal(err)
	}
	secondMailScope := ExtensionInstallationScope(purgeMailID, secondAt)
	seedMailPurgeScope(t, d, secondMailScope, "second-secret")
	if err := d.DeleteExtensionRecordRetainingData(ctx, second, true); err != nil {
		t.Fatal(err)
	}
	otherInstallation := ExtensionInstallationScope("mail-other", firstAt)
	seedMailPurgeScope(t, d, otherInstallation, "other-installation-secret")
	seedLegacyMailPurgeRow(t, d)

	target := extension.StorageScope{PublicID: purgeMailID, Owner: true}
	retained, err := d.RetainedExtensionStorage(ctx, target)
	if err != nil || len(retained) < 2 {
		t.Fatalf("retained generations: %+v %v", retained, err)
	}
	var firstSource string
	for _, item := range retained {
		if item.Generation.UnixMicro() == firstAt.UnixMicro() && item.ID != "settings" {
			firstSource = item.ID
		}
	}
	if firstSource == "" {
		t.Fatalf("first retained space missing: %+v", retained)
	}
	purged, err := d.PurgeRetainedSpace(ctx, extension.StorageScope{PublicID: purgeMailID, Owner: true, InstalledAt: firstAt}, firstSource, func(string) error { return nil })
	if err != nil || !purged {
		t.Fatalf("single-generation purge: %v %v", purged, err)
	}
	requireMailPurgeScope(t, d, firstMailScope, "first-secret", false)
	requireMailPurgeScope(t, d, secondMailScope, "second-secret", true)

	purged, err = d.PurgeExtensionRetention(ctx, purgeMailID, nil, func(string) error { return nil })
	if err != nil || !purged {
		t.Fatalf("full retention purge: %v %v", purged, err)
	}
	requireMailPurgeScope(t, d, secondMailScope, "second-secret", false)
	requireMailPurgeScope(t, d, otherInstallation, "other-installation-secret", true)
	requireLegacyMailPurgeRow(t, d)
}

// Mail normally has no generic storage space row. A compatible reinstall consumes the retained-settings row that
// identified G1, so a later keep_data=0 uninstall must purge every generation under the stable storage key rather
// than reconstruct timestamps from metadata that no longer exists.
func TestMailScopedPurgeAfterReinstallConsumesRetainedGeneration(t *testing.T) {
	ctx := t.Context()
	d := newScopedMailDB(t)
	g1At := time.Date(2026, 12, 23, 8, 9, 10, 0, time.UTC)
	g1, _ := StorageFixtureAt(t, d, purgeMailID, g1At)
	g1Scope := ExtensionInstallationScope(purgeMailID, g1At)
	seedMailPurgeScope(t, d, g1Scope, "g1-secret")

	spaces := func() int {
		t.Helper()
		var count int
		if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM extension_storage_spaces WHERE extension_key=$1`, purgeMailID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if n := spaces(); n != 0 {
		t.Fatalf("Mail fixture unexpectedly has %d storage spaces", n)
	}

	if err := d.DeleteExtensionRecordRetainingData(ctx, g1, true); err != nil {
		t.Fatal(err)
	}
	requireMailPurgeScope(t, d, g1Scope, "g1-secret", true)
	if exists, err := d.RetainedSlotExists(ctx, purgeMailID); err != nil || !exists {
		t.Fatalf("G1 retention was not recorded: exists=%v err=%v", exists, err)
	}

	g2At := g1At.Add(time.Hour)
	g2, _ := StorageFixtureAt(t, d, purgeMailID, g2At)
	if exists, err := d.RetainedSlotExists(ctx, purgeMailID); err != nil || exists {
		t.Fatalf("compatible reinstall did not consume G1 retention: exists=%v err=%v", exists, err)
	}
	if n := spaces(); n != 0 {
		t.Fatalf("reinstall created storage spaces: %d", n)
	}
	g2Scope := ExtensionInstallationScope(purgeMailID, g2At)
	seedMailPurgeScope(t, d, g2Scope, "g2-secret")
	requireMailPurgeScope(t, d, g1Scope, "g1-secret", true)

	otherKeyScope := ExtensionInstallationScope("mail-other", g1At)
	dottedKeyScope := ExtensionInstallationScope("mail.old", g1At)
	seedMailPurgeScope(t, d, otherKeyScope, "other-key-secret")
	seedMailPurgeScope(t, d, dottedKeyScope, "dotted-key-secret")
	seedLegacyMailPurgeRow(t, d)

	if err := d.DeleteExtensionRecordRetainingData(ctx, g2, false); err != nil {
		t.Fatal(err)
	}
	requireMailPurgeScope(t, d, g1Scope, "g1-secret", false)
	requireMailPurgeScope(t, d, g2Scope, "g2-secret", false)
	requireMailPurgeScope(t, d, otherKeyScope, "other-key-secret", true)
	requireMailPurgeScope(t, d, dottedKeyScope, "dotted-key-secret", true)
	requireLegacyMailPurgeRow(t, d)
}
