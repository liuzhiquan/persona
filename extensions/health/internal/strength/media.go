package strength

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// LocalizedText carries catalog copy in the three supported languages. Empty
// values fall back to English and then to any populated language.
type LocalizedText struct {
	En     string
	Ja     string
	ZhHans string
}

// For returns the best value for a normalized language id.
func (t LocalizedText) For(lang string) string {
	switch lang {
	case "ja":
		if t.Ja != "" {
			return t.Ja
		}
	case "zh-Hans":
		if t.ZhHans != "" {
			return t.ZhHans
		}
	}
	if t.En != "" {
		return t.En
	}
	if t.ZhHans != "" {
		return t.ZhHans
	}
	return t.Ja
}

// AssetLicense is the attribution and notice that must stay with catalog
// imagery. NoticeURL is optional; when present it must be an https URL before
// the page renders it as a link.
type AssetLicense struct {
	SPDX        string
	Attribution string
	NoticeURL   string
}

// MediaAsset is one logical picture reference. Ref is an opaque catalog key,
// never a host filesystem path.
type MediaAsset struct {
	Ref    string
	Width  int
	Height int
}

// CatalogEntry is one public movement definition. User exercises keep their
// own names and aliases even when this entry is unavailable offline.
type CatalogEntry struct {
	Key          CatalogKey
	Name         LocalizedText
	Equipment    string
	Primary      []string
	Secondary    []string
	Instructions []LocalizedText
	Images       []MediaAsset
	License      AssetLicense
}

// Catalog is the read-only movement catalog. ErrUnavailable or a not-found
// result only removes catalog enrichment; it must never delete or unlink a
// user exercise.
type Catalog interface {
	LookupCatalog(ctx context.Context, key CatalogKey) (CatalogEntry, bool, error)
	SearchCatalog(ctx context.Context, query string, limit int) ([]CatalogEntry, error)
}

// MediaRequest binds an image to its catalog movement and viewer language.
// Authorizers can use it to enforce installation or entitlement checks.
type MediaRequest struct {
	Key  CatalogKey
	Ref  string
	Lang string
}

// MediaPack is the authorized, currently available media for one movement.
// Empty Images is a safe offline/unauthorized state, not an error.
type MediaPack struct {
	Images  []MediaAsset
	License AssetLicense
}

// Media is the page and ui.image boundary. Resolve is best-effort while drawing;
// Serve must re-check authorization before returning bytes.
type Media interface {
	Resolve(ctx context.Context, entry CatalogEntry) MediaPack
	Serve(ctx context.Context, request MediaRequest) (*wire.UIImage, error)
}

// ImageStore loads logical catalog image refs. Implementations own the mapping
// to the installed pack and verify their own digests.
type ImageStore interface {
	// Available reports whether the file is present without reading it all.
	Available(ctx context.Context, ref string) bool
	// Open returns an encoded image of at most 4 MiB.
	Open(ctx context.Context, ref string) ([]byte, error)
}

// MediaAuthorizer decides whether the current viewer may see a catalog image.
// A nil authorizer denies everything.
type MediaAuthorizer interface {
	AuthorizeMedia(ctx context.Context, request MediaRequest) bool
}

// DiagramMedia is the production-shaped Media implementation: it verifies that
// a requested ref belongs to the catalog entry, asks the authorizer on both
// resolve and serve, and returns bytes through the public ext.Image helper.
type DiagramMedia struct {
	catalog Catalog
	images  ImageStore
	auth    MediaAuthorizer
	maxAge  int
}

var _ Media = (*DiagramMedia)(nil)

// NewDiagramMedia constructs the diagram boundary. maxAge is clamped by
// ext.Image; zero uses a five-minute private cache lifetime.
func NewDiagramMedia(catalog Catalog, images ImageStore, auth MediaAuthorizer) *DiagramMedia {
	return &DiagramMedia{catalog: catalog, images: images, auth: auth, maxAge: 300}
}

// Resolve returns only authorized images that are present offline. Missing
// files and an unavailable catalog pack degrade to no pictures; the caller
// still renders the exercise and its preserved CatalogKey.
func (m *DiagramMedia) Resolve(ctx context.Context, entry CatalogEntry) MediaPack {
	pack := MediaPack{License: entry.License}
	if m == nil || m.images == nil {
		return pack
	}
	for _, asset := range entry.Images {
		if len(pack.Images) >= 2 {
			break
		}
		if !validMediaRef(asset.Ref) || !m.authorized(ctx, MediaRequest{Key: entry.Key, Ref: asset.Ref}) {
			continue
		}
		if !m.images.Available(ctx, asset.Ref) {
			continue
		}
		pack.Images = append(pack.Images, asset)
	}
	return pack
}

// Serve authorizes and loads one image. It never accepts a caller-supplied
// path or a ref that the catalog does not associate with the movement.
func (m *DiagramMedia) Serve(ctx context.Context, request MediaRequest) (*wire.UIImage, error) {
	if m == nil || m.catalog == nil || m.images == nil || !validMediaRef(request.Ref) {
		return nil, ErrMediaUnavailable
	}
	entry, ok, err := m.catalog.LookupCatalog(ctx, request.Key)
	if err != nil || !ok {
		return nil, ErrMediaUnavailable
	}
	known := false
	for _, asset := range entry.Images {
		if asset.Ref == request.Ref {
			known = true
			break
		}
	}
	if !known {
		return nil, ErrMediaUnavailable
	}
	if !m.authorized(ctx, request) {
		return nil, ErrMediaDenied
	}
	data, err := m.images.Open(ctx, request.Ref)
	if err != nil || len(data) == 0 || len(data) > 4<<20 {
		return nil, ErrMediaUnavailable
	}
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return nil, ErrMediaUnavailable
	}
	return ext.Image("", data, m.maxAge), nil
}

// ServeImage exposes the optional ui.image callback to the integration sheet.
// It re-checks catalog membership and authorization through the configured
// Media port and returns ErrMediaUnavailable when no media host is wired.
func (s *Strength) ServeImage(ctx context.Context, request MediaRequest) (*wire.UIImage, error) {
	if s.media == nil {
		return nil, ErrMediaUnavailable
	}
	return s.media.Serve(ctx, request)
}

func (m *DiagramMedia) authorized(ctx context.Context, request MediaRequest) bool {
	return m.auth != nil && m.auth.AuthorizeMedia(ctx, request)
}

func validMediaRef(ref string) bool {
	if ref == "" || len(ref) > 160 || strings.HasPrefix(ref, "/") || strings.ContainsRune(ref, '\\') {
		return false
	}
	for _, segment := range strings.Split(ref, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		for _, r := range segment {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
				continue
			}
			return false
		}
	}
	return true
}

func safeHTTPSURL(raw string) bool {
	if raw == "" || utf8.RuneCountInString(raw) > 2000 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil
}

// IsMediaUnavailable reports whether an image miss should be silent. It is
// useful to host adapters mapping errors to the ui.image method.
func IsMediaUnavailable(err error) bool { return errors.Is(err, ErrMediaUnavailable) }
