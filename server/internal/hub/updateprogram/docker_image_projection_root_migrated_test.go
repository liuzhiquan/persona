package updateprogram_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/hub/updateprogram"
	"github.com/nwverse/persona/server/internal/i18n"
)

func pinnedDockerView() updateprogram.StatusView {
	return updateprogram.StatusView{Channel: "docker", Source: "release", Version: "1.0.0", State: "available", Confirmed: true,
		Image:  &updateprogram.ImageView{Name: "ghcr.io/nwverse/persona", Tag: "1.0.0", Pinned: true},
		Latest: &updateprogram.LatestView{Version: "2.0.0", Newer: true}}
}

func TestDockerUpdateProjectionValidatesImageReference(t *testing.T) {
	for _, name := range []string{"example/persona", "registry.example:5000/team/persona", "[2001:db8::1]:5000/team/persona"} {
		view := pinnedDockerView()
		view.Image.Name = name
		if got := updateprogram.PublicUpdateView(view, i18n.En).Image; got == nil || *got != *view.Image {
			t.Errorf("custom image %q was lost or changed: %+v", name, got)
		}
	}
	for _, image := range []updateprogram.ImageView{
		{Name: "/var/lib/path-sentinel", Tag: "1.0.0"},
		{Name: "postgres://example.com/dsn-sentinel", Tag: "1.0.0"},
		{Name: "key-id-sentinel@registry.example.com/team/persona", Tag: "1.0.0"},
		{Name: "ghcr.io/nwverse/persona", Tag: "output-sentinel: child failed"},
	} {
		view := pinnedDockerView()
		view.Image = &image
		if got := updateprogram.PublicUpdateView(view, i18n.En).Image; got != nil {
			t.Errorf("accepted a non-image reference: %+v", got)
		}
	}
}
