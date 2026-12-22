package knowledge

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/kb"
)

var allKBTagKinds = []string{
	kb.KindProject, kb.KindTopic, kb.KindDoc,
	kb.KindChat, kb.KindPerson, kb.KindMeeting, kb.KindEvent, kb.KindRecording,
}

// kbTagsRoutes registers GET /api/v1/kb/tags?kinds=projects,topics,docs, aggregating tags and
// entry counts across the requested kinds from the in-memory knowledge index.
func (c *Component) kbTagsRoutes(
	engine func(http.ResponseWriter, *http.Request) *kb.Engine,
	kinds map[string]bool,
	extHide func(*http.Request, *kb.Engine) (func(bool, string) bool, func(string, string) bool),
) {
	c.route(assistantwire.KBTagsRoute, func(w http.ResponseWriter, r *http.Request) {
		e := engine(w, r)
		if e == nil {
			return
		}
		requested, err := parseKBTagsKinds(r.URL.Query().Get("kinds"), kinds)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		hideEntry, _ := extHide(r, e)
		counts := make(map[string]int)
		for _, kind := range requested {
			all, listErr := e.ListContext(r.Context(), kind, "")
			if listErr != nil {
				if !kb.IsCanceled(listErr) {
					apierr.Write(w, http.StatusServiceUnavailable, listErr)
				}
				return
			}
			all = kb.FilterVisibleSensitive(all, hideEntry)
			for _, en := range all {
				seen := make(map[string]struct{}, len(en.Tags))
				for _, rawTag := range en.Tags {
					tag := strings.TrimSpace(rawTag)
					if tag == "" {
						continue
					}
					if _, dup := seen[tag]; dup {
						continue
					}
					seen[tag] = struct{}{}
					counts[tag]++
				}
			}
		}
		tags := make([]assistantwire.KBTagCount, 0, len(counts))
		for name, count := range counts {
			tags = append(tags, assistantwire.KBTagCount{Name: name, Count: count})
		}
		sort.Slice(tags, func(i, j int) bool {
			if tags[i].Count != tags[j].Count {
				return tags[i].Count > tags[j].Count
			}
			return tags[i].Name < tags[j].Name
		})
		apierr.WriteJSON(w, assistantwire.KBTagsResponse{Tags: tags})
	})
}

func parseKBTagsKinds(raw string, valid map[string]bool) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return allKBTagKinds, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		k := strings.TrimSpace(p)
		if k == "" {
			continue
		}
		if !valid[k] {
			return nil, errors.New("unknown kind: " + k)
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return allKBTagKinds, nil
	}
	return out, nil
}
