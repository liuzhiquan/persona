package db

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/mailwire"
)

// Installation-scoped Mail state for fresh marketplace packages. The scope is always computed by the host from the
// installed package's stable storage key and its InstalledAt microseconds; a request from the extension never names
// it. Unlike mail_accounts, these rows are never shared by two installations and an empty replacement only clears
// the named scope.

func checkMailInstallationScope(scope string) error {
	if scope == "" {
		return errors.New("mail: empty installation scope")
	}
	return nil
}

// deleteMailScopedScopes removes exactly the named installations from both scoped tables. It runs in the same
// transaction as the owner-requested uninstall or retention delete and never touches the legacy global table.
func deleteMailScopedScopes(ctx context.Context, tx pgx.Tx, scopes []string) error {
	unique := make([]string, 0, len(scopes))
	seen := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		if scope == "" || seen[scope] {
			continue
		}
		seen[scope] = true
		unique = append(unique, scope)
	}
	if len(unique) == 0 {
		return nil
	}
	for _, query := range []string{
		`DELETE FROM mail_accounts_scoped WHERE installation_scope = ANY($1)`,
		`DELETE FROM mail_client_settings_scoped WHERE installation_scope = ANY($1)`,
	} {
		if _, err := tx.Exec(ctx, query, unique); err != nil {
			return err
		}
	}
	return nil
}

// deleteMailScopedStorageKeys removes every retained generation of the named stable storage keys. The prefix is
// matched on the exact key followed by the scope separator, so another key sharing a textual prefix is untouched.
func deleteMailScopedStorageKeys(ctx context.Context, tx pgx.Tx, keys []string) error {
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		for _, query := range []string{
			`DELETE FROM mail_accounts_scoped WHERE left(installation_scope, length($1) + 1) = $1 || '@'`,
			`DELETE FROM mail_client_settings_scoped WHERE left(installation_scope, length($1) + 1) = $1 || '@'`,
		} {
			if _, err := tx.Exec(ctx, query, key); err != nil {
				return err
			}
		}
	}
	return nil
}

// mailUninstallScopes reconstructs the scopes whose retention rows this uninstall removes. Active spaces use their
// own installed_at; retained spaces and settings retain the original installation time. Rows from older managers
// without that timestamp cannot identify a scoped installation and are left alone.
func mailUninstallScopes(ctx context.Context, tx pgx.Tx, row extension.Record) ([]string, error) {
	scopes := []string{ExtensionInstallationScope(row.StorageKey(), row.InstalledAt)}
	rows, err := tx.Query(ctx, `SELECT installed_at, retained_installed_at FROM extension_storage_spaces
		WHERE plugin=$1 OR retained AND extension_key=$2`, row.StorageKey(), row.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var installed, retained *time.Time
		if err := rows.Scan(&installed, &retained); err != nil {
			rows.Close()
			return nil, err
		}
		switch {
		case installed != nil:
			scopes = append(scopes, ExtensionInstallationScope(row.StorageKey(), *installed))
		case retained != nil:
			scopes = append(scopes, ExtensionInstallationScope(row.StorageKey(), *retained))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	settings, err := tx.Query(ctx, `SELECT installed_at FROM extension_retained_settings
		WHERE storage_id=$1 AND extension_key=$2`, row.StorageKey(), row.ID)
	if err != nil {
		return nil, err
	}
	for settings.Next() {
		var installed time.Time
		if err := settings.Scan(&installed); err != nil {
			settings.Close()
			return nil, err
		}
		scopes = append(scopes, ExtensionInstallationScope(row.StorageKey(), installed))
	}
	settings.Close()
	return scopes, settings.Err()
}

// MailAccountsScoped returns one installation's accounts, never another scope's or the legacy global rows.
func (d *DB) MailAccountsScoped(ctx context.Context, scope string) ([]MailAccountRow, error) {
	if err := checkMailInstallationScope(scope); err != nil {
		return nil, err
	}
	rows, err := d.pool.Query(ctx, `SELECT id, email, data, password_enc, oauth_enc
		FROM mail_accounts_scoped WHERE installation_scope = $1 ORDER BY created_at, id`, scope)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (MailAccountRow, error) {
		var m MailAccountRow
		var data []byte
		err := r.Scan(&m.ID, &m.Email, &data, &m.PasswordEnc, &m.OAuthEnc)
		m.Data = data
		return m, err
	})
}

// ReplaceMailAccountsScoped makes exactly this installation's rows equal to rows. Every statement names the scope,
// so an empty set cannot delete another installation's accounts or the legacy table.
func (d *DB) ReplaceMailAccountsScoped(ctx context.Context, scope string, rows []MailAccountRow) error {
	if err := checkMailInstallationScope(scope); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
			if _, err := tx.Exec(ctx, `INSERT INTO mail_accounts_scoped
				(installation_scope, id, email, data, password_enc, oauth_enc)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (installation_scope, id) DO UPDATE SET
					email = EXCLUDED.email, data = EXCLUDED.data, password_enc = EXCLUDED.password_enc,
					oauth_enc = EXCLUDED.oauth_enc, updated_at = now()`,
				scope, r.ID, r.Email, []byte(r.Data), r.PasswordEnc, r.OAuthEnc); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM mail_accounts_scoped
			WHERE installation_scope = $1 AND NOT (id = ANY($2))`, scope, ids)
		return err
	})
}

// MailClientSettingScoped returns one installation's Microsoft client ciphertext. found reports whether the setting
// row exists even when its enc value is empty, matching the global settings row's semantics.
func (d *DB) MailClientSettingScoped(ctx context.Context, scope string) (found bool, enc string, err error) {
	if err := checkMailInstallationScope(scope); err != nil {
		return false, "", err
	}
	err = d.pool.QueryRow(ctx, `SELECT enc FROM mail_client_settings_scoped WHERE installation_scope = $1`, scope).Scan(&enc)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, enc, nil
}

// PutMailClientSettingScoped writes only this installation's Microsoft client ciphertext.
func (d *DB) PutMailClientSettingScoped(ctx context.Context, scope, enc string) error {
	if err := checkMailInstallationScope(scope); err != nil {
		return err
	}
	_, err := d.pool.Exec(ctx, `INSERT INTO mail_client_settings_scoped (installation_scope, enc)
		VALUES ($1, $2)
		ON CONFLICT (installation_scope) DO UPDATE SET enc = EXCLUDED.enc, updated_at = now()`, scope, enc)
	return err
}

// ForInstallation returns the existing Mail store surface bound to one host-derived installation scope. Passing it
// to mailhost.StoreCall keeps the account and Microsoft setting methods unchanged while every query stays scoped.
func (d *DB) ForInstallation(scope string) (mailwire.Store, error) {
	if err := checkMailInstallationScope(scope); err != nil {
		return nil, err
	}
	return &mailInstallationStore{db: d, scope: scope}, nil
}

type mailInstallationStore struct {
	db    *DB
	scope string
}

var _ mailwire.Store = (*mailInstallationStore)(nil)

func (s *mailInstallationStore) MailAccounts(ctx context.Context) ([]mailwire.AccountRow, error) {
	return s.db.MailAccountsScoped(ctx, s.scope)
}

func (s *mailInstallationStore) ReplaceMailAccounts(ctx context.Context, rows []mailwire.AccountRow) error {
	return s.db.ReplaceMailAccountsScoped(ctx, s.scope, rows)
}

func (s *mailInstallationStore) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key != mailwire.MicrosoftClientSetting {
		return false, errors.New("unknown mail setting")
	}
	found, enc, err := s.db.MailClientSettingScoped(ctx, s.scope)
	if err != nil || !found {
		return false, err
	}
	raw, err := json.Marshal(struct {
		Enc string `json:"enc"`
	}{Enc: enc})
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return false, err
	}
	return true, nil
}

func (s *mailInstallationStore) PutSetting(ctx context.Context, key string, v any) error {
	if key != mailwire.MicrosoftClientSetting {
		return errors.New("unknown mail setting")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var setting struct {
		Enc string `json:"enc"`
	}
	if err := json.Unmarshal(raw, &setting); err != nil {
		return err
	}
	return s.db.PutMailClientSettingScoped(ctx, s.scope, setting.Enc)
}
