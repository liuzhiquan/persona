package cursor

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	cursorACPInterruptedVersion     = 1
	cursorACPInterruptedFile        = "cursor-acp-interrupted.json"
	cursorACPInterruptedMaxTotal    = 512 << 10 // 512 KiB total sidecar budget
	cursorACPInterruptedMaxSegment  = 64 << 10  // 64 KiB per text segment
	cursorACPInterruptedMaxToolJSON = 4 << 10   // 4 KiB per interrupted tool input
	cursorACPInterruptedMaxTurns    = 16        // max pending turns per session

	cursorACPInterruptedOpenTag  = "<persona-acp-interrupted>"
	cursorACPInterruptedCloseTag = "</persona-acp-interrupted>"
)

// errCursorACPStoreDBMissing is returned by ensureLoaded when a session has no store.db
// checkpoint on disk yet (e.g. first turn interrupted before Cursor wrote a checkpoint).
// View endpoints degrade gracefully to sidecar-restored bubbles; send endpoints map it
// to the recoverable codeCursorACPStoreMissing error code.
var errCursorACPStoreDBMissing = errors.New("cursor ACP session store.db missing")

type cursorACPInterruptedImage struct {
	Mime    string `json:"mime,omitempty"`
	Version string `json:"version"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

type cursorACPInterruptedTool struct {
	ToolUseID string          `json:"tool_use_id,omitempty"`
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input,omitempty"`
}

// cursorACPInterruptedTurn preserves one cancelled Cursor ACP turn whose transcript
// was not checkpointed by cursor-agent into store.db.
type cursorACPInterruptedTurn struct {
	UserText            string                      `json:"user_text,omitempty"`
	UserImages          []cursorACPInterruptedImage `json:"user_images,omitempty"`
	AssistantThinking   string                      `json:"assistant_thinking,omitempty"`
	AssistantText       string                      `json:"assistant_text,omitempty"`
	AssistantTruncated  bool                        `json:"assistant_truncated,omitempty"`
	InterruptedTools    []cursorACPInterruptedTool  `json:"interrupted_tools,omitempty"`
	AfterCompletedTools bool                        `json:"after_completed_tools,omitempty"`
	Timestamp           time.Time                   `json:"ts,omitempty"`
}

type cursorACPInterruptedSession struct {
	Cwd       string                     `json:"cwd,omitempty"`
	Title     string                     `json:"title,omitempty"`
	UpdatedAt time.Time                  `json:"updated_at,omitempty"`
	Turns     []cursorACPInterruptedTurn `json:"turns"`
}

type cursorACPInterruptedSnapshot struct {
	Version  int                                    `json:"version"`
	Sessions map[string]cursorACPInterruptedSession `json:"sessions"`
}

func (b *cursorACPBridge) interruptedSidecarPath() string {
	_, dir := b.resolveNodeInfo()
	if dir == "" && b.home != "" {
		dir = filepath.Join(b.home, ".persona")
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "run", cursorACPInterruptedFile)
}

func (b *cursorACPBridge) loadInterruptedStoreLocked() {
	if b.interruptedLoaded {
		return
	}
	b.interruptedLoaded = true
	b.interruptedStore = make(map[string]cursorACPInterruptedSession)
	path := b.interruptedSidecarPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > cursorACPInterruptedMaxTotal*2 {
		return
	}
	var snap cursorACPInterruptedSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil || snap.Version != cursorACPInterruptedVersion {
		return
	}
	for sid, sess := range snap.Sessions {
		if sid == "" || len(sess.Turns) == 0 {
			continue
		}
		b.interruptedStore[sid] = sess
	}
}

func (b *cursorACPBridge) getInterruptedSession(sessionID string) (cursorACPInterruptedSession, bool) {
	b.interruptedMu.Lock()
	defer b.interruptedMu.Unlock()
	b.loadInterruptedStoreLocked()
	sess, ok := b.interruptedStore[sessionID]
	if !ok || len(sess.Turns) == 0 {
		return cursorACPInterruptedSession{}, false
	}
	cp := sess
	cp.Turns = slices.Clone(sess.Turns)
	return cp, true
}

func (b *cursorACPBridge) listInterruptedSessions() map[string]cursorACPInterruptedSession {
	b.interruptedMu.Lock()
	defer b.interruptedMu.Unlock()
	b.loadInterruptedStoreLocked()
	if len(b.interruptedStore) == 0 {
		return nil
	}
	out := make(map[string]cursorACPInterruptedSession, len(b.interruptedStore))
	for sid, sess := range b.interruptedStore {
		if len(sess.Turns) == 0 {
			continue
		}
		cp := sess
		cp.Turns = slices.Clone(sess.Turns)
		out[sid] = cp
	}
	return out
}

func (b *cursorACPBridge) persistInterruptedSession(sessionID, cwd, title string, turns []cursorACPInterruptedTurn) {
	if sessionID == "" {
		return
	}
	b.interruptedMu.Lock()
	defer b.interruptedMu.Unlock()
	b.loadInterruptedStoreLocked()

	if len(turns) == 0 {
		delete(b.interruptedStore, sessionID)
	} else {
		trimmed := slices.Clone(turns)
		if len(trimmed) > cursorACPInterruptedMaxTurns {
			trimmed = trimmed[len(trimmed)-cursorACPInterruptedMaxTurns:]
		}
		b.interruptedStore[sessionID] = cursorACPInterruptedSession{
			Cwd:       cwd,
			Title:     title,
			UpdatedAt: time.Now().UTC(),
			Turns:     trimmed,
		}
	}
	b.writeInterruptedStoreLocked()
}

func (b *cursorACPBridge) writeInterruptedStoreLocked() {
	path := b.interruptedSidecarPath()
	if path == "" {
		return
	}
	if len(b.interruptedStore) == 0 {
		_ = os.Remove(path)
		return
	}

	raw := b.marshalBoundedInterruptedStoreLocked()
	if len(raw) == 0 {
		_ = os.Remove(path)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}

func (b *cursorACPBridge) marshalBoundedInterruptedStoreLocked() []byte {
	for len(b.interruptedStore) > 0 {
		raw, err := json.Marshal(cursorACPInterruptedSnapshot{
			Version:  cursorACPInterruptedVersion,
			Sessions: b.interruptedStore,
		})
		if err != nil {
			return nil
		}
		if len(raw) <= cursorACPInterruptedMaxTotal {
			return raw
		}
		// Evict the oldest turn across all sessions to stay within the 512 KiB budget.
		var oldestSID string
		var oldestTS time.Time
		first := true
		for sid, sess := range b.interruptedStore {
			if len(sess.Turns) == 0 {
				oldestSID = sid
				break
			}
			ts := sess.Turns[0].Timestamp
			if first || ts.Before(oldestTS) || (ts.Equal(oldestTS) && sid < oldestSID) {
				first = false
				oldestSID = sid
				oldestTS = ts
			}
		}
		if oldestSID == "" {
			return nil
		}
		sess := b.interruptedStore[oldestSID]
		if len(sess.Turns) <= 1 {
			delete(b.interruptedStore, oldestSID)
		} else {
			sess.Turns = sess.Turns[1:]
			b.interruptedStore[oldestSID] = sess
		}
	}
	return nil
}

// truncateUTF8Head keeps at most maxBytes from the start of s on a valid UTF-8 rune boundary.
func truncateUTF8Head(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// truncateUTF8Tail keeps at most maxBytes from the end of s on a valid UTF-8 rune boundary,
// preserving the exact interruption breakpoint ending for continuation.
func truncateUTF8Tail(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:], true
}

func buildCursorACPInterruptedTurn(
	turnItems []proto.Item,
	userText string,
	userImages []cursorACPInterruptedImage,
) (turn cursorACPInterruptedTurn, toolCompleted bool, ok bool) {
	lastToolResultIdx := -1
	for i, it := range turnItems {
		if it.Kind == "tool_result" {
			lastToolResultIdx = i
		}
	}

	if lastToolResultIdx >= 0 {
		toolCompleted = true
		var thinkBuf, textBuf strings.Builder
		for _, it := range turnItems[lastToolResultIdx+1:] {
			if it.Role != "assistant" {
				continue
			}
			switch it.Kind {
			case "thinking":
				if strings.TrimSpace(it.Text) != "" {
					if thinkBuf.Len() > 0 {
						thinkBuf.WriteString("\n")
					}
					thinkBuf.WriteString(it.Text)
				}
			case "text":
				if !it.IsError && strings.TrimSpace(it.Text) != "" {
					if textBuf.Len() > 0 {
						textBuf.WriteString("\n\n")
					}
					textBuf.WriteString(it.Text)
				}
			}
		}
		thinkStr, _ := truncateUTF8Tail(thinkBuf.String(), cursorACPInterruptedMaxSegment)
		textStr, truncated := truncateUTF8Tail(textBuf.String(), cursorACPInterruptedMaxSegment)
		if strings.TrimSpace(textStr) == "" && strings.TrimSpace(thinkStr) == "" {
			return cursorACPInterruptedTurn{}, true, false
		}
		return cursorACPInterruptedTurn{
			AssistantThinking:   thinkStr,
			AssistantText:       textStr,
			AssistantTruncated:  truncated,
			AfterCompletedTools: true,
			Timestamp:           time.Now().UTC(),
		}, true, true
	}

	var thinkBuf, textBuf strings.Builder
	var tools []cursorACPInterruptedTool
	for _, it := range turnItems {
		if it.Role != "assistant" {
			continue
		}
		switch it.Kind {
		case "thinking":
			if strings.TrimSpace(it.Text) != "" {
				if thinkBuf.Len() > 0 {
					thinkBuf.WriteString("\n")
				}
				thinkBuf.WriteString(it.Text)
			}
		case "text":
			if !it.IsError && strings.TrimSpace(it.Text) != "" {
				if textBuf.Len() > 0 {
					textBuf.WriteString("\n\n")
				}
				textBuf.WriteString(it.Text)
			}
		case "tool_use":
			name := strings.TrimSpace(it.ToolName)
			if name == "" {
				name = "Tool"
			}
			var inp json.RawMessage
			if len(it.ToolInput) > 0 && len(it.ToolInput) <= cursorACPInterruptedMaxToolJSON {
				inp = slices.Clone(it.ToolInput)
			}
			tools = append(tools, cursorACPInterruptedTool{
				ToolUseID: it.ToolUseID,
				ToolName:  name,
				ToolInput: inp,
			})
		}
	}

	trimmedUser := strings.TrimSpace(userText)
	if trimmedUser != "" {
		userText, _ = truncateUTF8Head(userText, cursorACPInterruptedMaxSegment)
	} else {
		userText = ""
	}
	thinkStr := ""
	if strings.TrimSpace(thinkBuf.String()) != "" {
		thinkStr, _ = truncateUTF8Tail(thinkBuf.String(), cursorACPInterruptedMaxSegment)
	}
	textStr := ""
	truncated := false
	if strings.TrimSpace(textBuf.String()) != "" {
		textStr, truncated = truncateUTF8Tail(textBuf.String(), cursorACPInterruptedMaxSegment)
	}

	if userText == "" && len(userImages) == 0 && thinkStr == "" && textStr == "" && len(tools) == 0 {
		return cursorACPInterruptedTurn{}, false, false
	}
	return cursorACPInterruptedTurn{
		UserText:           userText,
		UserImages:         slices.Clone(userImages),
		AssistantThinking:  thinkStr,
		AssistantText:      textStr,
		AssistantTruncated: truncated,
		InterruptedTools:   tools,
		Timestamp:          time.Now().UTC(),
	}, false, true
}

func formatCursorACPInterruptedImagesMeta(imgs []cursorACPInterruptedImage) string {
	if len(imgs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(imgs))
	for _, img := range imgs {
		if strings.TrimSpace(img.Version) == "" {
			continue
		}
		mime := cmp.Or(strings.TrimSpace(img.Mime), "image/png")
		parts = append(parts, fmt.Sprintf("%s|%s|%d|%d", img.Version, mime, img.Width, img.Height))
	}
	return strings.Join(parts, ",")
}

func parseCursorACPInterruptedImagesMeta(raw string) []cursorACPInterruptedImage {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]cursorACPInterruptedImage, 0, len(parts))
	for _, part := range parts {
		fields := strings.Split(strings.TrimSpace(part), "|")
		if len(fields) < 1 || strings.TrimSpace(fields[0]) == "" {
			continue
		}
		img := cursorACPInterruptedImage{
			Version: strings.TrimSpace(fields[0]),
			Mime:    "image/png",
		}
		if len(fields) >= 2 && strings.TrimSpace(fields[1]) != "" {
			img.Mime = strings.TrimSpace(fields[1])
		}
		if len(fields) >= 3 {
			img.Width, _ = strconv.Atoi(strings.TrimSpace(fields[2]))
		}
		if len(fields) >= 4 {
			img.Height, _ = strconv.Atoi(strings.TrimSpace(fields[3]))
		}
		out = append(out, img)
	}
	return out
}

func renderCursorACPInterruptedPrompt(turns []cursorACPInterruptedTurn) string {
	if len(turns) == 0 {
		return ""
	}
	pt := make([]prompts.CursorACPInterruptedTurn, 0, len(turns))
	for _, t := range turns {
		var toolNames []string
		for _, tc := range t.InterruptedTools {
			if n := strings.TrimSpace(tc.ToolName); n != "" {
				toolNames = append(toolNames, n)
			}
		}
		pt = append(pt, prompts.CursorACPInterruptedTurn{
			UserText:            t.UserText,
			ImagesMeta:          formatCursorACPInterruptedImagesMeta(t.UserImages),
			AssistantText:       t.AssistantText,
			AssistantTruncated:  t.AssistantTruncated,
			InterruptedTools:    toolNames,
			AfterCompletedTools: t.AfterCompletedTools,
		})
	}
	return prompts.RenderCursorACPInterrupted(pt)
}

func extractXMLAttr(tagHeader, attrName string) string {
	key := attrName + `="`
	i := strings.Index(tagHeader, key)
	if i < 0 {
		return ""
	}
	rest := tagHeader[i+len(key):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return html.UnescapeString(rest[:j])
}

func extractTagInner(block, openPrefix, closeTag string) (header string, inner string, ok bool) {
	start := strings.Index(block, openPrefix)
	if start < 0 {
		return "", "", false
	}
	gt := strings.IndexByte(block[start:], '>')
	if gt < 0 {
		return "", "", false
	}
	header = block[start : start+gt+1]
	bodyStart := start + gt + 1
	end := strings.Index(block[bodyStart:], closeTag)
	if end < 0 {
		return "", "", false
	}
	inner = block[bodyStart : bodyStart+end]
	return header, inner, true
}

func trimSingleEdgeNewlines(s string) string {
	s = strings.TrimPrefix(s, "\n")
	s = strings.TrimSuffix(s, "\n")
	return s
}

// parseCursorACPInterruptedBlocks extracts and strips all <persona-acp-interrupted> blocks
// from a replayed user_message_chunk so session/load restores the interrupted turn bubbles
// and leaves only the user's real follow-up text.
func parseCursorACPInterruptedBlocks(raw string) (turns []cursorACPInterruptedTurn, cleanUserText string, found bool) {
	if !strings.Contains(raw, cursorACPInterruptedOpenTag) {
		return nil, raw, false
	}
	var clean strings.Builder
	rest := raw
	for {
		openIdx := strings.Index(rest, cursorACPInterruptedOpenTag)
		if openIdx < 0 {
			clean.WriteString(rest)
			break
		}
		afterOpen := rest[openIdx+len(cursorACPInterruptedOpenTag):]
		closeIdx := strings.Index(afterOpen, cursorACPInterruptedCloseTag)
		if closeIdx < 0 {
			clean.WriteString(rest)
			break
		}
		found = true
		clean.WriteString(rest[:openIdx])
		block := afterOpen[:closeIdx]
		turns = append(turns, parseInterruptedTurnsInBlock(block)...)
		rest = afterOpen[closeIdx+len(cursorACPInterruptedCloseTag):]
	}
	cleaned := strings.TrimSpace(clean.String())
	return turns, cleaned, found
}

func parseInterruptedTurnsInBlock(block string) []cursorACPInterruptedTurn {
	var turns []cursorACPInterruptedTurn
	rest := block
	const openPrefix = "<interrupted-turn"
	const closeTag = "</interrupted-turn>"
	for {
		start := strings.Index(rest, openPrefix)
		if start < 0 {
			break
		}
		gt := strings.IndexByte(rest[start:], '>')
		if gt < 0 {
			break
		}
		header := rest[start : start+gt+1]
		bodyStart := start + gt + 1
		end := strings.Index(rest[bodyStart:], closeTag)
		if end < 0 {
			break
		}
		body := rest[bodyStart : bodyStart+end]
		rest = rest[bodyStart+end+len(closeTag):]

		turn := cursorACPInterruptedTurn{
			UserImages:          parseCursorACPInterruptedImagesMeta(extractXMLAttr(header, "images")),
			AfterCompletedTools: extractXMLAttr(header, "after_tools") == "true",
		}
		if _, userInner, ok := extractTagInner(body, "<user", "</user>"); ok {
			turn.UserText = prompts.UnescapeCursorACPInterruptedBody(trimSingleEdgeNewlines(userInner))
		}
		if _, toolsInner, ok := extractTagInner(body, "<interrupted-tools", "</interrupted-tools>"); ok {
			for _, name := range strings.Split(prompts.UnescapeCursorACPInterruptedBody(strings.TrimSpace(toolsInner)), ",") {
				if n := strings.TrimSpace(name); n != "" {
					turn.InterruptedTools = append(turn.InterruptedTools, cursorACPInterruptedTool{ToolName: n})
				}
			}
		}
		if asstHeader, asstInner, ok := extractTagInner(body, "<assistant", "</assistant>"); ok {
			turn.AssistantText = prompts.UnescapeCursorACPInterruptedBody(trimSingleEdgeNewlines(asstInner))
			turn.AssistantTruncated = extractXMLAttr(asstHeader, "truncated") == "true"
		}
		if turn.UserText != "" || len(turn.UserImages) > 0 || turn.AssistantText != "" || len(turn.InterruptedTools) > 0 {
			turns = append(turns, turn)
		}
	}
	return turns
}

// appendInterruptedTurnsLocked appends restored bubbles for interrupted turns to s.items under s.mu.
// When recordReplaySkipImages is true (during session/load replay), restored user image content hashes
// are recorded in s.replaySkipImages so the follow-up turn's replayed injected images are skipped.
func (s *cursorACPSession) appendInterruptedTurnsLocked(turns []cursorACPInterruptedTurn, recordReplaySkipImages bool) []proto.Item {
	var out []proto.Item
	for _, t := range turns {
		if !t.AfterCompletedTools {
			if strings.TrimSpace(t.UserText) != "" {
				out = append(out, s.appendItemLocked(proto.Item{
					Role: "user",
					Kind: "text",
					Text: t.UserText,
				}))
			}
			for _, img := range t.UserImages {
				if strings.TrimSpace(img.Version) == "" {
					continue
				}
				placeholder := &proto.Image{
					Mime:    cmp.Or(strings.TrimSpace(img.Mime), "image/png"),
					Version: img.Version,
					Width:   img.Width,
					Height:  img.Height,
					Lazy:    true,
				}
				out = append(out, s.appendItemLocked(proto.Item{
					Role:  "user",
					Kind:  proto.KindImage,
					Image: placeholder,
				}))
				if recordReplaySkipImages {
					if s.replaySkipImages == nil {
						s.replaySkipImages = make(map[string]int)
					}
					s.replaySkipImages[img.Version]++
				}
			}
		}
		if strings.TrimSpace(t.AssistantThinking) != "" {
			out = append(out, s.appendItemLocked(proto.Item{
				Role: "assistant",
				Kind: "thinking",
				Text: t.AssistantThinking,
			}))
		}
		for _, tc := range t.InterruptedTools {
			name := strings.TrimSpace(tc.ToolName)
			if name == "" {
				continue
			}
			out = append(out, s.appendItemLocked(proto.Item{
				Role:      "assistant",
				Kind:      "tool_use",
				ToolUseID: tc.ToolUseID,
				ToolName:  name,
				ToolInput: slices.Clone(tc.ToolInput),
			}))
		}
		if strings.TrimSpace(t.AssistantText) != "" {
			out = append(out, s.appendItemLocked(proto.Item{
				Role: "assistant",
				Kind: "text",
				Text: t.AssistantText,
			}))
		}
	}
	return out
}

func (s *cursorACPSession) hasCheckpointOnDiskLocked() bool {
	if s.storeDB == "" {
		return false
	}
	info, err := os.Stat(s.storeDB)
	return err == nil && !info.IsDir() && info.Size() > 0
}
