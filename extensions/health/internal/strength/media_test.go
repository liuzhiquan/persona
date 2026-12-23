package strength

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

type fakeImageStore struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (s *fakeImageStore) Available(_ context.Context, ref string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.files[ref]
	return ok
}

func (s *fakeImageStore) Open(_ context.Context, ref string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.files[ref]
	if !ok {
		return nil, ErrMediaUnavailable
	}
	return append([]byte(nil), data...), nil
}

type mediaAuthorizerFunc func(MediaRequest) bool

func (f mediaAuthorizerFunc) AuthorizeMedia(_ context.Context, request MediaRequest) bool {
	return f(request)
}

func testPNG() []byte {
	return []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
}

func TestDiagramMediaAuthorizationMissingAndLicense(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	images := &fakeImageStore{files: map[string][]byte{"bench-start.png": testPNG()}}
	allow := true
	auth := mediaAuthorizerFunc(func(request MediaRequest) bool {
		return allow && request.Key == "barbell_bench_press"
	})
	media := NewDiagramMedia(env.catalog, images, auth)
	entry, ok, err := env.catalog.LookupCatalog(ctx, "barbell_bench_press")
	if err != nil || !ok {
		t.Fatalf("catalog entry: ok=%v err=%v", ok, err)
	}
	pack := media.Resolve(ctx, entry)
	if len(pack.Images) != 1 || pack.License.Attribution != "Example Muscle Atlas" {
		t.Fatalf("pack = %+v", pack)
	}
	image, err := media.Serve(ctx, MediaRequest{Key: entry.Key, Ref: "bench-start.png", Lang: "en"})
	if err != nil || image == nil || image.Mime != "image/png" || image.Data == "" {
		t.Fatalf("image=%+v err=%v", image, err)
	}
	if image.MaxAge == nil || *image.MaxAge != 300 {
		t.Fatalf("max age = %+v", image.MaxAge)
	}

	allow = false
	if denied := media.Resolve(ctx, entry); len(denied.Images) != 0 {
		t.Fatalf("unauthorized resolve = %+v", denied)
	}
	if _, err := media.Serve(ctx, MediaRequest{Key: entry.Key, Ref: "bench-start.png"}); !errors.Is(err, ErrMediaDenied) {
		t.Fatalf("unauthorized serve err = %v", err)
	}

	allow = true
	delete(images.files, "bench-start.png")
	if missing := media.Resolve(ctx, entry); len(missing.Images) != 0 {
		t.Fatalf("missing resolve = %+v", missing)
	}
	if _, err := media.Serve(ctx, MediaRequest{Key: entry.Key, Ref: "bench-start.png"}); !errors.Is(err, ErrMediaUnavailable) {
		t.Fatalf("missing serve err = %v", err)
	}
	for _, ref := range []string{"../secret.png", "/etc/passwd", "unknown.png", "bench-start.png/../x"} {
		if _, err := media.Serve(ctx, MediaRequest{Key: entry.Key, Ref: ref}); !errors.Is(err, ErrMediaUnavailable) {
			t.Fatalf("ref %q err = %v, want unavailable", ref, err)
		}
	}
}

func TestOfflineCatalogKeepsUserLinkAndPageDegrades(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	state := `{"page":"strength.exercise","exercise":"ex-bench"}`
	env.catalog.unavailable = true
	view := renderOK(t, ctx, env.strength, "en", state, healthapi.NoAccess)
	if hasComponentType(view, wire.ComponentImage) {
		t.Fatal("offline page rendered an image")
	}
	if !viewContains(view, "catalog link are kept") {
		t.Fatalf("offline reassurance missing: %+v", view)
	}
	stored, err := env.store.Exercise(ctx, "ex-bench")
	if err != nil || stored.CatalogKey != "barbell_bench_press" {
		t.Fatalf("link lost offline: %+v err=%v", stored, err)
	}

	images := &fakeImageStore{files: map[string][]byte{"bench-start.png": testPNG()}}
	env.strength.media = NewDiagramMedia(env.catalog, images, mediaAuthorizerFunc(func(MediaRequest) bool { return true }))
	env.catalog.unavailable = false
	view = renderOK(t, ctx, env.strength, "en", state, healthapi.NoAccess)
	if !hasComponentType(view, wire.ComponentImage) {
		t.Fatal("authorized available image missing")
	}
	if !viewContains(view, "Example Muscle Atlas") || !viewContains(view, "Media license and source") {
		t.Fatal("media attribution/license missing")
	}
	licenseLink := false
	for _, section := range view.Sections {
		for _, component := range section.Items {
			if component.Type == "link" && component.URL == "https://example.com/atlas/license" {
				licenseLink = true
			}
		}
	}
	if !licenseLink {
		t.Fatal("license source link missing")
	}

	env.strength.media = NewDiagramMedia(env.catalog, images, mediaAuthorizerFunc(func(MediaRequest) bool { return false }))
	view = renderOK(t, ctx, env.strength, "en", state, healthapi.NoAccess)
	if hasComponentType(view, wire.ComponentImage) {
		t.Fatal("denied media still rendered")
	}
	stored, _ = env.store.Exercise(ctx, "ex-bench")
	if stored.CatalogKey != "barbell_bench_press" {
		t.Fatal("media denial changed user link")
	}
}

func hasComponentType(view *wire.View, componentType string) bool {
	for _, section := range view.Sections {
		for _, component := range section.Items {
			if component.Type == componentType {
				return true
			}
		}
	}
	return false
}

func viewContains(view *wire.View, text string) bool {
	for _, section := range view.Sections {
		for _, component := range section.Items {
			for _, value := range []string{component.Text, component.Title, component.Subtitle, component.Value, component.Detail} {
				if strings.Contains(value, text) {
					return true
				}
			}
		}
	}
	return false
}
