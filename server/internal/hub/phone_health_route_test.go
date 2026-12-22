package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

func setDefaultManagerFeatures(h *Hub, features []string) {
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	if h.bus.current == nil {
		h.bus.current = map[string]*busConn{}
	}
	if features == nil {
		delete(h.bus.current, "assistant")
		return
	}
	h.bus.current["assistant"] = &busConn{presence: busPresence{ID: "assistant", Features: slices.Clone(features)}}
}
func connectPhoneWithOS(t *testing.T, h *Hub, device, name, platform, osName string, tools ...string) *client {
	t.Helper()
	c := &client{hub: h, device: "dev_" + device, role: roleFull, out: make(chan []byte, 16)}
	addTestClient(h, c)
	if osName != "" {
		hp := platform
		if platform == "ios" {
			hp = "ios-app"
		}
		hello, _ := json.Marshal(map[string]any{"type": "client_hello", "platform": hp, "version": "1.4.0+52", "os": map[string]any{"name": osName, "version": "26.0"}})
		h.onClientHello(c, hello)
		select {
		case <-c.out:
		default:
		}
	}
	reg, _ := json.Marshal(map[string]any{"type": "register_phone", "device_id": device, "device_name": name, "platform": platform, "tools": phoneToolsNamed(tools...)})
	h.onClientMessage(context.Background(), c, reg)
	waitHelloWrites(t, h)
	return c
}
func seedDeviceOS(h *Hub, credential, osName string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clientOS == nil {
		h.clientOS = map[string]string{}
	}
	h.clientOS[credential] = osName
}
func TestHealthToolRoutesToIOSAndSkipsMoreRecentIPadOS(t *testing.T) {
	for _, tool := range []string{"phone_health_summary", "phone_workouts_recent", "phone_workout_detail"} {
		t.Run(tool, func(t *testing.T) {
			h, _, _ := primaryPhoneHub(t, tool, "phone_device_info")
			iphone := connectPhoneWithOS(t, h, "iphone", "Test iPhone", "ios", "iOS", tool, "phone_device_info")
			ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", tool, "phone_device_info")
			h.onClientMessage(context.Background(), ipad, []byte(`{"type":"ping"}`))
			if h.phoneClient(tool) != iphone {
				t.Fatalf("phoneClient(%s) != iPhone", tool)
			}
			done := callPhoneAsync(h, tool, `{}`)
			answerPhoneCall(t, h, iphone, tool, `{"ok":true}`)
			if got := <-done; got.IsError || textOf(got) != `{"ok":true}` {
				t.Fatalf("result = %+v", got)
			}
			noCallTo(t, ipad)
		})
	}
}
func TestHealthToolWakesOfflineIOSAndNeverCallsConnectedIPadOS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _, sink := primaryPhoneHub(t, "phone_health_summary", "phone_workouts_recent", "phone_device_info")
		seedDeviceOS(h, "dev_iphone", "iOS")
		ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", "phone_health_summary", "phone_device_info")
		done := callPhoneAsync(h, "phone_health_summary", `{}`)
		synctest.Wait()
		if sink.count("iphone", "background", "") != 1 || sink.count("ipad", "background", "") != 0 {
			t.Fatalf("pushes iphone=%d ipad=%d", sink.count("iphone", "background", ""), sink.count("ipad", "background", ""))
		}
		noCallTo(t, ipad)
		iphone := connectPhoneWithOS(t, h, "iphone", "Test iPhone", "ios", "iOS", "phone_health_summary", "phone_device_info")
		answerPhoneCall(t, h, iphone, "phone_health_summary", `{"days":[]}`)
		if got := <-done; got.IsError || textOf(got) != `{"days":[]}` {
			t.Fatalf("result = %+v", got)
		}
		noCallTo(t, ipad)
	})
}

func TestHealthToolReportsIOSWakeFailureInsteadOfIPadNotOffered(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ipadTools []string
	}{
		{"iPad online without health tools", []string{"phone_device_info"}},
		{"older iPad online falsely offering health tools", []string{"phone_device_info", "phone_health_summary"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, _, sink := primaryPhoneHub(t, "phone_health_summary", "phone_device_info")
				seedDeviceOS(h, "dev_iphone", "iOS")
				ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", tc.ipadTools...)
				start := time.Now()
				got := h.callPhone(t.Context(), "phone_health_summary", nil)
				text := textOf(got)
				if time.Since(start) < 20*time.Second || !got.IsError || text != phoneNotConnected || strings.Contains(text, "Test iPad") || strings.Contains(text, "turned off or not allowed") {
					t.Fatalf("result = %+v, want 20s wake + %q", got, phoneNotConnected)
				}
				synctest.Wait()
				if sink.count("iphone", "background", "") != 1 || sink.count("ipad", "background", "") != 0 {
					t.Fatalf("pushes iphone=%d ipad=%d", sink.count("iphone", "background", ""), sink.count("ipad", "background", ""))
				}
				noCallTo(t, ipad)
			})
		})
	}
}
func TestHealthToolReportsIOSOfflineWhenPushUnavailableBesideOnlineIPad(t *testing.T) {
	h, _, _ := primaryPhoneHub(t, "phone_device_info")
	h.push.relay, h.push.devices = nil, map[string]Device{}
	seedDeviceOS(h, "dev_iphone", "iOS")
	ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", "phone_device_info")
	if got := h.callPhone(context.Background(), "phone_health_summary", nil); !got.IsError || textOf(got) != phoneNotConnected {
		t.Fatalf("result = %+v, want %q", got, phoneNotConnected)
	}
	noCallTo(t, ipad)
}
func TestHealthToolOnlyIPadConnectedReturnsNoIOSDeviceHint(t *testing.T) {
	for _, tool := range []string{"phone_health_summary", "phone_workouts_recent", "phone_workout_detail", "phone_health_request_access"} {
		t.Run(tool, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, _, sink := primaryPhoneHub(t, "phone_device_info")
				h.mu.Lock()
				delete(h.phoneTools, "iphone")
				h.mu.Unlock()
				ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", "phone_device_info", tool)
				start := time.Now()
				got := h.callPhone(t.Context(), tool, nil)
				want := prompts.RenderPhoneHealthNoIOSDevice(prompts.PhoneHealthNoIOSDevice{Device: "Test iPad", Tool: tool})
				if time.Since(start) != 0 || !got.IsError || textOf(got) != want {
					t.Fatalf("result = %+v, want immediate %q", got, want)
				}
				synctest.Wait()
				if sink.count("iphone", "background", "")+sink.count("ipad", "background", "") != 0 {
					t.Fatal("unexpected wake push")
				}
				noCallTo(t, ipad)
			})
		})
	}
}
func TestHealthToolConnectedIOSWithoutHealthStillReportsNotOffered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _, sink := primaryPhoneHub(t, "phone_device_info")
		ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", "phone_device_info")
		iphone := connectPhoneWithOS(t, h, "iphone", "Test iPhone", "ios", "iOS", "phone_device_info")
		h.onClientMessage(context.Background(), ipad, []byte(`{"type":"ping"}`))
		start := time.Now()
		got := h.callPhone(t.Context(), "phone_health_summary", nil)
		want := prompts.RenderPhoneToolNotOffered(prompts.PhoneToolNotOffered{Device: "Test iPhone", Tool: "phone_health_summary"})
		if time.Since(start) != 0 || !got.IsError || textOf(got) != want {
			t.Fatalf("result = %+v, want immediate %q", got, want)
		}
		synctest.Wait()
		if sink.count("iphone", "background", "")+sink.count("ipad", "background", "") != 0 {
			t.Fatal("unexpected wake push")
		}
		noCallTo(t, iphone)
		noCallTo(t, ipad)
	})
}
func TestNonHealthToolsStillRouteToOnlyConnectedIPad(t *testing.T) {
	for _, tool := range []string{"phone_device_info", "phone_calendar_events", "phone_location_current"} {
		t.Run(tool, func(t *testing.T) {
			h, _, _ := primaryPhoneHub(t, tool)
			h.mu.Lock()
			delete(h.phoneTools, "iphone")
			h.mu.Unlock()
			ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", tool)
			done := callPhoneAsync(h, tool, `{}`)
			answerPhoneCall(t, h, ipad, tool, `{"device":"iPad"}`)
			if got := <-done; got.IsError || textOf(got) != `{"device":"iPad"}` {
				t.Fatalf("result = %+v", got)
			}
		})
	}
}
func TestHealthToolPrefersIOSOverAndroidWhenBothConnected(t *testing.T) {
	h, _, _ := primaryPhoneHub(t, "phone_health_summary")
	iphone := connectPhoneWithOS(t, h, "iphone", "Test iPhone", "ios", "iOS", "phone_health_summary")
	android := connectPhoneWithOS(t, h, "android", "Test Android", "android", "Android", "phone_health_summary")
	h.onClientMessage(context.Background(), android, []byte(`{"type":"ping"}`))
	if h.phoneClient("phone_health_summary") != iphone {
		t.Fatal("want iPhone over Android")
	}
	done := callPhoneAsync(h, "phone_health_summary", `{}`)
	answerPhoneCall(t, h, iphone, "phone_health_summary", `{"source":"ios"}`)
	if got := <-done; got.IsError || textOf(got) != `{"source":"ios"}` {
		t.Fatalf("result = %+v", got)
	}
	noCallTo(t, android)
	h.mu.Lock()
	delete(h.clients, iphone)
	h.mu.Unlock()
	done2 := callPhoneAsync(h, "phone_health_summary", `{}`)
	answerPhoneCall(t, h, android, "phone_health_summary", `{"source":"android"}`)
	if got := <-done2; got.IsError || textOf(got) != `{"source":"android"}` {
		t.Fatalf("result = %+v", got)
	}
}
func TestHealthToolSkipsIPadEvenWhenIPadIsPrimary(t *testing.T) {
	h, _, _ := primaryPhoneHub(t, "phone_health_summary")
	ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", "phone_health_summary")
	iphone := connectPhoneWithOS(t, h, "iphone", "Test iPhone", "ios", "iOS", "phone_health_summary")
	choosePrimary(h, "dev_ipad", "Test iPad")
	done := callPhoneAsync(h, "phone_health_summary", `{}`)
	answerPhoneCall(t, h, iphone, "phone_health_summary", `{"days":[]}`)
	if got := <-done; got.IsError {
		t.Fatalf("result = %+v", got)
	}
	noCallTo(t, ipad)
}
func TestPhoneToolListFiltersIPadHealthTools(t *testing.T) {
	h, _, _ := primaryPhoneHub(t, "phone_device_info")
	h.mu.Lock()
	delete(h.phoneTools, "iphone")
	h.mu.Unlock()
	connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", "phone_device_info", "phone_health_summary", "phone_workouts_recent", "phone_workout_detail")
	listed := map[string]bool{}
	for _, tool := range h.phoneToolList() {
		listed[tool.Name] = true
	}
	if !listed["phone_device_info"] || listed["phone_health_summary"] || listed["phone_workouts_recent"] || listed["phone_workout_detail"] {
		t.Fatalf("phoneToolList = %v", listed)
	}
}
func TestHealthWriteQueueSkipsIPadOS(t *testing.T) {
	h, store, _ := primaryPhoneHub(t, "phone_health_write_sample")
	seedDeviceOS(h, "dev_iphone", "iOS")
	ipad := connectPhoneWithOS(t, h, "ipad", "Test iPad", "ios", "iPadOS", "phone_health_write_sample")
	got := h.callPhone(context.Background(), "phone_health_write_sample", json.RawMessage(`{"metric":"weight","value":70,"start":"2026-11-30T08:00:00Z","queue_if_offline":true}`))
	var receipt db.PhoneWrite
	if got.IsError || json.Unmarshal([]byte(textOf(got)), &receipt) != nil || receipt.State != "queued" {
		t.Fatalf("result = %+v", got)
	}
	h.deliverPhoneWrites(context.Background())
	noCallTo(t, ipad)
	if store.state(receipt.ID) != "queued" {
		t.Fatalf("state = %s", store.state(receipt.ID))
	}
	iphone := connectPhoneWithOS(t, h, "iphone", "Test iPhone", "ios", "iOS", "phone_health_write_sample")
	delivered := make(chan struct{})
	go func() { h.deliverPhoneWrites(context.Background()); close(delivered) }()
	answerPhoneCall(t, h, iphone, "phone_health_write_sample", `{"ok":true}`)
	<-delivered
	if store.state(receipt.ID) != "succeeded" {
		t.Fatalf("state = %s", store.state(receipt.ID))
	}
	noCallTo(t, ipad)
}
func TestPhoneHealthToolsFollowHealthModuleFlag(t *testing.T) {
	h, store := newTestHub(t), &primaryQueueStore{meshStore: newMeshStore()}
	h.store = store
	phone := connectPhoneWithOS(t, h, "iphone-1", "iPhone", "ios", "iOS", "phone_calendar_events", "phone_health_summary", "phone_health_write_sample", "phone_workouts_list")
	if _, err := store.EnqueuePhoneWrite(context.Background(), "pw_1", "phone_health_write_sample", json.RawMessage(`{"type":"water"}`)); err != nil {
		t.Fatal(err)
	}
	has := func(list []proto.Tool, name string) bool {
		return slices.ContainsFunc(list, func(x proto.Tool) bool { return x.Name == name })
	}
	checkOff := func(stage, qid string) {
		t.Helper()
		if tools := h.phoneToolList(); !has(tools, "phone_calendar_events") || has(tools, "phone_health_summary") || has(tools, "phone_workouts_list") {
			t.Fatalf("[%s] phoneToolList = %v", stage, tools)
		}
		if res := h.callPhone(context.Background(), "phone_health_summary", json.RawMessage(`{}`)); !res.IsError || !strings.Contains(strings.ToLower(textOf(res)), "disabled") {
			t.Fatalf("[%s] callPhone = %+v", stage, res)
		}
		h.deliverPhoneWrites(context.Background())
		if store.state(qid) != "queued" {
			t.Fatalf("[%s] queued write %s state=%s", stage, qid, store.state(qid))
		}
		noCallTo(t, phone)
	}
	checkOff("unconnected", "pw_1")
	setDefaultManagerFeatures(h, []string{"modules", "module.voice"})
	checkOff("disabled", "pw_1")
	hw := httptest.NewRecorder()
	h.routes().ServeHTTP(hw, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if hw.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health = %d", hw.Code)
	}
	setDefaultManagerFeatures(h, nil)
	checkOff("disconnected", "pw_1")
	setDefaultManagerFeatures(h, []string{"modules", "module.health"})
	if tools := h.phoneToolList(); !has(tools, "phone_health_summary") || !has(tools, "phone_workouts_list") {
		t.Fatalf("reconnected enabled tools = %v", tools)
	}
	done := make(chan struct{})
	go func() { h.deliverPhoneWrites(context.Background()); close(done) }()
	answerPhoneCall(t, h, phone, "phone_health_write_sample", `{"saved":true}`)
	<-done
	if store.state("pw_1") != "succeeded" {
		t.Fatalf("pw_1 state = %s, want succeeded", store.state("pw_1"))
	}
	setDefaultManagerFeatures(h, nil)
	_, _ = store.EnqueuePhoneWrite(context.Background(), "pw_2", "phone_health_write_sample", json.RawMessage(`{"type":"water"}`))
	checkOff("enabled-to-disconnected", "pw_2")
	setDefaultManagerFeatures(h, []string{"modules"})
	checkOff("enabled-to-disabled", "pw_2")
	setDefaultManagerFeatures(h, []string{"file_upload"})
	checkOff("older-without-modules", "pw_2")
}
