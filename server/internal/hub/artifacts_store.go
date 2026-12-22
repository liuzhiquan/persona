package hub

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	artifactapp "github.com/nwverse/persona/server/internal/hub/artifacts/app"
	"github.com/nwverse/persona/server/internal/secretkey"
)

const artifactLinkSealInfo = "persona/artifacts/link-seal/v1"

var errArtifactLinkKeyUnavailable = errors.New("published link decryption key unavailable")

type artifactsRuntimeState struct {
	paused atomic.Bool

	ingress artifactrules.Ingress

	// state rate-limits the page storage and owner sign-in routes, separately from page opens (artifacts_state.go).
	state artifactrules.StateLimiter

	blobs   artifactapp.Blobs
	uploads artifactapp.Uploads
	views   artifactapp.Views
	pending artifactapp.Pending
}

func (h *Hub) artifactStore() (*db.DB, bool) {
	if s, ok := h.store.(*db.DB); ok && s != nil {
		return s, true
	}
	return nil, false
}

func (h *Hub) artifactDataDir() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.dir
}

func (h *Hub) artifactBlobQuota() artifactapp.BlobQuota {
	if s, ok := h.artifactStore(); ok {
		return s
	}
	return nil
}

func (h *Hub) artifactDraftOptions() artifactapp.DraftOptions {
	limits := h.artifactLimits()
	var cfg *ArtifactsConfig
	if h.cfg != nil {
		cfg = h.cfg.Artifacts
	}
	return artifactapp.DraftOptions{
		DataDir:                  h.artifactDataDir(),
		BundleLimits:             artifactBundleLimits(limits),
		MaxTotalHubBytes:         limits.MaxTotalHubBytes,
		MaxPendingDraftsPerOwner: limits.MaxPendingDraftsPerOwner,
		MaxVersionsPerSite:       limits.MaxVersionsPerSite,
		MaxActivePerOwner:        limits.MaxActivePerOwner,
		DefaultNetwork:           cfg.effectiveDefaultNetwork(),
		DefaultAllowDownloads:    cfg != nil && cfg.DefaultAllowDownloads,
		Mode:                     cfg.effectiveMode(),
		SecretScan:               cfg.secretScanEnabled(),
		Paused:                   h.artifacts.paused.Load,
		OriginConfigured:         h.artifactsOrigin() != "",
		ResolveOrigin:            h.resolveArtifactOriginDisplay,
		OpenLink:                 h.openArtifactLinkToken,
		SealLink:                 h.sealArtifactLinkToken,
		PublicURL:                h.artifactPublicURL,
		PreviewURL:               h.artifactPreviewURL,
	}
}

func deriveArtifactLinkKey(rawKey []byte) ([]byte, error) {
	if len(rawKey) != secretkey.Size {
		return nil, errArtifactLinkKeyUnavailable
	}
	return hkdf.Key(sha256.New, rawKey, nil, artifactLinkSealInfo, secretkey.Size)
}

// sealArtifactLinkToken encrypts a raw capability token with a dedicated 32-byte key
// derived from the hub's secret.key using HKDF-SHA256 ("persona/artifacts/link-seal/v1").
// It never encrypts with the raw secret.key directly.
func (h *Hub) sealArtifactLinkToken(plain string) (string, error) {
	var rawKey []byte
	var err error
	if h.cfg != nil && h.cfg.dir != "" {
		keyPath := filepath.Join(h.cfg.dir, "secret.key")
		rawKey, err = secretkey.ReadKey(keyPath)
		if errors.Is(err, os.ErrNotExist) {
			// Ensure secret.key exists on first write.
			rawKey, err = h.secretBox().Key()
		}
	} else {
		rawKey, err = h.secretBox().Key()
	}
	if err != nil {
		return "", err
	}
	derived, err := deriveArtifactLinkKey(rawKey)
	if err != nil {
		return "", err
	}
	return secretkey.SealWith(derived, plain)
}

// openArtifactLinkToken decrypts a stored capability token using the HKDF-derived key
// read from the hub's current secret.key on disk. When secret.key is missing, it does
// NOT recreate the file and returns errArtifactLinkKeyUnavailable.
func (h *Hub) openArtifactLinkToken(sealed string) (string, error) {
	if sealed == "" {
		return "", errArtifactLinkKeyUnavailable
	}
	var rawKey []byte
	var err error
	if h.cfg != nil && h.cfg.dir != "" {
		rawKey, err = secretkey.ReadKey(filepath.Join(h.cfg.dir, "secret.key"))
		if err != nil {
			return "", fmt.Errorf("%w: %v", errArtifactLinkKeyUnavailable, err)
		}
	} else {
		rawKey, err = h.secretBox().Key()
		if err != nil {
			return "", fmt.Errorf("%w: %v", errArtifactLinkKeyUnavailable, err)
		}
	}
	derived, err := deriveArtifactLinkKey(rawKey)
	if err != nil {
		return "", err
	}
	plain, err := secretkey.OpenWith(derived, sealed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errArtifactLinkKeyUnavailable, err)
	}
	return plain, nil
}

const artifactGlobalPauseSetting = "artifacts.global_pause"

type artifactPauseSetting struct {
	Paused    bool      `json:"paused"`
	Reason    string    `json:"reason,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	By        string    `json:"by,omitempty"`
}

func (h *Hub) loadArtifactPause(ctx context.Context) {
	if h.store == nil {
		return
	}
	var st artifactPauseSetting
	if ok, err := h.store.Setting(ctx, artifactGlobalPauseSetting, &st); err == nil && ok {
		h.artifacts.paused.Store(st.Paused)
	}
}

func (h *Hub) artifactsMaintenanceLoop(ctx context.Context) {
	viewTicker := time.NewTicker(20 * time.Second)
	gcTicker := time.NewTicker(10 * time.Minute)
	defer viewTicker.Stop()
	defer gcTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			h.flushArtifactViews(fctx)
			cancel()
			return
		case <-viewTicker.C:
			fctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			h.flushArtifactViews(fctx)
			cancel()
		case now := <-gcTicker.C:
			s, ok := h.artifactStore()
			if !ok {
				continue
			}
			gctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			deleted, err := s.SweepArtifactGarbage(gctx, now.UTC(), now.UTC().Add(-time.Hour))
			cancel()
			if err == nil {
				for _, sha := range deleted {
					h.artifacts.blobs.Remove(h.artifactDataDir(), sha)
				}
			}
			h.artifacts.uploads.Prune(now)
		}
	}
}

func (h *Hub) flushArtifactViews(ctx context.Context) {
	var store artifactapp.ViewStore
	if s, ok := h.artifactStore(); ok {
		store = s
	}
	h.artifacts.views.Flush(ctx, store)
}
