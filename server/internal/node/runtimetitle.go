package node

import (
	"github.com/nwverse/persona/server/internal/node/agentexec/runtimereg"
	"github.com/nwverse/persona/server/internal/proto"
)

// The Paseo title derivation and title-provenance rules live in
// node/agentexec/runtimereg/title.go; the pure prompt-title table moved with its
// tests to runtimereg. This wrapper keeps the node call site on the root name.

func runtimeTitleSource(s *proto.Session, m quickMeta) {
	runtimereg.TitleSource(s, m.first)
}
