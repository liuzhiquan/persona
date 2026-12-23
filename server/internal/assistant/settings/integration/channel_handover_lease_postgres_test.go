package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/db"
)

type channelLeaseHub struct {
	*batchTestHub
	mu       sync.Mutex
	outbound []string
}

func newChannelLeaseHub() *channelLeaseHub {
	return &channelLeaseHub{batchTestHub: newBatchTestHub("en", false)}
}

func (h *channelLeaseHub) AppCall(ctx context.Context, call assistant.AppCall) (json.RawMessage, error) {
	if call.AppID == assistant.AppChannels && call.Method == assistant.ChannelsList {
		return json.Marshal(map[string]any{"channels": []channel.View{{
			ID: "examplechat", Kind: channel.KindIM, Source: channel.SourcePlugin, Enabled: true,
			Capabilities: channel.Capabilities{Threads: true},
		}}})
	}
	h.mu.Lock()
	h.outbound = append(h.outbound, call.AppID+"."+call.Method)
	h.mu.Unlock()
	return json.RawMessage(`{}`), nil
}

func (h *channelLeaseHub) DeviceCall(ctx context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	h.mu.Lock()
	h.outbound = append(h.outbound, "device."+call.Method)
	h.mu.Unlock()
	return h.batchTestHub.DeviceCall(ctx, call)
}

func (h *channelLeaseHub) outboundCalls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.outbound...)
}

func newChannelLeaseService(t *testing.T, d *db.DB, hub assistant.Hub) *assistant.Service {
	t.Helper()
	return assistant.New(assistant.Options{
		Hub: hub, Store: func() assistant.Store { return d }, Build: "channel-lease-test", Logf: t.Logf,
	})
}

func channelLeaseRequest(t *testing.T) assistant.ChannelReceive {
	t.Helper()
	raw, err := json.Marshal(channel.Message{
		ID: "lease-message", Text: "hello", ChatID: "chat", ChatKind: channel.ChatKindGroup,
		TopicID: "topic", Thread: "topic",
	})
	if err != nil {
		t.Fatal(err)
	}
	return assistant.ChannelReceive{Channel: "examplechat", Message: raw}
}

func seedChannelState(t *testing.T, d *db.DB) map[string]any {
	t.Helper()
	ctx := t.Context()
	if err := d.PutSetting(ctx, "channels.state", map[string]any{
		"seen": map[string]any{"examplechat": []string{"before"}},
	}); err != nil {
		t.Fatalf("seed channels.state: %v", err)
	}
	var before map[string]any
	if ok, err := d.Setting(ctx, "channels.state", &before); err != nil || !ok {
		t.Fatalf("read seeded channels.state: ok=%v err=%v", ok, err)
	}
	return before
}

func assertChannelStateUnchanged(t *testing.T, d *db.DB, before map[string]any) {
	t.Helper()
	ctx := t.Context()
	var after map[string]any
	if ok, err := d.Setting(ctx, "channels.state", &after); err != nil || !ok {
		t.Fatalf("read rolled-back channels.state: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("failed admission changed channels.state:\nbefore=%#v\nafter =%#v", before, after)
	}
	var prefs map[string]any
	if ok, err := d.Setting(ctx, "channels", &prefs); err != nil {
		t.Fatalf("read rolled-back channel aliases: %v", err)
	} else if ok {
		t.Fatalf("failed admission left channel aliases: %#v", prefs)
	}
	rows, err := d.PendingChannelAdmissions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("failed admission left %d pending receipts", len(rows))
	}
}

func TestChannelAdmissionFencedWriterRollsBackAndDoesNotLaunch(t *testing.T) {
	for _, mode := range []string{"lost", "probation"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			d := openIntegrationManagerDB(t)
			lease, err := d.AcquireManagerWriterLease(ctx, "channel-"+mode, 30*time.Second)
			if err != nil || lease == nil {
				t.Fatalf("acquire lease: %+v %v", lease, err)
			}
			d.SetWriterLease(lease)
			before := seedChannelState(t, d)
			wantErr := db.ErrWriterLeaseLost
			if mode == "lost" {
				successor, err := d.TakeoverManagerWriterLease(ctx, "channel-successor", 30*time.Second)
				if err != nil || successor == nil {
					t.Fatalf("take over lease: %+v %v", successor, err)
				}
				// Simulate the old process: its pool still carries the superseded token.
				d.SetWriterLease(lease)
			} else {
				var epoch int64
				if err := d.QueryRow(ctx, `UPDATE manager_writer_leases SET probation = true
					WHERE lease_key = $1 RETURNING epoch`, db.ManagerWriterLeaseKey).Scan(&epoch); err != nil {
					t.Fatalf("enter probation: %v", err)
				}
				wantErr = db.ErrWriterLeaseProbation
			}

			hub := newChannelLeaseHub()
			svc := newChannelLeaseService(t, d, hub)
			req := channelLeaseRequest(t)
			for attempt := 1; attempt <= 2; attempt++ {
				err := svc.ChannelReceive(ctx, req)
				if err == nil || !strings.Contains(err.Error(), wantErr.Error()) {
					t.Fatalf("attempt %d error = %v, want %v", attempt, err, wantErr)
				}
			}
			// The second identical message must pass the in-memory seen check again. If the failed insert had
			// published its receipt or reservation state, it would be accepted as a duplicate without a DB write.
			assertChannelStateUnchanged(t, d, before)
			if calls := hub.outboundCalls(); len(calls) != 0 {
				t.Fatalf("a fenced admission launched delivery or outbound calls: %v", calls)
			}
		})
	}
}

func TestPendingChannelAdmissionsPostgresSequence(t *testing.T) {
	ctx := t.Context()
	d := openIntegrationManagerDB(t)
	lease, err := d.AcquireManagerWriterLease(ctx, "channel-pending", 30*time.Second)
	if err != nil || lease == nil {
		t.Fatalf("acquire lease: %+v %v", lease, err)
	}
	d.SetWriterLease(lease)
	var want []int64
	for i := range 3 {
		seq, err := d.InsertChannelAdmission(ctx, db.ChannelAdmission{
			ChannelAdmissionRef: db.ChannelAdmissionRef{Channel: "examplechat", Topic: "topic"},
			MessageID:           fmt.Sprintf("pending-%d", i), Payload: []byte(`{}`),
		}, nil)
		if err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
		want = append(want, seq)
	}
	rows, err := d.PendingChannelAdmissions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, row := range rows {
		if row.Channel != "examplechat" || row.Topic != "topic" {
			t.Fatalf("pending row changed identity: %+v", row)
		}
		got = append(got, row.Seq)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pending sequence = %v, want %v", got, want)
	}
}
