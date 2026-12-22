package netproxy

import (
	"errors"
	"net"
	"strings"
)

// ErrPlaintextLoopbackNoTLS rejects the switch without a TLS listener.
var ErrPlaintextLoopbackNoTLS = errors.New("security.plaintext_loopback_only needs public.tls_listen: without a TLS listener nothing but this machine could reach the hub")

// CheckPlaintextLoopbackOnly checks the switch against the TLS listener.
func CheckPlaintextLoopbackOnly(enabled bool, tlsListen string) error {
	if enabled && tlsListen == "" {
		return ErrPlaintextLoopbackNoTLS
	}
	return nil
}

// IsPagePath reports whether path serves the web app, not a credential-carrying API or manager install code.
func IsPagePath(path string) bool {
	return !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/i/")
}

// HostOnly returns a Host header without its port, IPv6 brackets removed.
func HostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
}
