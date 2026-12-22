package connector

import "github.com/nwverse/persona/server/internal/connectorwire"

// writeVerbs are words in a tool's name that say it changes something. A subscription calls its tool again and again
// with nobody watching, so a declared read-only tool is still refused when its name says otherwise (deny only: no
// word ever admits a tool). Words that are as often nouns of reads ("post", "schedule", "label", "tag", "run", "call",
// "request", "book", "export") are left out; the rest are refused even when a read happens to use them.
var writeVerbs = map[string]bool{
	"accept": true, "add": true, "append": true, "apply": true, "approve": true, "archive": true, "assign": true,
	"attach": true, "block": true, "buy": true, "cancel": true, "charge": true, "clear": true, "close": true,
	"comment": true, "confirm": true, "create": true, "decline": true, "delete": true, "deploy": true, "destroy": true,
	"detach": true, "disable": true, "dismiss": true, "drop": true, "edit": true, "empty": true, "enable": true,
	"erase": true, "execute": true, "flag": true, "follow": true, "forward": true, "grant": true, "insert": true,
	"invite": true, "invoke": true, "kill": true, "like": true, "lock": true, "mark": true, "merge": true,
	"modify": true, "move": true, "mute": true, "order": true, "patch": true, "pay": true, "pin": true, "place": true,
	"publish": true, "purchase": true, "purge": true, "put": true, "react": true, "refund": true, "reject": true,
	"remove": true, "rename": true, "reopen": true, "reply": true, "reserve": true, "reset": true, "restart": true,
	"restore": true, "revoke": true, "save": true, "sell": true, "send": true, "set": true, "share": true,
	"sign": true, "snooze": true, "star": true, "start": true, "stop": true, "submit": true, "subscribe": true,
	"trade": true, "transfer": true, "trash": true, "trigger": true, "unarchive": true, "unblock": true,
	"unfollow": true, "unlock": true, "unmute": true, "unpin": true, "unstar": true, "unsubscribe": true,
	"update": true, "upload": true, "upsert": true, "withdraw": true, "write": true,
}

// WriteVerb is the first word of a tool's name that says it changes something, "" when none does. The name is split
// at underscores, hyphens, dots, spaces and lower-to-upper case changes ("sendMessage", "messages_send").
func WriteVerb(name string) string {
	for _, w := range nameWords(name) {
		if writeVerbs[w] {
			return w
		}
	}
	return ""
}

// nameWords are the words of a tool's name, split the way the credential check splits it (connectorwire.ActionWords).
func nameWords(name string) []string { return connectorwire.ActionWords(name) }
