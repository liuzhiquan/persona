package nodekit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// PluginSpecSum identifies two starts of the same program and configuration. Renewal is not another start.
func PluginSpecSum(s proto.PluginNodeStart) string {
	s.LeaseSeconds = 0
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// PluginRevisionCurrent enforces the optional release fence on plugin.node.call. Empty requested fields keep old hubs
// working; a mismatch fails explicitly rather than letting an old program answer new behavior.
func PluginRevisionCurrent(version string, revision int64, p proto.PluginNodeCall) error {
	if p.ProgramMatches(version, revision) {
		return nil
	}
	return &rpc.Error{
		Code:    proto.CodeExtensionUpdateRequired,
		Message: "extension update required: the extension program on this computer is not the release the Hub requested; wait for its update to finish and try again",
	}
}
