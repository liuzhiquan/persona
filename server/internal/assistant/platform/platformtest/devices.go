package platformtest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/link"
	"github.com/nwverse/persona/server/internal/proto"
)

// FakeDevices is the manager's own device layer: an inert computer "box" that records the node calls it got.
type FakeDevices struct{ calls []string }

// Hello accepts the node's hello.
func (f *FakeDevices) Hello(json.RawMessage) {}

// BusUp accepts the bus notification.
func (f *FakeDevices) BusUp() {}

// Request returns no response.
func (f *FakeDevices) Request(context.Context, string, json.RawMessage) (any, bool, error) {
	return nil, false, nil
}

// Event reports no interest.
func (f *FakeDevices) Event(string, json.RawMessage) bool { return false }

// Handler returns the next handler unchanged.
func (f *FakeDevices) Handler(next http.Handler) http.Handler { return next }

// Has reports whether id is the fixture's box.
func (f *FakeDevices) Has(id string) bool { return id == "box" }

// SetKeep accepts the session keep set.
func (f *FakeDevices) SetKeep(map[string][]string) {}

// CallNode records the call and answers with an empty JSON object.
func (f *FakeDevices) CallNode(_ context.Context, id, method string, _ json.RawMessage) (json.RawMessage, error) {
	f.calls = append(f.calls, id+" "+method)
	return json.RawMessage(`{"ok":true}`), nil
}

// MachineResources returns no sample.
func (f *FakeDevices) MachineResources(string) (*proto.Machine, *proto.MetricSample, *bool) {
	return nil, nil, nil
}

// List returns no machines.
func (f *FakeDevices) List() []devices.Summary { return nil }

// Summary returns no machine.
func (f *FakeDevices) Summary(string) (devices.Summary, bool) { return devices.Summary{}, false }

// ConnectedNodeIDs returns no node.
func (f *FakeDevices) ConnectedNodeIDs() []string { return nil }

// Canonical returns the id unchanged.
func (f *FakeDevices) Canonical(id string) string { return id }

// Sessions returns no sessions.
func (f *FakeDevices) Sessions(string) ([]proto.Session, bool) { return nil, false }

// AppendSessions keeps the destination unchanged.
func (f *FakeDevices) AppendSessions(dst []proto.Session, _ string) ([]proto.Session, bool) {
	return dst, false
}

// Shown returns no shown machine.
func (f *FakeDevices) Shown(string) (devices.Shown, bool) { return devices.Shown{}, false }

// SessionsWhere returns no sessions.
func (f *FakeDevices) SessionsWhere(string, func(*proto.Session) bool) ([]proto.Session, bool) {
	return nil, false
}

// Session returns no session.
func (f *FakeDevices) Session(string, string) (proto.Session, bool) { return proto.Session{}, false }

// Watched reports no watched session.
func (f *FakeDevices) Watched(string, string) bool { return false }

// ConnectedAt returns the zero time.
func (f *FakeDevices) ConnectedAt(string) time.Time { return time.Time{} }

// Usage returns an empty usage summary.
func (f *FakeDevices) Usage() assistantwire.UsageSummary { return assistantwire.UsageSummary{} }

// CapacitySnapshot returns an empty snapshot.
func (f *FakeDevices) CapacitySnapshot(context.Context) proto.CapacitySnapshot {
	return proto.CapacitySnapshot{}
}

// UsageAccounts returns no accounts.
func (f *FakeDevices) UsageAccounts(context.Context) []proto.UsageAccount { return nil }

// GatewayRetryAt returns the zero time.
func (f *FakeDevices) GatewayRetryAt(string, string, time.Time) time.Time { return time.Time{} }

// UsageGatewayAccounts returns no gateway accounts.
func (f *FakeDevices) UsageGatewayAccounts() proto.GatewayAccounts { return proto.GatewayAccounts{} }

// UsageGatewaySourceForURL reports no source.
func (f *FakeDevices) UsageGatewaySourceForURL(string) (string, bool) { return "", false }

// Follow accepts the follow request.
func (f *FakeDevices) Follow(context.Context, string, string, bool) error { return nil }

// SetAttention accepts the attention state.
func (f *FakeDevices) SetAttention(link.Attention) {}

// LinkRang reports no link range.
func (f *FakeDevices) LinkRang(context.Context, string, time.Duration) bool { return false }

// HeldMessages returns no held messages.
func (f *FakeDevices) HeldMessages(string, i18n.Lang) map[string][]proto.UndeliveredMessage {
	return nil
}

// HeldRetry reports nothing to retry.
func (f *FakeDevices) HeldRetry(context.Context, string, string) (bool, error) { return false, nil }

// HeldDelete reports nothing to delete.
func (f *FakeDevices) HeldDelete(context.Context, string, string) (bool, error) { return false, nil }

// AgentTransfer refuses transfers.
func (f *FakeDevices) AgentTransfer(context.Context, devices.AgentTransfer) (devices.AgentTransferResult, error) {
	return devices.AgentTransferResult{}, errors.New("no transfers here")
}
