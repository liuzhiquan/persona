package pushburst

import (
	"maps"
	"slices"

	"github.com/nwverse/persona/server/internal/i18n"
)

// localizedPayload is the payload of an extension's push.localized for a device in lang. One it left lang out of
// gets the one its text would fall back to (i18n.T: the fallback language, then the default), else the first by
// language code, so the pick does not change between pushes. nil: no language has one.
// LocalizedPayload selects the payload for lang with the legacy fallback and deterministic first-language behavior.
func LocalizedPayload(payloads map[string]map[string]any, lang i18n.Lang) map[string]any {
	for _, l := range []i18n.Lang{lang, i18n.Fallback, i18n.Default} {
		if pl := payloads[string(l)]; len(pl) > 0 {
			return pl
		}
	}
	for _, l := range slices.Sorted(maps.Keys(payloads)) {
		if pl := payloads[l]; len(pl) > 0 {
			return pl
		}
	}
	return nil
}
