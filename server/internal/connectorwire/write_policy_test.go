package connectorwire

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestSensitiveWriteName pins which action names keep a card every time: creating, rotating, setting or deleting a
// token or a key, entering or changing a PIN, and the explicit credential words; and which do not: reading a token or a
// key, a key or a token that names something else, and pinning.
func TestSensitiveWriteName(t *testing.T) {
	sensitive := []string{
		// A token or a key with a word that creates, replaces, sets or removes it.
		"api_token_create", "club_token_rotate", "example_token_set", "ex_token_update", "ex_tokens_revoke",
		"ex_api_key_regenerate", "ex_keys_delete", "ex_key_create", "ex_ssh_key_add", "ex_deploy_key_remove",
		"example_token_write", "example_key_write",
		"ex_access_token_reset", "ex_passkey_remove", "ex_apikey_issue", "ex_key_disable", "rotate_signing_key",
		// The same split at case changes.
		"createApiToken", "rotateApiKey", "APITokenCreate", "ex_deleteAccessKey",
		// A PIN code: pin with verify, reset, change, enter, unlock or code.
		"pin_verify", "verify_pin", "change_pin_code", "ex_pin_reset", "ex_enter_pin", "ex_unlock_pin", "ex_pin_code_get",
		// The explicit credential words, alone and split at case changes.
		"set_password", "store_secret", "oauth_login", "otp_check", "mail_set_password", "ex_secret_list",
		"ex_setPassword", "ex_storeSecret",
		// A non-credential neighbour of one noun does not hide another credential noun.
		"ex_doc_key_api_token_set",
		// The standard split matches s3object, key, set. A digit split would put object before key.
		"s3ObjectKeySet",
	}
	plain := []string{
		// Reading a token or a key.
		"ex_token_list", "ex_api_key_get", "ex_keys_list", "ex_token_verify",
		// A whole word that only starts with key or token.
		"ex_keyboard_layout_set", "ex_keyword_add", "ex_hotkey_update", "ex_tokenizer_update", "ex_keychain_status",
		// A key that names a record's field or a keyboard key, and tokens that are a model's or a page cursor.
		"update_doc_key", "ex_key_result_update", "ex_key_results_add", "ex_sort_key_set", "ex_cache_key_delete",
		"ex_shortcut_key_set", "ex_hot_key_change", "ex_file_key_update", "ex_key_stroke_add",
		"report_token_usage", "ex_token_budget_set", "ex_max_tokens_set", "ex_page_token_reset", "ex_design_token_update",
		// Pinning, and pin with any other word.
		"pin_message", "toggle_pin", "memos_toggle_pin", "pin_set", "unpin", "ex_pin_add", "ex_unpin",
		"ex_pins_reorder",
		// Tools in this repository whose names hold a key but nothing that writes it.
		"personaadb_key", "task_start_keys",
		// Other words that are not credentials on their own.
		"ex_login_start", "ex_auth_status", "ex_note_add", "",
	}
	for _, name := range sensitive {
		if !SensitiveWriteName(name) {
			t.Errorf("SensitiveWriteName(%q) = false, want true", name)
		}
	}
	for _, name := range plain {
		if SensitiveWriteName(name) {
			t.Errorf("SensitiveWriteName(%q) = true, want false", name)
		}
	}
}

func TestActionWords(t *testing.T) {
	for name, want := range map[string][]string{
		"api_token_create": {"api", "token", "create"},
		"APITokenCreate":   {"api", "token", "create"},
		"rotateApiKey":     {"rotate", "api", "key"},
		"lark.doc-update":  {"lark", "doc", "update"},
		"sendMessage2fa":   {"send", "message2fa"},
		"":                 nil,
	} {
		if got := ActionWords(name); !slices.Equal(got, want) {
			t.Errorf("ActionWords(%q) = %q, want %q", name, got, want)
		}
	}
}

// credentialNames is testdata/credential_names.json: the action names each exit of the credential-name rule is tested
// with, in its own package (write policies here; connector, nodekit and autonomy load the same file).
type credentialNames struct {
	Sensitive []string `json:"sensitive"`
	Plain     []string `json:"plain"`
}

func loadCredentialNames(t *testing.T) credentialNames {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "credential_names.json"))
	if err != nil {
		t.Fatal(err)
	}
	var names credentialNames
	if err := json.Unmarshal(raw, &names); err != nil || len(names.Sensitive) == 0 || len(names.Plain) == 0 {
		t.Fatalf("testdata/credential_names.json: %v (%d sensitive, %d plain)", err, len(names.Sensitive), len(names.Plain))
	}
	return names
}

// TestCredentialNamesAtWritePolicies runs the shared table through SensitiveWriteName and CheckWritePolicies: a policy
// for a sensitive name is refused, one for a plain name is not.
func TestCredentialNamesAtWritePolicies(t *testing.T) {
	names := loadCredentialNames(t)
	for _, n := range names.Sensitive {
		if !SensitiveWriteName(n) {
			t.Errorf("SensitiveWriteName(%q) = false, want true", n)
		}
		if err := CheckWritePolicies("ex", []WritePolicy{{Action: "ex_" + n}}, nil); err == nil {
			t.Errorf("CheckWritePolicies accepted a policy for ex_%s", n)
		}
	}
	for _, n := range names.Plain {
		if SensitiveWriteName(n) {
			t.Errorf("SensitiveWriteName(%q) = true, want false", n)
		}
		if err := CheckWritePolicies("ex", []WritePolicy{{Action: "ex_" + n}}, nil); err != nil {
			t.Errorf("CheckWritePolicies refused a policy for ex_%s: %v", n, err)
		}
	}
}
