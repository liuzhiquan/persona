package pushburst

import (
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// relatedTodoID maps only source forms with a defined meaning. A quiet supervisor's ask:<id> is a real to-do, but a
// model-controlled notify_user key (Asked=true) is not promoted from that prefix. todo:<id> is already a form every
// held-push client follows, so carrying it into todo_id preserves that destination's precedence over the session.
// RelatedTodoID maps a related key to its to-do id when its source form has a defined meaning.
func RelatedTodoID(key string, allowAsk bool) string {
	key = strings.TrimSpace(key)
	if strings.HasPrefix(key, "todo:") { // todo:<id>, the legacy todo:<id>@<round> and todo:<id>:<reason>
		return assistantwire.RelatedTodoID(key)
	}
	if allowAsk {
		if id, ok := strings.CutPrefix(key, "ask:"); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// relatedDestination is the legacy destination a held-push client follows when related_key is a to-do or an http(s)
// URL form. Opaque keys all have an empty destination and do not split the existing same-minute conclusion merge.
// RelatedDestination returns the legacy destination a held-push client follows for a to-do or HTTP(S) URL key.
func RelatedDestination(key string) string {
	key = strings.TrimSpace(key)
	if strings.HasPrefix(key, "todo:") { // todo:<id>, the legacy todo:<id>@<round> and todo:<id>:<reason>
		if id := assistantwire.RelatedTodoID(key); id != "" {
			return "todo:" + id
		}
	}
	for _, scheme := range []string{"https:", "http:"} {
		if len(key) > len(scheme) && strings.EqualFold(key[:len(scheme)], scheme) {
			// WHATWG URLs also accept special forms such as https:foo and https:/foo. Be conservative for merging:
			// an unusual or even invalid suffix may split a row, but can never give it another row's link.
			rest := key[len(scheme):]
			if rest[0] != '?' && rest[0] != '#' {
				return "url:" + key
			}
		}
	}
	return ""
}
