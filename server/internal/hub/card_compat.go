package hub

import (
	"net/http"
	"strings"

	"github.com/nwverse/persona/server/internal/hub/transcripttext"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// featureCardRing: the client draws a ```persona-card of type ring (#3068). A client declares it in client_hello's
// features, or on a REST request in the X-Persona-Features header (comma-separated); a REST request without the
// header also counts when it matches a connection of the same device, platform and version that declared it.
//
// Every other client gets each ring rewritten on its way out (cardCompatItems): a ring the apps can draw becomes a
// persona-view of the same parts (ringReplacement), which every app has drawn since before #3068; one they cannot
// becomes Markdown (the title in bold, the parts against the goal, a "label: value unit" line per part, the note).
// Nothing is stored: the transcript keeps the ring, and a client that declares the feature later gets it whole.
const featureCardRing = "persona_card_ring"

// Clients that draw Markdown work reports keep the original text. Older cards strip the XML projection.
const featureMarkdownCloseout = "closeout.markdown.v1"

// featuresHeader is how a REST request declares what it can draw (the same names as client_hello's features).
const featuresHeader = "X-Persona-Features"

// requestWants reports whether a REST request's client declared feature: in its X-Persona-Features header, or on a
// connection of the same device, platform and version (requestHasElicitation's rule).
func (h *Hub) requestWants(r *http.Request, feature string) bool {
	if requestDeclares(r, feature) {
		return true
	}
	who, rc := principalOf(r.Context()), requestClientOf(r.Context())
	if rc.Platform == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.mu.Lock()
		matches := c.device == who.ID && c.meta.Platform == rc.Platform && c.meta.Version == rc.Version
		c.mu.Unlock()
		if matches && c.has(feature) {
			return true
		}
	}
	return false
}

// requestDeclares reports whether this request itself declares feature in its X-Persona-Features header.
func requestDeclares(r *http.Request, feature string) bool {
	for _, v := range r.Header.Values(featuresHeader) {
		for _, f := range strings.Split(v, ",") {
			if strings.TrimSpace(f) == feature {
				return true
			}
		}
	}
	return false
}

// clientItemsCompat applies the client's card and tool-view capabilities before items leave the hub.
func clientItemsCompat(l i18n.Lang, ring, markdownCloseout, toolViews bool, items []proto.Item) []proto.Item {
	return transcripttext.ClientItems(l, ring, markdownCloseout, toolViews, items)
}
