package bus

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/devicewire"
)

// BodyStreamDial bounds dialing the relay a streamed request's body comes on (http.request_streamed, #6574).
const BodyStreamDial = 10 * time.Second

// StreamedBody is the body of an http.request_streamed: the relay s names, dialed with the manager's bus token (only
// the manager the request is for may take it), read whole into one buffer before the route runs.
func StreamedBody(ctx context.Context, hub, token string, client *http.Client, s *assistantwire.BodyStream) ([]byte, error) {
	if s == nil || s.ID == "" {
		return nil, errors.New("no body stream")
	}
	dctx, cancel := context.WithTimeout(ctx, BodyStreamDial)
	c, err := DialAt(dctx, hub, token, client, devicewire.RelayPath, url.Values{"id": {s.ID}}.Encode())
	cancel()
	if err != nil {
		return nil, err
	}
	return ReadBody(ctx, c, s.Size)
}
