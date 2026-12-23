package nodekit

import (
	"context"
	"io"
	"net"
	"time"

	"github.com/nwverse/persona/server/internal/rpc"
)

// Streams is the node connection's stream multiplexer, as used by HTTP plugin relay.
type Streams interface {
	Open(id string) error
	Start(id string, c io.ReadWriteCloser)
}

// PluginDialHTTP connects a relayed HTTP stream to a live plugin's Unix socket.
func PluginDialHTTP(ctx context.Context, streams Streams, socket, streamID, plugin string) error {
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return &rpc.Error{Code: "not_running", Message: "plugin " + plugin + " is not answering on this computer"}
	}
	if err := streams.Open(streamID); err != nil {
		_ = c.Close()
		return err
	}
	streams.Start(streamID, c)
	return nil
}
