package botcard

import (
	"fmt"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// readCommandNames are the names "/read" goes by (#11803): the English one and its Chinese alias, matched whatever
// their case.
var readCommandNames = []string{"read", "读群"} // i18n-ignore: the command's own names

// ReadCommand is the line after "/read" (or "/读群", or either with the full-width "／") when text starts with it as a
// word of its own ("/read what broke", "/read", but not "/reader"); ok is false for any other text. The hub reads it
// to take the owner's "@bot /read …" from a group (docs/extensions/bots.md "Reading a group with /read"), and the
// assistant again before it acts on one.
func ReadCommand(text string) (rest string, ok bool) {
	r := []rune(strings.TrimSpace(text))
	if len(r) < 2 || r[0] != '/' && r[0] != '／' { // i18n-ignore: the full-width slash
		return "", false
	}
	r = r[1:]
	for _, name := range readCommandNames {
		n := []rune(name)
		if len(r) < len(n) || !strings.EqualFold(string(r[:len(n)]), name) {
			continue
		}
		if len(r) > len(n) && !unicode.IsSpace(r[len(n)]) {
			continue
		}
		return strings.TrimSpace(string(r[len(n):])), true
	}
	return "", false
}

func CommandHelp(l i18n.Lang, f assistantwire.FeishuFeatures) string {
	var b strings.Builder
	b.WriteString(i18n.T(l, "assistant-feishu_cards.help_intro"))
	if f.Main {
		b.WriteString(i18n.T(l, "assistant-feishu_cards.help_main"))
		b.WriteString(i18n.T(l, "assistant-feishu_cards.help_models"))
	}
	if f.Agents {
		b.WriteString(i18n.T(l, "assistant-feishu_cards.help_agents"))
	}
	b.WriteString(i18n.T(l, "assistant-feishu_cards.help_tasks"))
	if f.Workbench {
		b.WriteString(i18n.T(l, "assistant-feishu_cards.help_workbench"))
	}
	b.WriteString(i18n.T(l, "assistant-feishu_cards.help_always"))
	return b.String()
}

// ParseCommand splits a bot message into its /command, lower-cased, and the rest. Any white space ends the command
// (a line break, a tab, a full-width space), a full-width slash starts one like "/", and the rest keeps its own line
// breaks with only the white space around it trimmed. ok is false when the message does not start with a slash.
func ParseCommand(text string) (cmd, rest string, ok bool) {
	t := strings.TrimLeftFunc(text, unicode.IsSpace)
	if after, found := strings.CutPrefix(t, "／"); found { // i18n-ignore: a command prefix supplied by the user
		t = "/" + after
	}
	if !strings.HasPrefix(t, "/") {
		return "", "", false
	}
	end := strings.IndexFunc(t, unicode.IsSpace)
	if end < 0 {
		end = len(t)
	}
	return strings.ToLower(t[:end]), strings.TrimFunc(t[end:], unicode.IsSpace), true
}

// NewTaskWords recognizes the explicit task option without changing ordinary /new messages.
func NewTaskWords(rest string) (string, bool) {
	fields := strings.Fields(rest)
	if len(fields) == 0 || fields[0] != "--task" {
		return rest, false
	}
	return strings.TrimSpace(rest[len("--task"):]), true
}

// botCommandNames are the bot's own commands a typo is matched against (the Chinese ones are too short to mistype).
var botCommandNames = []string{"/help", "/main", "/persona", "/new", "/list", "/agents", "/start", "/stop", "/status", "/tasks", "/decisions", "/modellist", "/modelchange"}

// agentCommandNames are Claude Code's and Codex's own commands, and plain words, a slip off one of the bot's: they go
// on as they are.
var agentCommandNames = map[string]bool{"/stats": true, "/model": true, "/mcp": true, "/init": true, "/exit": true, "/quit": true,
	"/clear": true, "/cost": true, "/diff": true, "/plan": true, "/undo": true, "/todos": true, "/hooks": true,
	"/man": true, "/star": true, "/stat": true}

// CommandTypo is the bot's command cmd is a slip of (a letter dropped, or two side by side swapped), "" when none
// or when cmd is an agent's own. A letter added or changed is not counted: those make real words (/news, /now,
// /step, /shop) more often than slips.
func CommandTypo(cmd string) string {
	if agentCommandNames[cmd] {
		return ""
	}
	for _, want := range botCommandNames {
		if cmd != want && CommandSlipOf(cmd, want) {
			return want
		}
	}
	return ""
}

// CommandSlipOf: got is want with one rune dropped, or with two adjacent runes swapped.
func CommandSlipOf(got, want string) bool {
	x, y := []rune(got), []rune(want)
	switch len(y) - len(x) {
	case 0:
		var diff []int
		for i := range x {
			if x[i] != y[i] {
				diff = append(diff, i)
			}
		}
		if len(diff) != 2 {
			return false
		}
		i, j := diff[0], diff[1]
		return j == i+1 && x[i] == y[j] && x[j] == y[i]
	case 1:
		i := 0
		for i < len(x) && x[i] == y[i] {
			i++
		}
		return string(x[i:]) == string(y[i+1:])
	}
	return false
}

// CommandAgo is how long ago t was, in l (textfmt.Ago's wording in Chinese).
func CommandAgo(l i18n.Lang, t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return i18n.T(l, "assistant-feishu_cards.ago_now")
	case d < time.Hour:
		return i18n.T(l, "assistant-feishu_cards.ago_minutes", i18n.Args{"count": int(d.Minutes())})
	case d < 24*time.Hour:
		return i18n.T(l, "assistant-feishu_cards.ago_hours", i18n.Args{"count": int(d.Hours())})
	}
	return i18n.T(l, "assistant-feishu_cards.ago_days", i18n.Args{"count": int(d.Hours() / 24)})
}

// agentStateTags are the tags an agent's state is shown with in a list: what the owner is to act on orange, at work
// blue, done and not yet read green, the rest grey.
var agentStateTags = map[string]struct{ key, color string }{
	proto.StateNeedsYou: {"assistant-feishu_cards.state_needs_you", Orange},
	proto.StateWorking:  {"assistant-feishu_cards.state_working", Blue},
	proto.StateUnread:   {"assistant-feishu_cards.state_unread", Green},
	proto.StateIdle:     {"assistant-feishu_cards.state_idle", Neutral},
}

// CommandAgentRowMarkdown is an agent as a list row shows it: its state as a tag, its label and computer, the session's other
// name (feishuSessionNames' secondary) under them, and its last words (up to last runes) in grey.
func CommandAgentRowMarkdown(l i18n.Lang, label, secondary, machine string, sess proto.Session, last int) string {
	line := "**" + EscapeMarkdown(label) + "** · " + EscapeMarkdown(machine)
	if st, ok := agentStateTags[sess.State]; ok {
		line = InlineTag(i18n.T(l, st.key), st.color) + " " + line
	}
	if secondary != "" {
		line += "\n" + EscapeMarkdown(secondary)
	}
	if sess.LastText != "" {
		line += "\n<font color='grey'>" + EscapeMarkdown(textfmt.Clip(oneLine(StripCommandMarkdown(sess.LastText)), last)) + "</font>"
	}
	return line
}

// StripCommandMarkdown is a line without its Markdown marks (an agent's last words on one line, not a renderer).
func StripCommandMarkdown(s string) string {
	r := strings.NewReplacer("```", "", "**", "", "`", "", "## ", "", "# ", "", "> ", "")
	return r.Replace(s)
}

// CommandStartAgent renders a start form from the caller's available computers and optional permission field.
func CommandStartAgent(l i18n.Lang, opts []Option, prompt string, mode any) *Card {
	c := NewCard(i18n.T(l, "assistant-feishu_cards.start_title"), Blue, i18n.T(l, "assistant-feishu_cards.start_title"))
	if len(opts) == 0 {
		return c.Markdown(i18n.T(l, "assistant-feishu_cards.no_machines"))
	}
	fields := []any{
		Select("machine", i18n.T(l, "assistant-feishu_cards.which_machine"), opts, false),
		Input("cwd", i18n.T(l, "assistant-feishu_cards.directory"), i18n.T(l, "assistant-feishu_cards.directory_placeholder"), false),
		Input("prompt", i18n.T(l, "assistant-feishu_cards.what_to_do"), i18n.T(l, "assistant-feishu_cards.what_to_do_placeholder"), true),
	}
	if prompt != "" {
		fields[2].(map[string]any)["default_value"] = prompt
	}
	if mode != nil {
		fields = append(fields[:2], mode, fields[2])
	}
	return c.Form("start", fields, Submit(i18n.T(l, "assistant-feishu_cards.start"), Primary, "start_submit", map[string]any{"a": "start"}))
}

// IsCommandName recognizes a chat command.
func IsCommandName(word string) bool { return slices.Contains(botCommandNames, word) }

// IsAgentCommandName recognizes commands forwarded without typo correction.
func IsAgentCommandName(word string) bool { return agentCommandNames[word] }

// CommandConversations renders recent conversation choices with caller-supplied names and links.
func CommandConversations(l i18n.Lang, list []proto.Session, main string, nameOf func(proto.Session) string, openOf func(proto.Session) Button) (*Card, string) {
	title := i18n.T(l, "assistant-feishu_cards.recent_chats")
	c := NewCard(title, Blue, title)
	if len(list) == 0 {
		empty := i18n.T(l, "assistant-feishu_cards.no_chats")
		return c.Markdown(empty), title + "\n\n" + empty
	}
	var b strings.Builder
	b.WriteString(title + "\n")
	for i, sess := range list {
		if i == 8 {
			break
		}
		name := textfmt.Clip(oneLine(nameOf(sess)), 60)
		line := "**" + EscapeMarkdown(name) + "**"
		if !sess.UpdatedAt.IsZero() {
			line += " · " + CommandAgo(l, sess.UpdatedAt)
		}
		if sess.LastText != "" {
			line += "\n<font color='grey'>" + EscapeMarkdown(textfmt.Clip(oneLine(sess.LastText), 80)) + "</font>"
		}
		kind := assistantwire.ChatPersona
		if sess.SessionID == main {
			kind = assistantwire.ChatMain
		}
		switchBtn := Btn(i18n.T(l, "assistant-feishu_cards.chat_here"), Default, map[string]any{"a": "switch", "k": kind, "m": sess.MachineID, "s": sess.SessionID, "t": name})
		// The rows are Persona conversations (conversations lists Assistant sessions), so the link is /persona/<id>.
		openBtn := openOf(sess)
		c.Markdown(line).Buttons(switchBtn, openBtn)
		fmt.Fprintf(&b, "- %s\n", strings.NewReplacer("`", "", "*", "", "_", "", "[", "", "]", "", "~", "", "\\", "").Replace(name))
	}
	return c.Note(i18n.T(l, "assistant-feishu_cards.new_hint")), strings.TrimSpace(b.String())
}

func MessageProbe(text string, in prompts.BotMessage) string {
	var fallbacks []string
	if len(in.Files) > 0 {
		fallbacks = append(fallbacks, in.Files[0])
	}
	fallbacks = append(fallbacks, in.Forward)
	if in.Quote != nil {
		fallbacks = append(fallbacks, in.Quote.Text)
	}
	return channel.Probe(text, fallbacks...)
}

// CommandAgentListed filters the recent agent list before rendering.
func CommandAgentListed(sess proto.Session, machine, q string) bool {
	if sess.Assistant || sess.HiddenByDirectory() || sess.State == proto.StateOffline || sess.State == proto.StateUnknown {
		return false
	}
	if sess.State == proto.StateIdle && time.Since(sess.UpdatedAt) > 48*time.Hour {
		return false
	}
	if q != "" && !strings.Contains(strings.ToLower(sess.Title+" "+sess.Cwd+" "+sess.SpaceName+" "+sess.SlotName+" "+machine), q) {
		return false
	}

	return true
}

// CommandAgentBefore orders agents by the owner's next action, then recency.
func CommandAgentBefore(a, b proto.Session) bool {
	order := map[string]int{proto.StateNeedsYou: 0, proto.StateWorking: 1, proto.StateUnread: 2, proto.StateIdle: 3}
	if order[a.State] != order[b.State] {
		return order[a.State] < order[b.State]
	}
	return a.UpdatedAt.After(b.UpdatedAt)
}

// CommandPermissionSelect is the /start form's permission field: one of proto.PermissionModes, or none (the launcher's own).
func CommandPermissionSelect(translate func(string) string) map[string]any {
	opts := make([]Option, 0, len(proto.PermissionModes))
	for _, m := range proto.PermissionModes {
		opts = append(opts, Option{Label: translate("mode_" + m), Value: m})
	}
	return Select("mode", translate("mode_placeholder"), opts, false)
}
