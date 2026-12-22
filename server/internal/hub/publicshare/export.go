package publicshare

import (
	"context"
	"net/http"
)

// Exported facade used by the hub root's HTTP assembly and its white-box tests. Each method is the moved
// implementation under its original root name; helpers used only inside this package stay unexported.

func (s *Sharing) CaptureHumanSubmission(r *http.Request, text string) *http.Request {
	return s.captureHumanSubmission(r, text)
}
func (s *Sharing) CaptureOwnerAnswer(r *http.Request) *http.Request {
	return s.captureOwnerAnswer(r)
}
func (s *Sharing) ForwardShareManagement(w http.ResponseWriter, r *http.Request) {
	s.forwardShareManagement(w, r)
}
func (s *Sharing) ForwardSharePublic(w http.ResponseWriter, r *http.Request) {
	s.forwardSharePublic(w, r)
}
func (s *Sharing) ShareTransportError(w http.ResponseWriter, r *http.Request, status int, code string) {
	s.shareTransportError(w, r, status, code)
}
func (s *Sharing) SharingDispatcher(next http.Handler) http.Handler {
	return s.sharingDispatcher(next)
}
func (s *Sharing) CenterSharing(next http.Handler) http.Handler { return s.centerSharing(next) }
func (s *Sharing) SharingRoutes(api *http.ServeMux)             { s.sharingRoutes(api) }
func (s *Sharing) LoadSharingSite(ctx context.Context)          { s.loadSharingSite(ctx) }
func (s *Sharing) SharingSiteView(ctx context.Context, r *http.Request) SiteView {
	return s.sharingSiteView(ctx, r)
}
func (s *Sharing) SharingOriginTarget() (string, string, bool) { return s.sharingOriginTarget() }
func (s *Sharing) CheckSharingSite(raw string, r *http.Request) (string, string) {
	return s.checkSharingSite(raw, r)
}
func (s *Sharing) SharingSiteEditor(ctx context.Context, r *http.Request, enroll bool) (bool, string) {
	return s.sharingSiteEditor(ctx, r, enroll)
}
func (s *Sharing) SharingOrigin() string                 { return s.sharingOrigin() }
func (s *Sharing) PublicShareBuildExists() bool          { return s.publicShareBuildExists() }
func (s *Sharing) SharingDispatchTarget() (string, bool) { return s.sharingDispatchTarget() }
func (s *Sharing) DefaultSharingOrigin() string          { return s.defaultSharingOrigin() }
func (s *Sharing) LocalPublicShareOrigins() []string     { return s.localPublicShareOrigins() }
func (s *Sharing) ShareManagerState(id string) (bool, bool) {
	return s.shareManagerState(id)
}
func (s *Sharing) ShareManagerCapable(id string) bool { return s.shareManagerCapable(id) }
func (s *Sharing) AdminOverviewManagers(ctx context.Context, issuer string, labels map[string]string) []AdminOwnerManager {
	return s.adminOverviewManagers(ctx, issuer, labels)
}

// RetireShareMachine forwards the authority retirement.
func (s *Sharing) RetireShareMachine(ctx context.Context, id string) error {
	return s.retireShareMachine(ctx, id)
}
