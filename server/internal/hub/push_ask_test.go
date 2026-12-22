//go:build !hub_shard || hub_push

package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/pushcrypto"
)

func TestDirectPushAsk(t *testing.T) {
	for _, huge := range []bool{false, true} {
		h, f := testLive(t)
		label := "complete option label"
		if huge {
			label = strings.Repeat("界", 1500)
		}
		h.push.notifyInteraction(pushAskCard(label, "second"), "computer")
		body := f.calls(t, 1)[0].Body
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil || len(body) > apnsMaxAlert {
			t.Fatalf("direct payload: %d bytes, %v", len(body), err)
		}
		ask, ok := out["ask"].(map[string]any)
		if ok == huge {
			t.Fatalf("direct ask presence (huge=%v): %v", huge, ask)
		}
		if !huge && !reflect.DeepEqual(ask["options"], []any{label, "second"}) {
			t.Fatalf("direct labels changed: %v", ask)
		}
	}
}

func TestRelayPushAskSealedAndFitted(t *testing.T) {
	for _, huge := range []bool{false, true} {
		h, f, priv := relayHub(t)
		label := "private option label"
		if huge {
			label = strings.Repeat("界", 1500)
		}
		ix := pushAskCard(label, "second private label")
		h.push.notifyInteraction(ix, "computer")
		r := f.wait(t, 1)[0]
		for _, secret := range []string{ix.Questions[0].Question, label, "second private label", `"multi_select"`, `"ask"`} {
			if bytes.Contains(r.Body, []byte(secret)) {
				t.Fatalf("relay leaked %q", secret)
			}
		}
		if len(r.Body) > apnsMaxAlert {
			t.Fatalf("relay payload exceeds APNs: %d bytes", len(r.Body))
		}
		out := opened(t, priv, r)
		ask, ok := out["ask"].(map[string]any)
		if ok == huge {
			t.Fatalf("decrypted ask presence (huge=%v): %v", huge, ask)
		}
		if !huge && (!reflect.DeepEqual(ask["options"], []any{label, "second private label"}) || ask["rev"] != askRev(ix.Questions[0])) {
			t.Fatalf("decrypted ask changed: %v", ask)
		}
	}
}

func TestRelayAskBudgetDoesNotChangeDirectPayload(t *testing.T) {
	h, _, priv := relayHub(t)
	d, _ := h.push.device("phone")
	payload := interactionPayloadIn(i18n.En, pushAskCard(strings.Repeat("x", 2800)), "computer")
	direct, err := fitAlert(payload, apnsMaxAlert)
	if err != nil || payload["ask"] == nil {
		t.Fatalf("ask should fit direct delivery: %v", err)
	}
	sealed, err := h.push.sealFor(d, payload)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := pushcrypto.Open(priv, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatal(err)
	}
	if out["ask"] != nil || out["interaction_id"] != "ix_ask" {
		t.Fatal("relay must drop ask to fit its smaller plaintext budget")
	}
	after, _ := json.Marshal(payload)
	if !bytes.Equal(direct, after) {
		t.Fatal("relay fitting mutated the payload shared with direct devices")
	}
}
