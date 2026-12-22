package cardreport

import (
	"strings"

	"github.com/nwverse/persona/server/internal/assistant/visualevidence"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/proto"
)

// MaxViewLinks is the visual-evidence card link budget (visualEvidenceMaxLinks in the root).
const MaxViewLinks = 4

// LabelMax is the card label rune budget for evidence links.
const LabelMax = 60

// ViewLink is the sanitized client-facing card link.
type ViewLink = proto.TodoCardLink

// NormalizeWithLegacy applies the visual evidence URL, label, deduplication and size policy to explicit labeled
// links plus a distinct legacy URL. Explicit links come first; an empty result is nil, as the root's former helper
// returned when visual evidence had nothing to show.
func NormalizeWithLegacy(legacy string, links []ViewLink) []ViewLink {
	all := append([]ViewLink(nil), links...)
	if legacy != "" {
		all = append(all, ViewLink{URL: legacy})
	}
	view := (&visualEvidenceLinks{Links: all}).toView()
	if view == nil {
		return nil
	}
	return view
}

// visualEvidenceLinks is the link-bearing part of the former root visual evidence projection. The root's full
// projection decides whether screenshots and metrics exist; links alone always produce a view when accepted.
type visualEvidenceLinks struct {
	Links []ViewLink
}

func (v *visualEvidenceLinks) toView() []ViewLink {
	links := ToViewLinks(v.Links)
	if len(links) == 0 {
		return nil
	}
	return links
}

// ToViewLinks runs the render-time link policy previously inline in
// visualEvidence.ToTodoView: strict http(s) normalization, dedup and label clipping. Links are
// already materialized to hub http(s) URLs by task_review, so local references never reach here.
func ToViewLinks(in []ViewLink) []ViewLink {
	out := make([]ViewLink, 0, len(in))
	seen := map[string]bool{}
	for _, lk := range in {
		if len(out) >= MaxViewLinks {
			break
		}
		u, ok := botcard.NormalizeVisualURL(strings.TrimSpace(lk.URL))
		if !ok || seen[u] {
			continue
		}
		seen[u] = true
		label := clipLabelN(lk.Label, LabelMax)
		if label == "" {
			label = visualevidence.LinkFallbackLabel(u)
		}
		out = append(out, ViewLink{Label: label, URL: u, Kind: visualevidence.NormalizeLinkKind(lk.Kind)})
	}
	return out
}
