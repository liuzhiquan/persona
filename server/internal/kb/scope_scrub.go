package kb

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var (
	guestProjectScalarKeys = []string{
		"slug", "name", "kind", "status", "aliases", "goal", "note",
		"one_line", "keywords", "milestones", "created", "updated", "tags",
	}
	guestTopicScalarKeys = []string{
		"slug", "name", "note", "aliases", "points", "created", "updated", "tags",
	}
	guestDocScalarKeys = []string{
		"kind", "id", "title", "url", "at", "end_at", "note", "seen",
		"modified_at", "content", "summary", "body_state", "body_bytes",
		"aliases", "tags",
	}
)

// ScrubGuestJSON keeps only an explicit allowlist of metadata fields needed for read-only
// question answering and filters entity references by allow. Any unlisted or newly introduced
// metadata field (including provenance, pinned, my_role, source_urls, signals, locked_fields,
// chats, people, dirs, moments, merge, excluded, where, writer, sources) is omitted by default.
func ScrubGuestJSON(entityKind string, raw []byte, allow func(kind, id string) bool) []byte {
	if len(raw) == 0 || allow == nil {
		return raw
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || len(obj) == 0 {
		return []byte("{}")
	}
	kept := make(map[string]any)
	copyKeys := func(keys []string) {
		for _, k := range keys {
			if v, ok := obj[k]; ok {
				kept[k] = v
			}
		}
	}
	copyFilteredList := func(key string, keep func(string) bool) {
		vals, ok := obj[key].([]any)
		if !ok {
			return
		}
		var out []any
		for _, v := range vals {
			if s, ok := v.(string); ok && keep(s) {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			kept[key] = out
		}
	}
	switch entityKind {
	case KindProject:
		copyKeys(guestProjectScalarKeys)
		if parent, ok := obj["parent"].(string); ok && parent != "" && allow(KindProject, parent) {
			kept["parent"] = parent
		}
		copyFilteredList("items", func(ref string) bool {
			k, id, ok := strings.Cut(ref, "/")
			return ok && k == KindDoc && allow(KindDoc, id)
		})
	case KindTopic:
		copyKeys(guestTopicScalarKeys)
		if parent, ok := obj["parent"].(string); ok && parent != "" && allow(KindTopic, parent) {
			kept["parent"] = parent
		}
		copyFilteredList("projects", func(slug string) bool { return allow(KindProject, slug) })
	case KindDoc:
		copyKeys(guestDocScalarKeys)
		copyFilteredList("projects", func(slug string) bool { return allow(KindProject, slug) })
	default:
		return []byte("{}")
	}
	out, err := json.MarshalIndent(kept, "", "  ")
	if err != nil {
		return []byte("{}")
	}
	return out
}

// ScrubGuestLogLine parses one project timeline line ("- YYYY-MM-DD HH:MM · <source> · <text>"),
// determines the source column count from the writer's format (1 ordinary, 2 for 录音/待办, 3 for Agent),
// drops Moments lines, Persona merge/split audit lines, and any line whose column count does not match
// (for example legacy names containing " · "), and returns "- YYYY-MM-DD HH:MM · <text>".
func ScrubGuestLogLine(raw string) (string, bool) {
	line := strings.TrimSpace(withoutReplayLogMarker(raw))
	rest, ok := strings.CutPrefix(line, "- ")
	if !ok {
		return "", false
	}
	ts, afterTS, ok := strings.Cut(rest, logSep)
	if !ok || len(ts) != len("2006-01-02 15:04") {
		return "", false
	}
	if _, err := time.Parse("2006-01-02 15:04", ts); err != nil {
		return "", false
	}
	// How many columns the source takes is fixed by its writer. A line with more separators than that has one in a name
	// or in the text, and which cannot be told: it is dropped.
	columns := strings.Split(afterTS, logSep)
	first := strings.TrimSpace(columns[0])
	if first == "" || strings.HasPrefix(first, "公司圈") || strings.EqualFold(first, "moments") {
		return "", false
	}
	sourceColumns := 1
	switch first {
	case "录音", "待办":
		sourceColumns = 2
	case "Agent": // knowledge/kb_bus.go: "Agent · <title> · <machine id>"
		sourceColumns = 3
	}
	if len(columns) != sourceColumns+1 {
		return "", false
	}
	body := strings.TrimSpace(columns[sourceColumns])
	if body == "" {
		return "", false
	}
	// Drop Persona merge/split audit lines because their text names another project that may be out of scope.
	if first == "Persona" && (strings.HasPrefix(body, "合并了项目「") || strings.HasPrefix(body, "拆开了项目「")) {
		return "", false
	}
	return "- " + ts + logSep + body, true
}

// ScrubGuestLogLines filters and strips source columns from project timeline lines for a group scope.
func ScrubGuestLogLines(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if clean, ok := ScrubGuestLogLine(ln); ok {
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ScrubGuestLogText filters and strips source columns from a raw log.md file for a group scope.
func ScrubGuestLogText(raw string) string {
	if raw == "" {
		return ""
	}
	kept := ScrubGuestLogLines(strings.Split(raw, "\n"))
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n") + "\n"
}

// ScrubDetailForScope removes all excluded/private fields, scrubs timeline sources, and filters
// out-of-scope links/sources from d before rendering a scoped guest kb_get response.
func ScrubDetailForScope(d *Detail, allow func(kind, id string) bool) {
	if d == nil || allow == nil {
		return
	}
	d.Links = slices.DeleteFunc(d.Links, func(en Entry) bool { return !allow(en.Kind, en.ID) })
	d.Removed = nil
	d.Sources = nil
	d.Freshness = nil
	d.Moments = nil
	d.Organizing = nil
	d.Profiles = nil
	d.Minutes = nil
	d.Recap = nil
	d.Segments = nil
	d.Speakers = nil
	d.Recent = ""
	if d.Kind == KindProject && d.Path != "" {
		if raw, err := os.ReadFile(filepath.Join(d.Path, "log.md")); err == nil {
			lines := ScrubGuestLogLines(strings.Split(strings.TrimRight(string(raw), "\n"), "\n"))
			if len(lines) > 30 {
				lines = lines[len(lines)-30:]
			}
			d.Log = lines
		} else {
			d.Log = ScrubGuestLogLines(d.Log)
		}
	} else {
		d.Log = ScrubGuestLogLines(d.Log)
	}
	if len(d.Points) > 0 {
		points := make([]TopicPoint, len(d.Points))
		for i, pt := range d.Points {
			if len(pt.Sources) > 0 {
				kept := make([]TopicSource, 0, len(pt.Sources))
				for _, src := range pt.Sources {
					if src.Kind == KindChat || !allow(src.Kind, src.ID) {
						continue
					}
					kept = append(kept, src)
				}
				pt.Sources = kept
			}
			points[i] = pt
		}
		d.Points = points
	}
	d.Meta = ScrubGuestJSON(d.Kind, d.Meta, allow)
}

// ScrubSearchText transforms JSON entity files and project log.md files for scoped guest search
// so excluded metadata fields, timeline sources, Moments lines, and unparseable lines cannot match
// or appear in search excerpts.
func ScrubSearchText(rel, raw string, allow func(kind, id string) bool) string {
	if allow == nil {
		return raw
	}
	if strings.HasSuffix(rel, ".json") {
		kind, _, ok := entryOf(rel)
		if !ok {
			return raw
		}
		return string(ScrubGuestJSON(kind, []byte(raw), allow))
	}
	if strings.HasSuffix(rel, "/log.md") {
		return ScrubGuestLogText(raw)
	}
	return raw
}
