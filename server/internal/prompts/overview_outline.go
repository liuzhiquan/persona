package prompts

import "strings"

// OverviewOutlineExtract is the input of the direction question outline's summarization prompt (#38708).
// CustomInstructions is the owner's editable rule text for the scope; Direction is the direction's display name, empty
// for the main conversation.
type OverviewOutlineExtract struct {
	Language               string
	Direction              string
	CustomInstructions     string
	RequireExplicitSubject bool
}

// RenderOverviewOutlineExtract renders the extractor's system prompt: the built-in rules (conclusion first, no next
// steps, stable keys, locked nodes untouched), the explicit-subject rule when on, then the owner's own rules.
func RenderOverviewOutlineExtract(in OverviewOutlineExtract) string {
	in.CustomInstructions = strings.TrimSpace(in.CustomInstructions)
	return strings.TrimSpace(render("assistant/overview_outline_extract", in))
}
