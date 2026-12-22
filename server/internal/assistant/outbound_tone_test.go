//go:build !assistant_shard || assistant_approvals_asks

package assistant

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/ai"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/ownerstyle"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestOutboundToneAdaptAvailabilityAndCircuitBreaker(t *testing.T) {
	fullHeaders := map[string]string{
		RoleHeader:                   roleFull,
		assistantwire.DeviceIDHeader: "dev_web_1",
	}
	payload := `{"text":"Example Owner will send it shortly.","from_identity":"bot","to_identity":"user","locale":"en"}`
	newOwnerHub := func() *fakeHub { f := newFakeHub(); f.hello.Owner = "Example Owner"; return f }

	t.Run("unconfigured model returns 503", func(t *testing.T) {
		f := newOwnerHub()
		s := newTestService(t, f)
		f.mu.Lock()
		f.hello.Models = assistantwire.HubModels{}
		f.mu.Unlock()
		rec, out := postToneAdapt(t, s, payload, fullHeaders)
		if rec.Code != http.StatusServiceUnavailable || out["code"] != assistantwire.CodeToneAdaptUnavailable {
			t.Fatalf("status=%d out=%v, want 503 %s", rec.Code, out, assistantwire.CodeToneAdaptUnavailable)
		}
	})

	t.Run("CLI launcher binding returns 503 without leaking half-open probe", func(t *testing.T) {
		f := newOwnerHub()
		f.hello.Models = assistantwire.HubModels{}
		s := newTestService(t, f)
		if err := s.models().SaveModel(t.Context(), ownerstyle.TonePurpose, models.ModelRecord{Binding: ModelBinding{Provider: "launcher.claude", Model: "sonnet"}}); err != nil {
			t.Fatal(err)
		}
		key := models.PurposeHealthKey{Purpose: ownerstyle.TonePurpose, Provider: "launcher.claude", Model: "sonnet"}
		s.models().PurposeHealthState().Mu.Lock()
		s.models().PurposeHealthState().Entries = map[models.PurposeHealthKey]*models.PurposeHealthEntry{
			key: {State: assistantwire.PurposeCircuitOpen, OpenUntil: time.Now().Add(-time.Minute)},
		}
		s.models().PurposeHealthState().Mu.Unlock()

		rec, out := postToneAdapt(t, s, payload, fullHeaders)
		if rec.Code != http.StatusServiceUnavailable || out["code"] != assistantwire.CodeToneAdaptUnavailable {
			t.Fatalf("status=%d out=%v, want 503 %s", rec.Code, out, assistantwire.CodeToneAdaptUnavailable)
		}
		s.models().PurposeHealthState().Mu.Lock()
		leaked := s.models().PurposeHealthState().Entries[key].Probing
		s.models().PurposeHealthState().Mu.Unlock()
		if leaked {
			t.Fatal("leaked half-open probe for CLI launcher binding")
		}
	})

	t.Run("upstream model error returns 503", func(t *testing.T) {
		f := newOwnerHub()
		s := newTestService(t, f)
		s.ownerstyle().UseToneModel(&fakeToneModel{fn: func(_ context.Context, _ ai.Request) (ai.Reply, error) {
			return ai.Reply{}, errors.New("upstream 502 bad gateway")
		}})
		rec, out := postToneAdapt(t, s, payload, fullHeaders)
		if rec.Code != http.StatusServiceUnavailable || out["code"] != assistantwire.CodeToneAdaptUnavailable {
			t.Fatalf("status=%d out=%v, want 503 %s", rec.Code, out, assistantwire.CodeToneAdaptUnavailable)
		}
	})

	t.Run("open circuit without fallback fails fast with 503 and zero upstream hits", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		f := newOwnerHub()
		s := newTestService(t, f)
		kp, _ := s.models().SealKey("k-primary")
		putLaunchers(t, s, models.StoredLauncher{
			KeySealed: kp,
			ManagedLauncher: proto.ManagedLauncher{
				Name: "tone-primary", Kind: "api", BaseURL: srv.URL, Model: "primary-model",
			},
		})
		if err := s.models().SaveModelRecord(t.Context(), ownerstyle.TonePurpose, 0, ModelBinding{Provider: "launcher.tone-primary", Model: "primary-model"}); err != nil {
			t.Fatal(err)
		}

		key := models.PurposeHealthKey{Purpose: ownerstyle.TonePurpose, Provider: "launcher.tone-primary", Model: "primary-model"}
		s.models().PurposeHealthState().Mu.Lock()
		s.models().PurposeHealthState().Entries = map[models.PurposeHealthKey]*models.PurposeHealthEntry{
			key: {
				Ring:      make([]bool, models.PurposeCircuitWindow),
				State:     assistantwire.PurposeCircuitOpen,
				OpenUntil: time.Now().Add(10 * time.Minute),
			},
		}
		s.models().PurposeHealthState().Mu.Unlock()

		rec, out := postToneAdapt(t, s, payload, fullHeaders)
		if rec.Code != http.StatusServiceUnavailable || out["code"] != assistantwire.CodeToneAdaptUnavailable {
			t.Fatalf("status=%d out=%v, want 503 %s", rec.Code, out, assistantwire.CodeToneAdaptUnavailable)
		}
		if hits.Load() != 0 {
			t.Fatalf("open circuit hit primary upstream %d times, want 0", hits.Load())
		}
	})

	t.Run("open circuit routes to healthy direct-API fallback and returns 200", func(t *testing.T) {
		var primaryHits, fallbackHits atomic.Int32
		primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			primaryHits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer primarySrv.Close()
		fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fallbackHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"fb-model","content":[{"type":"text","text":"I will send it shortly."}],"stop_reason":"end_turn"}`))
		}))
		defer fallbackSrv.Close()

		f := newOwnerHub()
		s := newTestService(t, f)
		kp, _ := s.models().SealKey("k-primary")
		kf, _ := s.models().SealKey("k-fb")
		putLaunchers(t, s,
			models.StoredLauncher{KeySealed: kp, ManagedLauncher: proto.ManagedLauncher{
				Name: "tone-primary", Kind: "api", BaseURL: primarySrv.URL, Model: "primary-model",
			}},
			models.StoredLauncher{KeySealed: kf, ManagedLauncher: proto.ManagedLauncher{
				Name: "tone-fb", Kind: "api", BaseURL: fallbackSrv.URL, Model: "fb-model",
			}},
		)
		if err := s.models().SaveModelRecord(t.Context(), ownerstyle.TonePurpose, 0, ModelBinding{Provider: "launcher.tone-primary", Model: "primary-model"}); err != nil {
			t.Fatal(err)
		}
		if err := s.store().PutSetting(t.Context(), models.PurposeFallbacksKey, map[string][]assistantwire.PurposeFallbackBinding{
			ownerstyle.TonePurpose: {{Provider: "launcher.tone-fb", Model: "fb-model"}},
		}); err != nil {
			t.Fatal(err)
		}

		key := models.PurposeHealthKey{Purpose: ownerstyle.TonePurpose, Provider: "launcher.tone-primary", Model: "primary-model"}
		s.models().PurposeHealthState().Mu.Lock()
		s.models().PurposeHealthState().Entries = map[models.PurposeHealthKey]*models.PurposeHealthEntry{
			key: {
				Ring:      make([]bool, models.PurposeCircuitWindow),
				State:     assistantwire.PurposeCircuitOpen,
				OpenUntil: time.Now().Add(10 * time.Minute),
			},
		}
		s.models().PurposeHealthState().Mu.Unlock()

		rec, out := postToneAdapt(t, s, payload, fullHeaders)
		if rec.Code != http.StatusOK || out["text"] != "I will send it shortly." {
			t.Fatalf("fallback status=%d out=%v", rec.Code, out)
		}
		if primaryHits.Load() != 0 || fallbackHits.Load() != 1 {
			t.Fatalf("hits primary=%d fallback=%d, want 0 and 1", primaryHits.Load(), fallbackHits.Load())
		}
	})
}

// A send of a tone adaptation's text as it came back names the card the adaptation wrote it with, not the card of the
// conversation that wrote the draft (#28985); the adaptation's model resolves its card at the tone_adapt surface.
func TestToneAdaptedSendNamesTheAdaptationsCard(t *testing.T) {
	h, st, _, _ := outboundTestHub(t)
	draft, adapted := "Persona can review the release plan for next week and share what it thinks about the rollout order before the Friday meeting.",
		"I can review the release plan for next week and share what I think about the rollout order before the Friday meeting."
	if err := st.PutSetting(context.Background(), outboundIdentityKey, "user"); err != nil {
		t.Fatal(err)
	}
	h.Service.tonecards().Spoke("s1", proto.ToneCardRef{ID: "tc_00000000000000e1", Version: 2})
	h.Service.ownerstyle().SetTone(func(context.Context, assistantwire.TonePlace) assistantwire.ToneResolution {
		return assistantwire.ToneResolution{Card: &assistantwire.ToneCard{ID: "tc_00000000000000e3", Version: 4}, Block: `<tone-card name="mine">short</tone-card>`}
	})
	h.Service.ownerstyle().UseToneModel(&fakeToneModel{fn: func(context.Context, ai.Request) (ai.Reply, error) { return ai.Reply{Text: adapted}, nil }})
	card, done := startMessageSendCard(t, h.Service, "server", "s1", `{"channel":"larkcli","target":"oc_example_group","text":"`+draft+`","idempotency_key":"adapted"}`)
	if rec, out := postToneAdapt(t, h.Service, `{"text":"`+draft+`","from_identity":"bot","to_identity":"user","locale":"en"}`,
		map[string]string{RoleHeader: roleFull, assistantwire.DeviceIDHeader: "dev_web_1"}); rec.Code != http.StatusOK || out["text"] != adapted {
		t.Fatalf("adapt: %d %v", rec.Code, out)
	}
	yes := true
	if _, err := h.Service.Action(context.Background(), Action{Op: "answer", InteractionID: card.ID, Answer: standingJSON(t, proto.Resolution{Allow: &yes, EditedText: adapted})}); err != nil {
		t.Fatal(err)
	}
	if res := <-done; res.err != nil || len(st.audit) != 1 || st.audit[0].ToneCard != "tc_00000000000000e3" || st.audit[0].ToneCardVersion != 4 {
		t.Fatalf("sent %v: %+v", res.err, st.audit)
	}
}
