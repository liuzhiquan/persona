package pushburst_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// The alert never carries a link, whatever the server wrote around it.
func TestElicitationAlertBodyCutsLinksToTheirHost(t *testing.T) {
	l := i18n.Lang("en")
	for msg, want := range map[string]string{
		"Open https://auth.example.com/a?code=x to continue":      "Open auth.example.com to continue",
		"授权：https://auth.example.com/a?code=x。然后回来":               "授权：auth.example.com。然后回来",
		"See (http://example.com:8080/path) and [HTTPS://b.test]": "See (example.com) and [b.test]",
		"Go to https://?x=1, then":                                "Go to …, then",
		"":                                                        i18n.T(l, "push.elicitation_body"),
	} {
		ix := proto.Interaction{Kind: proto.IxElicitation, Elicitation: &proto.Elicitation{Mode: "url", Message: msg}}
		if got := pushburst.ElicitationAlertBody(l, ix); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}
