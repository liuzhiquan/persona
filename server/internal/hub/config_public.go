package hub

import (
	"time"

	"github.com/nwverse/persona/server/internal/link"
)

// PublicConfig is how the hub is reached from outside its LAN (docs/archive/redesign/hub-changes.md §1): the TLS listener,
// the addresses it hands out, and how it treats plaintext requests from the internet. Empty means the hub behaves
// as before: plaintext on Listen only.
type PublicConfig struct {
	TLSListen string   `json:"tls_listen,omitempty"`
	CertFile  string   `json:"cert_file,omitempty"`
	KeyFile   string   `json:"key_file,omitempty"`
	Advertise []string `json:"advertise,omitempty"`
	// LinkAdvertise names HTTPS endpoints that serve the hub's pinned certificate.
	LinkAdvertise []string `json:"link_advertise,omitempty"`
	// Nil means enabled, including when an older hub.json has no public section.
	AdvertiseIPv6 *bool `json:"advertise_ipv6,omitempty"`
	AdvertiseLAN  *bool `json:"advertise_lan,omitempty"`

	DDNS *DDNSConfig `json:"ddns,omitempty"`
}

// MeshConfig tunes the hub mesh (docs/server/mesh.md). The peers themselves and the group's center are in Postgres (paired in
// the admin page or with `personad hub peer add`), not here.
type MeshConfig struct {
	// Discovery: advertise this hub on the LAN over mDNS and list the hubs found there (default on). Docker's bridge
	// network does not pass multicast: there it finds nothing (network_mode: host does).
	Discovery *bool `json:"discovery,omitempty"`
	// PathSwitchSeconds: how long a better path to a computer must stay better before the center moves to it
	// (default 60; a broken path is left at once). Keeps a computer from flapping between two paths.
	PathSwitchSeconds int `json:"path_switch_seconds,omitempty"`
	// Plaintext: links to other hubs without TLS (ws://), only with the addresses listed (peer_plain.go,
	// docs/server/mesh.md "Plaintext links"). Off while Allow is empty.
	Plaintext MeshPlaintextConfig `json:"plaintext,omitzero"`
}

// MeshPlaintextConfig lets hubs pair and link over plain HTTP. Nothing on such a link is encrypted or pinned: only
// for networks where whoever can see the traffic is trusted.
type MeshPlaintextConfig struct {
	// Allow: what plaintext pairing and links may come from and go to (plainRules, peer_plain.go): "*", networks
	// ("192.0.2.0/24"), addresses ("192.0.2.7"), wildcard addresses ("192.0.2.*"), and for dialing only host
	// names ("hub.example.com", "*.example.com"). Everything else still needs TLS.
	Allow []string `json:"allow,omitempty"`
	// Advertise: http:// addresses the other hubs use to reach this one without TLS (into the pairing code and the
	// group's records, never to apps). A hub without a TLS listener also hands out its own plaintext addresses.
	Advertise []string `json:"advertise,omitempty"`
}

func (c MeshConfig) discovery() bool { return c.Discovery == nil || *c.Discovery }

func (c MeshConfig) pathSwitch() time.Duration { return secondsOr(c.PathSwitchSeconds, 60) }

// LinkConfig tunes the heartbeat with the computers' Persona Links (docs/operations/config.md, docs/operations/link.md "Heartbeat"): the hub's
// side of each link and its streams, the manager's side of the streams it opens to connectors (kind service), and
// Persona Link's own side, which the manager tells it. Links to other hubs (mesh) keep link.PingEvery / PingTimeout.
type LinkConfig struct {
	// PingSeconds: how often a ping goes out (default 10); PingTimeoutSeconds: how long its pong may take before the
	// link or stream is dropped (default 5). 1–600, more is taken as 600. On a slow link a ping waits behind the message
	// being written, so the timeout must outlast writing one (a 1 MiB chunk at 30 KB/s takes over 30 s).
	PingSeconds        int `json:"ping_seconds,omitempty"`
	PingTimeoutSeconds int `json:"ping_timeout_seconds,omitempty"`
}

// pingTimes is the heartbeat hub.json sets, the default for the one it leaves out; ok is false when it sets neither
// (and nothing about the heartbeat goes on the wire).
func (c LinkConfig) pingTimes() (every, timeout time.Duration, ok bool) {
	if c.PingSeconds <= 0 && c.PingTimeoutSeconds <= 0 {
		return 0, 0, false
	}
	return link.PingTimes(pingSecondsOr(c.PingSeconds, link.PingEvery),
		pingSecondsOr(c.PingTimeoutSeconds, link.PingTimeout))
}

// pingSecondsOr is n seconds, def when n is not set; past link.MaxPing it is MaxPing (and no overflow).
func pingSecondsOr(n int, def time.Duration) time.Duration {
	if n <= 0 {
		return def
	}
	return time.Duration(min(n, int(link.MaxPing/time.Second))) * time.Second
}
