package devices

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type gzipCapturingNode struct {
	mu           sync.Mutex
	machine      *Machine
	expectedRaw  []byte
	beginParams  proto.NodeUpdateBeginParams
	beginCount   int
	wireBytes    []byte
	resumeOffset int64
	resumePrefix []byte
	confirms     int
}

func (n *gzipCapturingNode) handle(_ context.Context, method string, params json.RawMessage) (any, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch method {
	case "sessions.list":
		return map[string]any{"sessions": []proto.Session{}}, nil
	case "node.update.begin":
		var p proto.NodeUpdateBeginParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		n.beginParams = p
		n.beginCount++
		n.wireBytes = append([]byte(nil), n.resumePrefix...)
		return map[string]any{"id": "update-gzip-1", "offset": n.resumeOffset}, nil
	case "node.update.chunk":
		var p proto.NodeUpdateChunkParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if p.ID != "update-gzip-1" || p.Offset != int64(len(n.wireBytes)) {
			return nil, errors.New("wrong chunk offset or id")
		}
		n.wireBytes = append(n.wireBytes, p.Data...)
		return map[string]any{"offset": len(n.wireBytes)}, nil
	case "node.update.commit":
		n.machine.mu.Lock()
		n.machine.info.Version = "new-build"
		n.machine.mu.Unlock()
		return map[string]any{"accepted": true, "id": "update-gzip-1"}, nil
	case "node.update.confirm":
		n.confirms++
		return map[string]any{"ok": true}, nil
	case "node.update.abort":
		return map[string]any{"ok": true}, nil
	}
	return nil, errors.New("unexpected method " + method)
}

func setupGzipDeployFixture(t *testing.T, info proto.NodeInfo, expected []byte) (*Machine, *gzipCapturingNode, string) {
	t.Helper()
	h := newTestDevices(t)
	h.cfg.HubVersion = "new-build"
	m := newMachine(h, MachineConfig{ID: "gzip-node", Name: "Gzip node", Kind: kindLink})
	m.deployRetry = 10 * time.Millisecond
	m.online = true
	m.info = info
	h.addEntry(m)
	n := &gzipCapturingNode{machine: m, expectedRaw: expected}
	toNode, nodeIn := io.Pipe()
	toHub, hubIn := io.Pipe()
	m.peer = rpc.New("hub", nodeIn)
	nodePeer := rpc.New("node", hubIn)
	m.peer.OnEvent = m.onEvent
	nodePeer.OnRequest = n.handle
	ctx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	h.ctx = ctx
	h.mu.Unlock()
	t.Cleanup(func() { cancel(); toNode.Close(); toHub.Close() })
	go m.peer.Serve(ctx, toHub)
	go nodePeer.Serve(ctx, toNode)
	bin := filepath.Join(t.TempDir(), "personad-linux-amd64")
	if err := os.WriteFile(bin, expected, 0o755); err != nil {
		t.Fatal(err)
	}
	return m, n, bin
}

func TestLinkedDeployGzipNegotiationAndFallback(t *testing.T) {
	raw := bytes.Repeat([]byte("persona-executable-payload-block-0123456789"), 2048)
	rawSum := sha256.Sum256(raw)
	rawHex := hex.EncodeToString(rawSum[:])

	t.Run("advertises-gzip", func(t *testing.T) {
		info := proto.NodeInfo{
			OS: "linux", Arch: "amd64", Version: "old-build", NodeUpdate: true,
			Protocol:     nodeproto.Version,
			Capabilities: []string{nodeproto.Sessions, nodeproto.NodeUpdate, nodeproto.NodeUpdateGzip},
		}
		m, n, bin := setupGzipDeployFixture(t, info, raw)
		record := nodeDeployRecord{Target: "new-build", State: "queued"}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := m.performRPCDeployment(ctx, bin, &record); err != nil {
			t.Fatalf("performRPCDeployment(gzip): %v", err)
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.beginParams.Encoding != proto.NodeUpdateEncodingGzip {
			t.Fatalf("encoding = %q, want %q", n.beginParams.Encoding, proto.NodeUpdateEncodingGzip)
		}
		if n.beginParams.Size != int64(len(raw)) || n.beginParams.SHA256 != rawHex {
			t.Fatalf("uncompressed metadata mismatch: size=%d sha256=%s", n.beginParams.Size, n.beginParams.SHA256)
		}
		if len(n.wireBytes) < 2 || n.wireBytes[0] != 0x1f || n.wireBytes[1] != 0x8b {
			t.Fatalf("wire bytes do not start with gzip magic: %x", n.wireBytes[:min(len(n.wireBytes), 4)])
		}
		wireSum := sha256.Sum256(n.wireBytes)
		if n.beginParams.CompressedSize != int64(len(n.wireBytes)) || n.beginParams.CompressedSHA256 != hex.EncodeToString(wireSum[:]) {
			t.Fatalf("compressed metadata mismatch: got size=%d sha=%s, wire size=%d",
				n.beginParams.CompressedSize, n.beginParams.CompressedSHA256, len(n.wireBytes))
		}
		if len(n.wireBytes) >= len(raw) {
			t.Fatalf("expected compressed payload (%d) < raw (%d)", len(n.wireBytes), len(raw))
		}
		zr, err := gzip.NewReader(bytes.NewReader(n.wireBytes))
		if err != nil {
			t.Fatalf("gzip.NewReader: %v", err)
		}
		defer zr.Close()
		unpacked, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("gunzip: %v", err)
		}
		if !bytes.Equal(unpacked, raw) {
			t.Fatal("decompressed wire bytes do not match source binary")
		}
		if n.confirms != 1 {
			t.Fatalf("confirms = %d, want 1", n.confirms)
		}
	})

	for _, tc := range []struct {
		name string
		info proto.NodeInfo
	}{
		{
			name: "without-capability",
			info: proto.NodeInfo{
				OS: "linux", Arch: "amd64", Version: "old-build", NodeUpdate: true,
				Protocol:     nodeproto.Version,
				Capabilities: []string{nodeproto.Sessions, nodeproto.NodeUpdate},
			},
		},
		{
			name: "pre-handshake",
			info: proto.NodeInfo{
				OS: "linux", Arch: "amd64", Version: "old-build", NodeUpdate: true,
			},
		},
	} {
		t.Run("fallback-"+tc.name, func(t *testing.T) {
			m, n, bin := setupGzipDeployFixture(t, tc.info, raw)
			record := nodeDeployRecord{Target: "new-build", State: "queued"}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := m.performRPCDeployment(ctx, bin, &record); err != nil {
				t.Fatalf("performRPCDeployment(raw): %v", err)
			}
			n.mu.Lock()
			defer n.mu.Unlock()
			if n.beginParams.Encoding != "" || n.beginParams.CompressedSize != 0 || n.beginParams.CompressedSHA256 != "" {
				t.Fatalf("unexpected gzip fields on fallback: %+v", n.beginParams)
			}
			if !bytes.Equal(n.wireBytes, raw) {
				t.Fatal("fallback wire bytes do not match raw binary")
			}
		})
	}
}

func TestLinkedDeployGzipResumeOffset(t *testing.T) {
	raw := bytes.Repeat([]byte("resume-compressible-chunk-data-"), 4096)
	var pre bytes.Buffer
	zw, err := gzip.NewWriterLevel(&pre, 6)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	expectedGz := pre.Bytes()
	resumeAt := int64(len(expectedGz) / 2)

	info := proto.NodeInfo{
		OS: "linux", Arch: "amd64", Version: "old-build", NodeUpdate: true,
		Protocol:     nodeproto.Version,
		Capabilities: []string{nodeproto.Sessions, nodeproto.NodeUpdate, nodeproto.NodeUpdateGzip},
	}
	m, n, bin := setupGzipDeployFixture(t, info, raw)
	n.resumeOffset = resumeAt
	n.resumePrefix = append([]byte(nil), expectedGz[:resumeAt]...)

	record := nodeDeployRecord{Target: "new-build", State: "queued"}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := m.performRPCDeployment(ctx, bin, &record); err != nil {
		t.Fatalf("performRPCDeployment(gzip resume): %v", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if !bytes.Equal(n.wireBytes, expectedGz) {
		t.Fatalf("resumed gzip stream mismatch: got %d bytes, want %d bytes", len(n.wireBytes), len(expectedGz))
	}
}
