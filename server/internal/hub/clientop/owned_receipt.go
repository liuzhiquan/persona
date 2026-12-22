package clientop

import "net/http"

// OwnedReceipt binds a receipt and its relay to one resolved manager. owner answers routing errors and returns the
// selected id; withManager puts it on the request for both receipt digest and forwarding. The receipt wrapper is
// supplied by the Hub because its store and operation kinds stay there.
func OwnedReceipt(
	owner func(http.ResponseWriter, *http.Request) (string, bool),
	withManager func(*http.Request, string) *http.Request,
	receipt func(http.HandlerFunc) http.HandlerFunc,
	forward http.HandlerFunc,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := owner(w, r)
		if !ok {
			return
		}
		receipt(forward)(w, withManager(r, id))
	}
}
