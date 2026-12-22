package models

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

const fallbackAttributionMessage = "composite fallback launcher selection"

type lockedFallbackAttributionBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedFallbackAttributionBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedFallbackAttributionBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureFallbackAttributionLogs(t *testing.T) *lockedFallbackAttributionBuffer {
	t.Helper()
	output := &lockedFallbackAttributionBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return output
}

type fallbackAttributionEntry struct {
	Level            string   `json:"level"`
	Message          string   `json:"msg"`
	Purpose          string   `json:"purpose"`
	Machine          string   `json:"machine"`
	FallbackLauncher string   `json:"fallback_launcher"`
	SelectedProvider string   `json:"selected_provider"`
	SelectedModel    string   `json:"selected_model"`
	SkippedTargets   []string `json:"skipped_targets"`
}

func decodedFallbackAttributionLogs(t *testing.T, output *lockedFallbackAttributionBuffer) []fallbackAttributionEntry {
	t.Helper()
	text := strings.TrimSpace(output.String())
	if text == "" {
		return nil
	}
	var entries []fallbackAttributionEntry
	for _, line := range strings.Split(text, "\n") {
		var entry fallbackAttributionEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode structured log %q: %v", line, err)
		}
		if entry.Message != fallbackAttributionMessage {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatalf("decode structured log fields %q: %v", line, err)
		}
		for _, key := range []string{"purpose", "machine", "fallback_launcher", "selected_provider", "selected_model", "skipped_targets"} {
			if _, ok := fields[key]; !ok {
				t.Errorf("structured log %q is missing field %q", line, key)
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

func newFallbackAttributionComponent(t *testing.T, stored ...StoredLauncher) *Component {
	t.Helper()
	f := newFakeHub().withMachine()
	f.ownModels = true
	f.launcherList = []proto.Launcher{
		{Name: "primary-cli", Agent: "codex", Model: "m-prim"},
		{Name: "backup-cli", Agent: "codex", Model: "m-back"},
	}
	s := newServiceOn(t, f, newMemStoreL3())
	putLaunchers(t, s, stored...)
	return s
}

func TestFallbackLauncherAttributionRecordsSkippedPrimary(t *testing.T) {
	output := captureFallbackAttributionLogs(t)
	ctx := context.Background()
	s := newFallbackAttributionComponent(t, StoredLauncher{ManagedLauncher: proto.ManagedLauncher{
		Name: "auto-code", Kind: proto.KindFallback,
		Fallbacks: []proto.FallbackTarget{
			{Provider: "launcher.primary-cli", Model: "m-prim", Effort: "high"},
			{Provider: "launcher.backup-cli", Model: "m-back", Effort: "medium"},
		},
	}})
	resets := time.Now().Add(time.Hour)
	s.RecordHealth(ctx, "server", "primary-cli", HealthResult{
		Ok: false, Kind: ErrKindUsageLimit, Err: "usage limit reached", ResetsAt: &resets,
	})

	chosen, handled, err := s.resolveFallbackLauncherBinding(ctx, PurposeAgent, "server", assistantwire.ModelBinding{Provider: "launcher.auto-code"})
	if err != nil || !handled {
		t.Fatalf("resolve fallback = handled %v, err %v; want handled with no error", handled, err)
	}
	if chosen.Provider != "launcher.backup-cli" || chosen.Model != "m-back" || chosen.Effort != "medium" {
		t.Fatalf("selected binding = %+v, want backup-cli / m-back / medium", chosen)
	}
	entries := decodedFallbackAttributionLogs(t, output)
	if len(entries) != 1 {
		t.Fatalf("attribution log count = %d, want 1: %+v", len(entries), entries)
	}
	entry := entries[0]
	if entry.Level != "INFO" || entry.Purpose != PurposeAgent || entry.Machine != "server" || entry.FallbackLauncher != "auto-code" {
		t.Errorf("attribution context = %+v", entry)
	}
	if entry.SelectedProvider != "launcher.backup-cli" || entry.SelectedModel != "m-back" {
		t.Errorf("selected target = %q / %q", entry.SelectedProvider, entry.SelectedModel)
	}
	wantSkipped := []string{"launcher.primary-cli/m-prim:launcher_unhealthy"}
	if !slices.Equal(entry.SkippedTargets, wantSkipped) {
		t.Errorf("skipped targets = %v, want %v", entry.SkippedTargets, wantSkipped)
	}
}

func TestFallbackLauncherAttributionQuietOnFirstTarget(t *testing.T) {
	output := captureFallbackAttributionLogs(t)
	s := newFallbackAttributionComponent(t, StoredLauncher{ManagedLauncher: proto.ManagedLauncher{
		Name: "auto-code", Kind: proto.KindFallback,
		Fallbacks: []proto.FallbackTarget{
			{Provider: "launcher.primary-cli", Model: "m-prim"},
			{Provider: "launcher.backup-cli", Model: "m-back"},
		},
	}})

	chosen, handled, err := s.resolveFallbackLauncherBinding(context.Background(), PurposeAgent, "server", assistantwire.ModelBinding{Provider: "launcher.auto-code"})
	if err != nil || !handled {
		t.Fatalf("resolve fallback = handled %v, err %v; want handled with no error", handled, err)
	}
	if chosen.Provider != "launcher.primary-cli" || chosen.Model != "m-prim" {
		t.Fatalf("selected binding = %+v, want primary-cli / m-prim", chosen)
	}
	if entries := decodedFallbackAttributionLogs(t, output); len(entries) != 0 {
		t.Fatalf("first-target hit emitted attribution logs: %+v", entries)
	}
}

func TestFallbackLauncherAttributionRecordsAllSkippedTargets(t *testing.T) {
	output := captureFallbackAttributionLogs(t)
	s := newFallbackAttributionComponent(t,
		StoredLauncher{ManagedLauncher: proto.ManagedLauncher{
			Name: "gw-chat", Kind: "api", API: "chat", BaseURL: "https://chat.example.test", Model: "m-chat",
		}},
		StoredLauncher{ManagedLauncher: proto.ManagedLauncher{
			Name: "auto-code", Kind: proto.KindFallback,
			Fallbacks: []proto.FallbackTarget{
				{Provider: "launcher.gw-chat", Model: "m-chat"},
				{Provider: "launcher.missing-cli", Model: "m-missing"},
			},
		}},
	)
	original := assistantwire.ModelBinding{Provider: "launcher.auto-code"}
	chosen, handled, err := s.resolveFallbackLauncherBinding(context.Background(), PurposeAgent, "server", original)
	if err == nil || !handled {
		t.Fatalf("resolve fallback = handled %v, err %v; want handled existing error", handled, err)
	}
	if chosen.Provider != original.Provider || chosen.Model != original.Model {
		t.Fatalf("failed resolution changed binding from %+v to %+v", original, chosen)
	}
	entries := decodedFallbackAttributionLogs(t, output)
	if len(entries) != 1 {
		t.Fatalf("attribution log count = %d, want 1: %+v", len(entries), entries)
	}
	entry := entries[0]
	if entry.Level != "WARN" || entry.Purpose != PurposeAgent || entry.Machine != "server" || entry.FallbackLauncher != "auto-code" {
		t.Errorf("attribution context = %+v", entry)
	}
	if entry.SelectedProvider != "" || entry.SelectedModel != "" {
		t.Errorf("failed selection reported a target = %q / %q", entry.SelectedProvider, entry.SelectedModel)
	}
	wantSkipped := []string{
		"launcher.gw-chat/m-chat:unsupported_api",
		"launcher.missing-cli/m-missing:missing_provider",
	}
	if !slices.Equal(entry.SkippedTargets, wantSkipped) {
		t.Errorf("skipped targets = %v, want %v", entry.SkippedTargets, wantSkipped)
	}
}
