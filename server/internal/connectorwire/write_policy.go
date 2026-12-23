package connectorwire

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/nwverse/persona/server/internal/proto"
)

// WritePolicy is what a connector declares about one of its write actions (Manifest.WritePolicies,
// docs/extensions/connectors.md "Write policies"). It is a promise the owner sees at install, and the hub holds the
// connector to the parts it can check; it never lets a write through on its own.
type WritePolicy struct {
	// Action is the exact action name (no pattern).
	Action string `json:"action"`
	// Reversible: what the action does can be undone afterwards (it appends to a versioned ledger, say). Only a
	// reversible action may share one approval card across a batch of writes to the same resource.
	Reversible bool `json:"reversible,omitempty"`
	// ResourceArg is the top-level string argument naming what the action writes to (a rulebook's slug, a list's id).
	// A batch approval, and a ledger check, holds only for that one value.
	ResourceArg string `json:"resource_arg,omitempty"`
	// Ledger names a hub-guarded ledger that is the action's only effect: LedgerRulebook means the action only writes
	// or withdraws rules of the managed rulebook named by ResourceArg, through assistant.entries.write /
	// assistant.entries.withdraw, which the hub authorizes itself (the rulebook's writers). Requires Reversible and
	// ResourceArg.
	Ledger string `json:"ledger,omitempty"`
}

// LedgerRulebook is WritePolicy.Ledger for the managed rulebooks (docs/assistant/rulebooks.md).
const LedgerRulebook = "rulebook"

// writePolicyArg says whether s is a ResourceArg: a plain top-level field name, a lowercase letter then lowercase
// letters, digits or _, at most 64 bytes.
func writePolicyArg(s string) bool {
	if s == "" || len(s) > 64 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// sensitiveWriteWords are explicit credential/password words in an action's name: any one of them marks it.
// Ordinary words such as pin, login, or auth are excluded here so benign actions (pin_message) are not misclassified;
// token and key count only beside a write verb (credentialNouns), pin only beside a PIN code's word (pinCodeWords).
var sensitiveWriteWords = map[string]bool{
	"secret": true, "secrets": true, "credential": true, "credentials": true,
	"password": true, "passwords": true, "oauth": true, "otp": true,
}

// credentialNouns name a token or a key. One of them marks an action only together with a credentialWriteVerbs word
// (api_token_create, rotateApiKey, keys_revoke): reading one (list, get) does not, and neither does a whole word
// that only starts with one (keyboard, keyword, hotkey, tokenizer).
var credentialNouns = map[string]bool{
	"token": true, "tokens": true, "key": true, "keys": true, "apikey": true, "apikeys": true,
	"accesskey": true, "accesskeys": true, "privatekey": true, "privatekeys": true,
	"passkey": true, "passkeys": true, "keypair": true, "keypairs": true, "sshkey": true, "sshkeys": true,
}

// credentialWriteVerbs create, replace, set or remove what a credential noun names.
var credentialWriteVerbs = map[string]bool{
	"create": true, "add": true, "generate": true, "regenerate": true, "issue": true, "mint": true,
	"rotate": true, "roll": true, "renew": true, "replace": true, "change": true,
	"set": true, "update": true, "edit": true, "reset": true, "store": true, "save": true, "put": true, "upsert": true,
	"write": true, "import": true, "enable": true, "disable": true, "delete": true, "remove": true, "revoke": true,
	"invalidate": true, "destroy": true,
}

// pinCodeWords give "pin" the sense of a PIN code: with one of them in the name, pin marks it (pin_verify, verify_pin,
// change_pin_code). Alone or with any other word, pin is pinning (pin_message, toggle_pin, pin_set) and does not.
// They count for pin only: token_verify, a read, does not mark an action.
var pinCodeWords = map[string]bool{
	"verify": true, "reset": true, "change": true, "enter": true, "unlock": true, "code": true,
}

// notCredentialBefore and notCredentialAfter are the words that, right before or right after a credential noun, make
// it something else: a record's or a keyboard's key (doc_key, sort_key, cache_key, shortcut_key, key_result,
// key_stroke), a model's tokens (max_tokens, token_usage), a page cursor (page_token, next_token) or a design token.
// They only keep a noun from counting; a name with another credential noun or word is still marked.
var (
	notCredentialBefore = map[string]map[string]bool{
		"key": keyNotCredentialBefore, "keys": keyNotCredentialBefore,
		"token": tokenNotCredentialBefore, "tokens": tokenNotCredentialBefore,
	}
	notCredentialAfter = map[string]map[string]bool{
		"key": keyNotCredentialAfter, "keys": keyNotCredentialAfter,
		"token": tokenNotCredentialAfter, "tokens": tokenNotCredentialAfter,
	}
	keyNotCredentialBefore = map[string]bool{
		"doc": true, "file": true, "image": true, "object": true, "cache": true, "sort": true, "primary": true,
		"foreign": true, "partition": true, "translation": true, "i18n": true, "hot": true, "shortcut": true,
	}
	keyNotCredentialAfter = map[string]bool{
		"result": true, "results": true, "frame": true, "frames": true, "stroke": true, "strokes": true, "press": true,
	}
	tokenNotCredentialBefore = map[string]bool{"design": true, "page": true, "next": true, "cursor": true, "max": true}
	tokenNotCredentialAfter  = map[string]bool{"usage": true, "count": true, "budget": true, "limit": true}
)

// nameWords are the lowercase words of an action's name, split only at what is not a letter or a digit.
func nameWords(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// ActionWords are the lowercase words of an action's name, in order: it is split at underscores, hyphens, dots,
// spaces and lower-to-upper case changes ("sendMessage", "messages_send", "APITokenCreate" is api, token, create).
func ActionWords(name string) []string {
	return actionWords(name, false)
}

func actionWords(name string, splitAfterDigit bool) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && len(cur) > 0 && (unicode.IsLower(cur[len(cur)-1]) ||
			i+1 < len(rs) && unicode.IsLower(rs[i+1]) &&
				(unicode.IsUpper(cur[len(cur)-1]) || splitAfterDigit && unicode.IsDigit(cur[len(cur)-1]))):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return words
}

// KeptVerb says whether any word of an action's name is a verb whose writes the owner keeps for themselves
// (proto.ConnectorVerbDecisionClass: sending as them, money, irreversible changes such as delete). Such an action
// never shares a card nor skips one.
func KeptVerb(name string) bool {
	for _, w := range nameWords(name) {
		if proto.ConnectorVerbDecisionClass(w).Valid() {
			return true
		}
	}
	return false
}

// SensitiveWriteName says whether an action's name marks it as touching credentials: a sensitiveWriteWords word, a
// credential noun (a token or a key, credentialNouns) together with a word that creates, replaces, sets or removes it
// (credentialWriteVerbs), or pin together with a PIN code's word (pinCodeWords). Every place that keeps such an
// action for the owner asks this one function: a write policy, a batch approval, "always allow", the extension
// manifest, the node's fold grants and the autonomous gate. The hub's verb classes (send, pay, delete…) are checked
// by the caller, which knows them.
func SensitiveWriteName(name string) bool {
	for _, w := range nameWords(name) {
		if sensitiveWriteWords[w] {
			return true
		}
	}
	// Preserve the standard split's matches before checking digit boundaries such as OAuth2Token.
	return isSensitiveWrite(ActionWords(name)) ||
		strings.ContainsFunc(name, unicode.IsDigit) && isSensitiveWrite(actionWords(name, true))
}

func isSensitiveWrite(words []string) bool {
	noun, verb, pin, pinCode := false, false, false, false
	for i, w := range words {
		if sensitiveWriteWords[w] {
			return true
		}
		verb = verb || credentialWriteVerbs[w]
		pin = pin || w == "pin"
		pinCode = pinCode || pinCodeWords[w]
		if credentialNouns[w] {
			before, after := notCredentialBefore[w], notCredentialAfter[w]
			if !(i > 0 && before[words[i-1]] || i+1 < len(words) && after[words[i+1]]) {
				noun = true
			}
		}
	}
	return noun && verb || pin && pinCode
}

// CheckWritePolicies holds a connector's write policies to their shape: each names an exact action of connector id
// (id_…, no pattern) once, a valid resource argument, a known ledger with what it needs, and no action whose name
// marks it as touching credentials. outwardVerb reports a verb class the hub keeps for the owner (sending, paying,
// irreversible): a policy for such an action is refused too.
func CheckWritePolicies(id string, policies []WritePolicy, outwardVerb func(action string) bool) error {
	seen := map[string]bool{}
	for i, p := range policies {
		where := fmt.Sprintf("write_policies[%d]", i)
		if p.Action == "" || strings.ContainsAny(p.Action, "*?[\\] \t\n") || !strings.HasPrefix(p.Action, id+"_") || len(p.Action) == len(id)+1 {
			return fmt.Errorf("%s: action %q must be one exact action of connector %s (%s_…)", where, p.Action, id, id)
		}
		if seen[p.Action] {
			return fmt.Errorf("%s: action %q is listed more than once", where, p.Action)
		}
		seen[p.Action] = true
		if p.ResourceArg != "" && !writePolicyArg(p.ResourceArg) {
			return fmt.Errorf("%s: resource_arg %q must be a top-level field name (lowercase letters, digits, _)", where, p.ResourceArg)
		}
		switch p.Ledger {
		case "":
		case LedgerRulebook:
			if !p.Reversible || p.ResourceArg == "" {
				return fmt.Errorf("%s: ledger %q needs reversible and resource_arg", where, p.Ledger)
			}
		default:
			return fmt.Errorf("%s: ledger %q is not known (only %q)", where, p.Ledger, LedgerRulebook)
		}
		if SensitiveWriteName(p.Action) || outwardVerb != nil && outwardVerb(p.Action) {
			return fmt.Errorf("%s: %s sends, pays, deletes or touches credentials: it is always confirmed and takes no write policy", where, p.Action)
		}
	}
	return nil
}
