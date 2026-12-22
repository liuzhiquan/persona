package hubapi

import (
	"time"
)

type Machine struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // local | ssh | tailcat | link
	Online   bool   `json:"online"`
	Error    string `json:"error,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	// Link: kind link, while the computer's persona-link is connected (docs/operations/link.md).
	Link *MachineLink `json:"link,omitempty"`
	// Transport is how the hub reaches it now: local | ssh | tailcat | link (empty while offline); Tailcat: it can be
	// reached over tailcat (an address is set); TailcatPath, over tailcat: direct (NAT traversal worked) | relay.
	Transport string `json:"transport,omitempty"`
	// Hub mesh (docs/server/mesh.md): the hub that connects to this machine (its owner), its name, the machine's own id
	// (~/.persona/machine-uid, empty for an old node or one never reached) and how the hub the client talks to gets
	// there. A hub without peers fills them in for its own machines too.
	HubID string `json:"hub_id,omitempty"`
}

// MachineLink is a live persona-link: its build, the hub URL it went to and since when.
type MachineLink struct {
	Version string    `json:"version,omitempty"`
	Since   time.Time `json:"since"`
}
