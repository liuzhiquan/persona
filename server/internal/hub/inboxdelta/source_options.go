package inboxdelta

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// WriteSourceOptions merges manager source_options answers. Answer reports a 2xx body.
func WriteSourceOptions(w http.ResponseWriter, ok []bool, bodies [][]byte, fallback func()) {
	type key struct{ source, label string }
	seen := make(map[key]bool)
	out := assistantwire.InboxSourceOptions{SourceOptions: []assistantwire.InboxSourceChoice{}}
	answered := false
	for i := range ok {
		var options assistantwire.InboxSourceOptions
		if !ok[i] || json.Unmarshal(bodies[i], &options) != nil || options.SourceOptions == nil {
			continue
		}
		answered = true
		for _, option := range options.SourceOptions {
			k := key{option.Source, option.SourceLabel}
			if !seen[k] {
				seen[k] = true
				out.SourceOptions = append(out.SourceOptions, option)
			}
		}
	}
	if !answered {
		fallback()
		return
	}
	slices.SortFunc(out.SourceOptions, assistantwire.CompareInboxSourceOptions)
	apierr.WriteJSON(w, out)
}
