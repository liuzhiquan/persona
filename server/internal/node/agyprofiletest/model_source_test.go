package agyprofiletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type capturedAgyChannel struct {
	Channel struct {
		ID    string            `json:"id"`
		Scope string            `json:"scope"`
		Env   map[string]string `json:"env"`
	} `json:"channel"`
}

func TestAgyModelSourceSessionStartSendReuseAndEmptyAndLegacyCaps(t *testing.T) {
	var hdrMu sync.Mutex
	var gotRole, gotTodo, gotSession string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdrMu.Lock()
		gotRole = r.Header.Get(modelhttp.RoleHeader)
		gotTodo = r.Header.Get(modelhttp.TodoHeader)
		gotSession = r.Header.Get(modelhttp.SessionHeader)
		hdrMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer gw.Close()
	t.Setenv(modelhttp.SourceHostsEnv, "127.0.0.1")

	t.Run("channel_scope_supported_start_and_send_reuse_same_scope_and_rebind_session", func(t *testing.T) {
		hub, sock, cleanup := startResidentAgyPeer(t, nil)
		defer cleanup()

		workDir := filepath.Join(t.TempDir(), "work")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}

		if _, err := hubCallRaw(t, hub, "launchers.managed", map[string]any{
			"launchers": []proto.ManagedLauncher{
				{Name: "managed-agy-gw", Agent: "agy", BaseURL: gw.URL, APIKey: "fixture-key", Rev: "r1"},
			},
		}); err != nil {
			t.Fatalf("launchers.managed: %v", err)
		}

		const realSID = "agy-11111111-1111-1111-1111-111111111111"
		fr := dialFakeAgy(t, sock, map[string]any{"channel_scope": true, "input": true})
		fr.answer = func(method string, _ json.RawMessage) (any, error) {
			if method == "session.start" {
				sess := proto.Session{
					SessionID: realSID,
					Agent:     "agy",
					Launcher:  "managed-agy-gw",
					Cwd:       workDir,
					Status:    proto.StatusIdle,
				}
				_ = fr.peer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{sess}})
				return map[string]any{"session": sess}, nil
			}
			return map[string]any{"ok": true}, nil
		}

		// Turn 1: session.start without session_id but with task_agent model_source.
		if _, err := hubCallRaw(t, hub, "session.start", map[string]any{
			"cwd":          workDir,
			"launcher":     "managed-agy-gw",
			"host":         proto.HostAgy,
			"prompt":       "turn 1",
			"model_source": modelhttp.Source{Role: "task_agent", Todo: "todo_agy_scope"},
		}); err != nil {
			t.Fatalf("session.start: %v", err)
		}

		starts := fr.got("session.start")
		if len(starts) != 1 {
			t.Fatalf("expected 1 runtime session.start, got %d", len(starts))
		}
		var startCap capturedAgyChannel
		if err := json.Unmarshal(starts[0], &startCap); err != nil {
			t.Fatalf("unmarshal start channel: %v", err)
		}
		startURL := startCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"]
		if startCap.Channel.Scope == "" || !strings.HasPrefix(startURL, "http://127.0.0.1:") || !strings.Contains(startURL, "/p/") {
			t.Fatalf("session.start channel not proxied: scope=%q url=%q", startCap.Channel.Scope, startURL)
		}

		// Turn 2: session.send with the companion-assigned session ID must reuse the exact same scope and proxy URL.
		if _, err := hubCallRaw(t, hub, "session.send", map[string]any{
			"session_id":   realSID,
			"text":         "turn 2",
			"model_source": modelhttp.Source{Role: "task_agent", Todo: "todo_agy_scope", Session: realSID},
		}); err != nil {
			t.Fatalf("session.send: %v", err)
		}

		sends := fr.got("session.send")
		if len(sends) != 1 {
			t.Fatalf("expected 1 runtime session.send, got %d", len(sends))
		}
		var sendCap capturedAgyChannel
		if err := json.Unmarshal(sends[0], &sendCap); err != nil {
			t.Fatalf("unmarshal send channel: %v", err)
		}
		sendURL := sendCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"]
		if sendCap.Channel.Scope != startCap.Channel.Scope || sendURL != startURL {
			t.Fatalf("session.send drifted scope/url: start=(%q, %q) vs send=(%q, %q)",
				startCap.Channel.Scope, startURL, sendCap.Channel.Scope, sendURL)
		}

		// Requests sent through the proxy URL must carry the rebound final session ID as X-Persona-Session.
		resp, err := http.Get(startURL + "/v1beta/models")
		if err != nil {
			t.Fatalf("GET proxy url: %v", err)
		}
		_ = resp.Body.Close()
		hdrMu.Lock()
		rRole, rTodo, rSess := gotRole, gotTodo, gotSession
		hdrMu.Unlock()
		if rRole != "task_agent" || rTodo != "todo_agy_scope" || rSess != realSID {
			t.Fatalf("gateway headers = (%q, %q, %q), want (task_agent, todo_agy_scope, %s)", rRole, rTodo, rSess, realSID)
		}
	})

	t.Run("empty_model_source_does_not_fabricate_background", func(t *testing.T) {
		hub, sock, cleanup := startResidentAgyPeer(t, nil)
		defer cleanup()

		workDir := filepath.Join(t.TempDir(), "work-empty")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := hubCallRaw(t, hub, "launchers.managed", map[string]any{
			"launchers": []proto.ManagedLauncher{
				{Name: "managed-agy-gw", Agent: "agy", BaseURL: gw.URL, APIKey: "fixture-key", Rev: "r1"},
			},
		}); err != nil {
			t.Fatalf("launchers.managed: %v", err)
		}

		const realSID = "agy-22222222-2222-2222-2222-222222222222"
		fr := dialFakeAgy(t, sock, map[string]any{"channel_scope": true, "input": true})
		fr.answer = func(method string, _ json.RawMessage) (any, error) {
			if method == "session.start" {
				sess := proto.Session{
					SessionID: realSID,
					Agent:     "agy",
					Launcher:  "managed-agy-gw",
					Cwd:       workDir,
					Status:    proto.StatusIdle,
				}
				_ = fr.peer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{sess}})
				return map[string]any{"session": sess}, nil
			}
			return map[string]any{"ok": true}, nil
		}

		// Start with empty ModelSource must not rewrite channel or persist fake background attribution.
		if _, err := hubCallRaw(t, hub, "session.start", map[string]any{
			"cwd":      workDir,
			"launcher": "managed-agy-gw",
			"host":     proto.HostAgy,
			"prompt":   "plain interactive start",
		}); err != nil {
			t.Fatalf("session.start: %v", err)
		}
		var startCap capturedAgyChannel
		if err := json.Unmarshal(fr.got("session.start")[0], &startCap); err != nil {
			t.Fatal(err)
		}
		if startCap.Channel.Scope != "" || startCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"] != gw.URL {
			t.Fatalf("empty model_source mutated start channel: scope=%q url=%q", startCap.Channel.Scope, startCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"])
		}

		// Follow-up send must also see unproxied original URL (no persisted fake background source).
		if _, err := hubCallRaw(t, hub, "session.send", map[string]any{
			"session_id": realSID,
			"text":       "plain follow-up",
		}); err != nil {
			t.Fatalf("session.send: %v", err)
		}
		var sendCap capturedAgyChannel
		if err := json.Unmarshal(fr.got("session.send")[0], &sendCap); err != nil {
			t.Fatal(err)
		}
		if sendCap.Channel.Scope != "" || sendCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"] != gw.URL {
			t.Fatalf("empty model_source persisted fake attribution on follow-up send: scope=%q url=%q",
				sendCap.Channel.Scope, sendCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"])
		}
	})

	t.Run("legacy_companion_without_channel_scope_gets_zero_intervention", func(t *testing.T) {
		hub, sock, cleanup := startResidentAgyPeer(t, nil)
		defer cleanup()

		workDir := filepath.Join(t.TempDir(), "work-legacy")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := hubCallRaw(t, hub, "launchers.managed", map[string]any{
			"launchers": []proto.ManagedLauncher{
				{Name: "managed-agy-gw", Agent: "agy", BaseURL: gw.URL, APIKey: "fixture-key", Rev: "r1"},
			},
		}); err != nil {
			t.Fatalf("launchers.managed: %v", err)
		}

		const realSID = "agy-33333333-3333-3333-3333-333333333333"
		// Omit channel_scope from companion hello caps to simulate an older companion during rolling upgrade.
		fr := dialFakeAgy(t, sock, map[string]any{"input": true})
		fr.answer = func(method string, _ json.RawMessage) (any, error) {
			if method == "session.start" {
				return map[string]any{
					"session": proto.Session{
						SessionID: realSID,
						Agent:     "agy",
						Launcher:  "managed-agy-gw",
						Cwd:       workDir,
						Status:    proto.StatusIdle,
					},
				}, nil
			}
			return map[string]any{"ok": true}, nil
		}

		if _, err := hubCallRaw(t, hub, "session.start", map[string]any{
			"cwd":          workDir,
			"launcher":     "managed-agy-gw",
			"host":         proto.HostAgy,
			"prompt":       "legacy companion start",
			"model_source": modelhttp.Source{Role: "task_agent", Todo: "todo_legacy"},
		}); err != nil {
			t.Fatalf("session.start: %v", err)
		}
		var startCap capturedAgyChannel
		if err := json.Unmarshal(fr.got("session.start")[0], &startCap); err != nil {
			t.Fatal(err)
		}
		if startCap.Channel.Scope != "" || startCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"] != gw.URL {
			t.Fatalf("legacy companion without channel_scope was rewritten: scope=%q url=%q",
				startCap.Channel.Scope, startCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"])
		}
	})

	t.Run("assistant_new_session_rebinds_reuses_worker_releases_on_fail_and_check_resume_keeps_scope", func(t *testing.T) {
		hub, sock, cleanup := startResidentAgyPeer(t, nil)
		defer cleanup()

		workDir := filepath.Join(t.TempDir(), "work-assistant")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := hubCallRaw(t, hub, "launchers.managed", map[string]any{
			"launchers": []proto.ManagedLauncher{
				{Name: "managed-agy-gw", Agent: "agy", BaseURL: gw.URL, APIKey: "fixture-key", Rev: "r1"},
			},
		}); err != nil {
			t.Fatalf("launchers.managed: %v", err)
		}

		const realSID = "agy-44444444-4444-4444-4444-444444444444"
		var failStart bool
		var mu sync.Mutex
		var checkResumeRaw []json.RawMessage
		fr := dialFakeAgy(t, sock, map[string]any{"channel_scope": true, "assistant": true, "input": true})
		fr.answer = func(method string, params json.RawMessage) (any, error) {
			switch method {
			case "session.start":
				mu.Lock()
				shouldFail := failStart
				mu.Unlock()
				if shouldFail {
					return nil, errors.New("simulated assistant start failure")
				}
				sess := proto.Session{
					SessionID: realSID,
					Agent:     "agy",
					Launcher:  "managed-agy-gw",
					Cwd:       workDir,
					Status:    proto.StatusIdle,
					Assistant: true,
				}
				_ = fr.peer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{sess}})
				return map[string]any{"session": sess}, nil
			case "session.check_resume":
				mu.Lock()
				checkResumeRaw = append(checkResumeRaw, append(json.RawMessage(nil), params...))
				mu.Unlock()
				return map[string]any{"loaded_session": realSID}, nil
			default:
				return map[string]any{"ok": true}, nil
			}
		}

		// Turn 1: new Assistant AGY conversation with empty session_id.
		if _, err := hubCallRaw(t, hub, "assistant.send", map[string]any{
			"cwd":          workDir,
			"launcher":     "managed-agy-gw",
			"text":         "assistant turn 1",
			"model_source": modelhttp.Source{Role: "main"},
		}); err != nil {
			t.Fatalf("assistant.send turn 1: %v", err)
		}
		starts := fr.got("session.start")
		sends := fr.got("session.send")
		if len(starts) != 1 || len(sends) != 1 {
			t.Fatalf("after turn 1: starts=%d sends=%d, want 1 and 1", len(starts), len(sends))
		}
		var startCap, send1Cap capturedAgyChannel
		if err := json.Unmarshal(starts[0], &startCap); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(sends[0], &send1Cap); err != nil {
			t.Fatal(err)
		}
		startURL := startCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"]
		if startCap.Channel.Scope == "" || !strings.HasPrefix(startURL, "http://127.0.0.1:") || !strings.Contains(startURL, "/p/") {
			t.Fatalf("assistant session.start not proxied: scope=%q url=%q", startCap.Channel.Scope, startURL)
		}
		if send1Cap.Channel.Scope != startCap.Channel.Scope || send1Cap.Channel.Env["GOOGLE_GEMINI_BASE_URL"] != startURL {
			t.Fatalf("assistant turn 1 send drifted scope/url: start=(%q,%q) send1=(%q,%q)",
				startCap.Channel.Scope, startURL, send1Cap.Channel.Scope, send1Cap.Channel.Env["GOOGLE_GEMINI_BASE_URL"])
		}

		// Proxy request immediately after turn 1 must carry the rebound real session ID.
		resp, err := http.Get(startURL + "/v1beta/models")
		if err != nil {
			t.Fatalf("GET assistant proxy url: %v", err)
		}
		_ = resp.Body.Close()
		hdrMu.Lock()
		rRole, rSess := gotRole, gotSession
		hdrMu.Unlock()
		if rRole != "main" || rSess != realSID {
			t.Fatalf("assistant turn 1 headers = (%q, %q), want (main, %s)", rRole, rSess, realSID)
		}

		// Turn 2 (omitting model_source): must reuse the exact same scope & proxy URL (same ACP worker).
		if _, err := hubCallRaw(t, hub, "assistant.send", map[string]any{
			"session_id": realSID,
			"cwd":        workDir,
			"launcher":   "managed-agy-gw",
			"text":       "assistant turn 2",
		}); err != nil {
			t.Fatalf("assistant.send turn 2: %v", err)
		}
		sends = fr.got("session.send")
		if len(sends) != 2 {
			t.Fatalf("after turn 2: sends=%d, want 2", len(sends))
		}
		var send2Cap capturedAgyChannel
		if err := json.Unmarshal(sends[1], &send2Cap); err != nil {
			t.Fatal(err)
		}
		if send2Cap.Channel.Scope != startCap.Channel.Scope || send2Cap.Channel.Env["GOOGLE_GEMINI_BASE_URL"] != startURL {
			t.Fatalf("assistant turn 2 drifted scope/url (would spawn 2nd worker): turn1=(%q,%q) turn2=(%q,%q)",
				startCap.Channel.Scope, startURL, send2Cap.Channel.Scope, send2Cap.Channel.Env["GOOGLE_GEMINI_BASE_URL"])
		}

		// assistant.segment.check invokes canResumeAgy -> session.check_resume must carry the same scoped channel.
		segRaw, err := hubCallRaw(t, hub, "assistant.segment.check", map[string]any{
			"launcher":       "managed-agy-gw",
			"resume_session": realSID,
		})
		if err != nil {
			t.Fatalf("assistant.segment.check: %v", err)
		}
		var segRes struct {
			ResumeSession string `json:"resume_session"`
		}
		if err := json.Unmarshal(segRaw, &segRes); err != nil || segRes.ResumeSession != realSID {
			t.Fatalf("assistant.segment.check = %s (err=%v), want resume_session=%s", segRaw, err, realSID)
		}
		mu.Lock()
		checks := append([]json.RawMessage(nil), checkResumeRaw...)
		mu.Unlock()
		if len(checks) != 1 {
			t.Fatalf("expected 1 session.check_resume, got %d", len(checks))
		}
		var checkCap capturedAgyChannel
		if err := json.Unmarshal(checks[0], &checkCap); err != nil {
			t.Fatal(err)
		}
		if checkCap.Channel.Scope != startCap.Channel.Scope || checkCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"] != startURL {
			t.Fatalf("session.check_resume drifted scope/url: want=(%q,%q) got=(%q,%q)",
				startCap.Channel.Scope, startURL, checkCap.Channel.Scope, checkCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"])
		}

		// Failed assistant new-session start must release its provisional proxy scope.
		mu.Lock()
		failStart = true
		mu.Unlock()
		if _, err := hubCallRaw(t, hub, "assistant.send", map[string]any{
			"cwd":          workDir,
			"launcher":     "managed-agy-gw",
			"text":         "will fail",
			"model_source": modelhttp.Source{Role: "main"},
		}); err == nil {
			t.Fatal("expected assistant.send failure, got nil")
		}
		starts = fr.got("session.start")
		if len(starts) != 2 {
			t.Fatalf("expected 2 session.start calls, got %d", len(starts))
		}
		var failedCap capturedAgyChannel
		if err := json.Unmarshal(starts[1], &failedCap); err != nil {
			t.Fatal(err)
		}
		failedURL := failedCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"]
		if failedCap.Channel.Scope == "" || failedURL == "" {
			t.Fatalf("failed start had no provisional scope: %+v", failedCap)
		}
		failResp, err := http.Get(failedURL + "/v1beta/models")
		if err != nil {
			t.Fatalf("GET released proxy url: %v", err)
		}
		_ = failResp.Body.Close()
		if failResp.StatusCode != http.StatusNotFound {
			t.Fatalf("released provisional scope status = %d, want 404", failResp.StatusCode)
		}
	})

	t.Run("resume_persists_updated_model_source_for_followup_calls", func(t *testing.T) {
		hub, sock, cleanup := startResidentAgyPeer(t, nil)
		defer cleanup()

		workDir := filepath.Join(t.TempDir(), "work-resume")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := hubCallRaw(t, hub, "engine.use", map[string]any{"engine": proto.EnginePaseo}); err != nil {
			t.Fatalf("engine.use: %v", err)
		}
		if _, err := hubCallRaw(t, hub, "launchers.managed", map[string]any{
			"launchers": []proto.ManagedLauncher{
				{Name: "managed-agy-gw", Agent: "agy", BaseURL: gw.URL, APIKey: "fixture-key", Rev: "r1"},
			},
		}); err != nil {
			t.Fatalf("launchers.managed: %v", err)
		}

		const realSID = "55555555-5555-4555-8555-555555555555"
		var c net.Conn
		var dialErr error
		deadline := time.Now().Add(3 * time.Second)
		tick := time.NewTicker(15 * time.Millisecond)
		defer tick.Stop()
		for {
			c, dialErr = net.Dial("unix", sock)
			if dialErr == nil || !time.Now().Before(deadline) {
				break
			}
			<-tick.C
		}
		if dialErr != nil {
			t.Fatalf("dial %s: %v", sock, dialErr)
		}
		t.Cleanup(func() { _ = c.Close() })
		fr := &fakeAgyRuntime{conn: c, params: map[string][]json.RawMessage{}}
		fr.peer = rpc.New("paseo-agy-fake", c)
		fr.peer.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
			fr.mu.Lock()
			fr.params[method] = append(fr.params[method], params)
			fr.mu.Unlock()
			if method == "session.start" {
				sess := proto.Session{
					SessionID: realSID,
					Agent:     "agy",
					Launcher:  "managed-agy-gw",
					Cwd:       workDir,
					Status:    proto.StatusIdle,
				}
				_ = fr.peer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{sess}})
				return map[string]any{"session": sess}, nil
			}
			return map[string]any{"ok": true}, nil
		}
		go func() { _ = fr.peer.Serve(t.Context(), c) }()
		var helloOut map[string]any
		if err := fr.peer.Call(t.Context(), "runtime.hello", map[string]any{
			"runtime":  proto.EnginePaseo,
			"name":     "Paseo",
			"agent":    "agy",
			"launcher": "managed-agy-gw",
			"launchers": []map[string]any{{
				"name": "managed-agy-gw", "agent": "agy",
				"models": []map[string]any{{"id": "gemini-pro"}},
			}},
			"caps": map[string]any{"start": true, "send": true, "interrupt": true, "resume": true, "channel_scope": true, "input": true},
		}, &helloOut); err != nil {
			t.Fatalf("runtime.hello(paseo/agy): %v", err)
		}

		// Initial start with todo_v1.
		if _, err := hubCallRaw(t, hub, "session.start", map[string]any{
			"cwd":          workDir,
			"launcher":     "managed-agy-gw",
			"host":         proto.EnginePaseo,
			"prompt":       "initial",
			"model_source": modelhttp.Source{Role: "task_agent", Todo: "todo_v1"},
		}); err != nil {
			t.Fatalf("initial session.start: %v", err)
		}

		// Resume with updated todo_v2 must persist todo_v2 to node state.
		if _, err := hubCallRaw(t, hub, "session.start", map[string]any{
			"cwd":               workDir,
			"launcher":          "managed-agy-gw",
			"host":              proto.EnginePaseo,
			"resume_session_id": realSID,
			"model_source":      modelhttp.Source{Role: "task_agent", Todo: "todo_v2"},
		}); err != nil {
			t.Fatalf("resume session.start: %v", err)
		}
		starts := fr.got("session.start")
		if len(starts) != 2 {
			t.Fatalf("expected 2 session.start calls, got %d", len(starts))
		}
		var resumeCap capturedAgyChannel
		if err := json.Unmarshal(starts[1], &resumeCap); err != nil {
			t.Fatal(err)
		}
		resumeURL := resumeCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"]

		// Follow-up session.send without model_source must use the persisted todo_v2 scope.
		if _, err := hubCallRaw(t, hub, "session.send", map[string]any{
			"session_id": realSID,
			"text":       "after resume",
		}); err != nil {
			t.Fatalf("session.send after resume: %v", err)
		}
		sends := fr.got("session.send")
		if len(sends) != 1 {
			t.Fatalf("expected 1 session.send, got %d", len(sends))
		}
		var sendCap capturedAgyChannel
		if err := json.Unmarshal(sends[0], &sendCap); err != nil {
			t.Fatal(err)
		}
		if sendCap.Channel.Scope != resumeCap.Channel.Scope || sendCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"] != resumeURL {
			t.Fatalf("follow-up send after resume drifted: resume=(%q,%q) send=(%q,%q)",
				resumeCap.Channel.Scope, resumeURL, sendCap.Channel.Scope, sendCap.Channel.Env["GOOGLE_GEMINI_BASE_URL"])
		}
		resp, err := http.Get(resumeURL + "/v1beta/models")
		if err != nil {
			t.Fatalf("GET resumed proxy url: %v", err)
		}
		_ = resp.Body.Close()
		hdrMu.Lock()
		rRole, rTodo, rSess := gotRole, gotTodo, gotSession
		hdrMu.Unlock()
		if rRole != "task_agent" || rTodo != "todo_v2" || rSess != realSID {
			t.Fatalf("resumed headers = (%q, %q, %q), want (task_agent, todo_v2, %s)", rRole, rTodo, rSess, realSID)
		}
	})
}
