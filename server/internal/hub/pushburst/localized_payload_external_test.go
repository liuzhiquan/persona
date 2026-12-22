package pushburst_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
)

func TestPushLocalizedPrefersFallbackThenDefault(t *testing.T) {
	payloads := func(langs ...string) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, l := range langs {
			out[l] = map[string]any{"lang": l}
		}
		return out
	}
	for _, c := range []struct {
		langs []string
		lang  i18n.Lang
		want  string
	}{
		{[]string{"ja", "en", "zh-Hans"}, i18n.Ja, "ja"},
		{[]string{"en", "zh-Hans"}, i18n.Ja, "en"},
		{[]string{"zh-Hans", "xx"}, i18n.Ja, "zh-Hans"},
		{[]string{"yy", "xx"}, i18n.Ja, "xx"},
	} {
		got := pushburst.LocalizedPayload(payloads(c.langs...), c.lang)
		if got["lang"] != c.want {
			t.Errorf("%v for %s: got %v, want %s", c.langs, c.lang, got, c.want)
		}
	}
	if got := pushburst.LocalizedPayload(map[string]map[string]any{"en": nil, "ja": nil}, i18n.Ja); got != nil {
		t.Errorf("only null payloads: got %v, want none", got)
	}
}
