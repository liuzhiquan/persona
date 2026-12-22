package voice

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// The form's upstream is custom, with its key; its owner and notes are the call's.
func TestMergeTheForm(t *testing.T) {
	c, err := Merge(Sources{
		Form: json.RawMessage(`{"url":"wss://live.example.com/v1/live","name":"GPT-Live","dialect":"codex","models":["gpt-live-1"],"input_rate":24000,"owner":"form owner","notes":"form notes"}`),
		Key:  "sk-form",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Providers) != 1 || c.Providers[0].ID != FormProvider {
		t.Fatalf("providers %+v", c.Providers)
	}
	f := c.Providers[0]
	if f.URL != "wss://live.example.com/v1/live" || f.Key != "sk-form" || f.Dialect != DialectCodex || f.Name != "GPT-Live" ||
		!slices.Equal(f.Models, []string{"gpt-live-1"}) || f.InputRate != 24000 || f.Tools != nil {
		t.Fatalf("the form's upstream %+v", f)
	}
	if c.Default != "" || c.Owner != "form owner" || c.Notes != "form notes" || c.Setup != "" || len(c.Warnings) != 0 {
		t.Fatalf("%+v", c)
	}
	cat := &catalog{cfg: &c}
	if p, model, err := cat.resolve(t.Context(), "custom/gpt-live-1"); err != nil || p.ID != FormProvider || model != "gpt-live-1" {
		t.Fatalf("custom/<model> goes to the form's upstream: %v %s %v", p, model, err)
	}
}

// A form holding providers is the old whole-config format: taken whole, with the built-in's checks; ssh is not a
// field the package has, and the fake dialect is refused.
func TestMergeTakesOldFormatWhole(t *testing.T) {
	c, err := Merge(Sources{Form: json.RawMessage(`{"providers":[{"id":"rt","url":"wss://rt.example.com/v1/live","key":"k","ssh":"jump"}],"default":"rt/m1","owner":"me"}`)})
	if err != nil || len(c.Providers) != 1 || c.Providers[0].URL != "wss://rt.example.com/v1/live" || c.Default != "rt/m1" || c.Owner != "me" || c.Setup != "" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := Merge(Sources{Form: json.RawMessage(`{"url":"wss://x.example.com/v1/live","dialect":"fake"}`), Key: "k"}); err == nil {
		t.Fatal("the form made a fake upstream")
	}
}

// The form's upstream is the only one, its default the default.
func TestMergeTheFormAlone(t *testing.T) {
	c, err := Merge(Sources{Form: json.RawMessage(`{"url":"wss://live.example.com/v1/live","dialect":"live","default_model":"m2"}`), Key: "k"})
	if err != nil || len(c.Providers) != 1 || c.Providers[0].defaultModel() != "m2" || c.Setup != "" {
		t.Fatalf("%+v %v", c, err)
	}
}

// No usable upstream is not an error: Setup says what is missing.
func TestMergeWithoutAnUpstream(t *testing.T) {
	for _, tc := range []struct {
		name  string
		s     Sources
		setup string
		warn  []string
	}{
		{"nothing", Sources{}, SetupURLAndKey, nil},
		{"the form's defaults only", Sources{Form: json.RawMessage(`{"name":"GPT-Live","dialect":"live"}`)}, SetupURLAndKey, nil},
		{"an address without its key", Sources{Form: json.RawMessage(`{"url":"wss://live.example.com/v1/live"}`)}, SetupKey, nil},
		{"a key without an address", Sources{Form: json.RawMessage(`{}`), Key: "k"}, SetupURL, nil},
	} {
		c, err := Merge(tc.s)
		if err != nil || len(c.Providers) != 0 || c.Setup != tc.setup || !slices.Equal(c.Warnings, tc.warn) || c.Default != "" {
			t.Errorf("%s: %+v %v", tc.name, c, err)
		}
	}
}

// A broken form refuses to start (the hub shows the extension's error).
func TestMergeRefusesBrokenSettings(t *testing.T) {
	for _, s := range []Sources{
		{Form: json.RawMessage(`{"url":"https://live.example.com"}`), Key: "k"},
		{Form: json.RawMessage(`{"url":"wss://live.example.com","models":["bad model"]}`), Key: "k"},
		{Form: json.RawMessage(`{"url":"wss://live.example.com","input_rate":8000}`), Key: "k"},
		{Form: json.RawMessage(`not json`)},
	} {
		if _, err := Merge(s); err == nil {
			t.Errorf("%s: no error", s.Form)
		}
	}
}

// FromSettings reads what initialize hands over: the settings form and the secrets key and tts_key.
func TestFromSettings(t *testing.T) {
	c, err := FromSettings(json.RawMessage(`{"url":"wss://live.example.com/v1/live","tts_url":"https://tts.example.com"}`),
		map[string]string{"key": "k", "tts_key": "tk"})
	if err != nil || len(c.Providers) != 1 || c.Providers[0].Key != "k" || c.TTSKey != "tk" {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err = FromSettings(nil, nil); err != nil || c.Setup != SetupURLAndKey {
		t.Fatalf("no settings: %+v %v", c, err)
	}
}

// Without an upstream the plugin runs: /health and /info answer, a conversation is refused with no_upstream.
func TestPluginWithoutAnUpstream(t *testing.T) {
	cfg, err := Merge(Sources{Form: json.RawMessage(`{"url":"wss://live.example.com/v1/live"}`)})
	if err != nil {
		t.Fatal(err)
	}
	pl := New(cfg, "http://127.0.0.1:1", "hubtoken", log.New(io.Discard, "", 0))
	srv := httptest.NewServer(pl.Handler())
	defer srv.Close()
	get := func(path string) (int, map[string]any) {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	if code, _ := get("/health"); code != http.StatusOK {
		t.Fatalf("health %d", code)
	}
	if code, info := get("/info"); code != http.StatusOK || info["protocol"] != float64(2) || info["setup"] != SetupKey || info["warnings"] != nil ||
		fmt.Sprint(info["features"]) != "[target runs asks resume suspend speak speech_gate meeting meeting_duplex hold dictation reply call playout]" {
		t.Fatalf("info %d %v", code, info)
	}
	if code, models := get("/models"); code != http.StatusOK || models["models"] == nil || len(models["models"].([]any)) != 0 {
		t.Fatalf("models %d %v", code, models)
	}
	if code, voices := get("/voices"); code != http.StatusServiceUnavailable || voices["code"] != codeNoUpstream {
		t.Fatalf("voices %d %v", code, voices)
	}
	a := dialApp(t, pl, map[string]any{"type": "start"})
	f := a.until(ofType("error"))
	if f["code"] != codeNoUpstream || f["fatal"] != true {
		t.Fatalf("%v", f)
	}
	if _, ok := <-a.frames; ok {
		t.Fatal("the conversation stays open")
	}
}

// The app's model is of an upstream no longer there: the default one, and a notice that is not fatal.
func TestModelOfAGoneUpstreamFallsBack(t *testing.T) {
	hub := newFakeHub(t)
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		if f["type"] == "session.start" {
			u.send(c, map[string]any{"type": "session.started", "session": map[string]any{}})
		}
	})
	pl := testPlugin(t, Config{Providers: []Provider{{ID: "rt", URL: up.url(), Key: "k", Models: []string{"m1"}}}}, hub.server(t))
	a := dialApp(t, pl, map[string]any{"type": "start", "model": "custom/gpt-live-1", "voice": "v_custom"})
	ready := a.until(ofType("ready"))
	if ready["model"] != "rt/m1" || ready["voice"] != nil {
		t.Fatalf("ready %v", ready)
	}
	f := a.until(ofType("error"))
	if f["code"] != codeModelUnavailable || f["fatal"] != false || !strings.Contains(f["message"].(string), "custom/gpt-live-1") {
		t.Fatalf("%v", f)
	}
	if start := up.next("session.start")["session"].(map[string]any); start["model"] != "m1" {
		t.Fatalf("session.start %v", start)
	}
}

// The OpenAI Realtime (/v1/realtime) dialect: the form's upstream speaks the realtimeWire dialect.
func TestRealtimeDialect(t *testing.T) {
	// OpenAI Realtime dialect (/v1/realtime, gpt-realtime).
	rtCfg, err := Merge(Sources{Form: json.RawMessage(`{"url":"wss://gw.example.com/v1/realtime","dialect":"realtime"}`), Key: "gw-key"})
	if err != nil || len(rtCfg.Providers) != 1 || rtCfg.Providers[0].Dialect != DialectRealtime || rtCfg.Providers[0].defaultModel() != "gpt-realtime" {
		t.Fatalf("Merge realtime dialect: %+v (%v)", rtCfg, err)
	}
	cat := &catalog{cfg: &rtCfg}
	models, def, err := cat.models(t.Context(), func(string, ...any) {})
	if err != nil || def != "custom/gpt-realtime" || len(models) != 2 {
		t.Fatalf("realtime models: %+v def=%q err=%v", models, def, err)
	}
	w := newWire(DialectRealtime)
	if u, err := w.url("wss://gw.example.com/v1/realtime", "gpt-realtime"); err != nil || u != "wss://gw.example.com/v1/realtime?model=gpt-realtime" {
		t.Fatalf("realtime wire url: %q (%v)", u, err)
	}
	if evs := w.decode([]byte(`{"type":"session.created"}`)); len(evs) != 1 || evs[0].kind != evStarted {
		t.Fatalf("realtime session.created: %+v", evs)
	}
}

// FromSettings consumes the host-supplied environment upstreams (hub.json, quota gateway, Volcengine Speech and
// DeepSeek Speech) through the built-in's Merge alongside the form's upstream, so the host can forward them to the
// package with the same env names the built-in uses.
func TestFromSettingsReadsHostUpstreams(t *testing.T) {
	gateway, ok := GatewayProviderFromConfig(json.RawMessage(`{"gateway_url":"https://gw.example.com/v1","key_kind":"api"}`), "Quota", "gk")
	if !ok {
		t.Fatal("gateway provider")
	}
	gatewayRaw, _ := json.Marshal(gateway)
	volc, ok := VolcProvider("Volcengine", "vk")
	if !ok {
		t.Fatal("volc provider")
	}
	volcRaw, _ := json.Marshal(volc)
	t.Setenv("PERSONA_VOICE_HUB_CONFIG", `{"providers":[{"id":"hubup","url":"wss://hub.example.com/v1/live","key":"hk","models":["hm"]}],"owner":"hub owner"}`)
	t.Setenv("PERSONA_VOICE_GATEWAY_CONFIG", string(gatewayRaw))
	t.Setenv("PERSONA_VOICE_VOLC_CONFIG", string(volcRaw))
	t.Setenv("PERSONA_VOICE_DEEPSEEK_CONFIG", `{"key":"dk","voice":"stella"}`)
	c, err := FromSettings(json.RawMessage(`{"url":"wss://form.example.com/v1/live","owner":"form owner"}`),
		map[string]string{"key": "fk", "stt_key": "sk", "tts_key": "tk"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Owner != "form owner" {
		t.Fatalf("owner %q, want the form's", c.Owner)
	}
	byID := map[string]Provider{}
	for _, p := range c.Providers {
		byID[p.ID] = p
	}
	for _, want := range []struct{ id, dialect, key string }{
		{"hubup", DialectLive, "hk"}, {FormProvider, DialectLive, "fk"},
		{GatewayProvider, DialectCodex, "gk"}, {VolcProviderID, DialectVolc, "vk"}, {DeepSeekProviderID, DialectPipeline, "dk"},
	} {
		p, ok := byID[want.id]
		if !ok || p.Dialect != want.dialect || p.Key != want.key {
			t.Errorf("provider %s: %+v (present %v), want dialect %s key %s", want.id, p, ok, want.dialect, want.key)
		}
	}
	if p := byID[DeepSeekProviderID]; p.STTFormat != SpeechFormatDeepSeek || p.TTSFormat != SpeechFormatDeepSeek || p.TTSDefaultVoice != "stella" {
		t.Errorf("deepseek provider %+v", p)
	}
	if p := byID[VolcProviderID]; p.ExternalTTS == nil || *p.ExternalTTS {
		t.Errorf("volc provider %+v: ExternalTTS must be false", p)
	}
}
