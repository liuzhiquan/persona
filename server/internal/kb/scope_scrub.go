package kb

import (
	"encoding/json"
	"slices"
	"strings"
)

// ScrubGuestJSON strips excluded/private metadata fields and filters entity references in a
// projects/topics/docs JSON payload so scoped outward/guest readers never observe chats, people,
// local dirs, moments, merge history, excluded links, or out-of-scope entities.
func ScrubGuestJSON(entityKind string, raw []byte, allow func(kind, id string) bool) []byte {
	if len(raw) == 0 || allow == nil {
		return raw
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || len(obj) == 0 {
		return raw
	}
	for _, key := range []string{
		"chats", "people", "dirs", "moments", "merge", "excluded",
		"field_coverage", "where", "writer", "sources",
	} {
		delete(obj, key)
	}
	filterMetaStringList(obj, "projects", func(id string) bool { return !allow(KindProject, id) })
	filterMetaRefList(obj, "items", func(k, id string) bool { return k != KindDoc || !allow(KindDoc, id) })
	parentKind := KindProject
	if entityKind == KindTopic {
		parentKind = KindTopic
	}
	if parent, ok := obj["parent"].(string); ok && parent != "" && !allow(parentKind, parent) {
		delete(obj, "parent")
	}
	if mergedInto, ok := obj["merged_into"].(string); ok && mergedInto != "" && !allow(KindProject, mergedInto) {
		delete(obj, "merged_into")
	}
	out, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return raw
	}
	return out
}

// ScrubDetailForScope removes all excluded/private fields and out-of-scope links/sources from d
// before rendering a scoped guest kb_get response.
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

// ScrubSearchText transforms a JSON entity file's raw text for scoped guest search so excluded
// metadata fields (chats, people, dirs, moments, out-of-scope items) cannot match search queries.
func ScrubSearchText(rel, raw string, allow func(kind, id string) bool) string {
	if allow == nil || !strings.HasSuffix(rel, ".json") {
		return raw
	}
	kind, _, ok := entryOf(rel)
	if !ok {
		return raw
	}
	return string(ScrubGuestJSON(kind, []byte(raw), allow))
}
