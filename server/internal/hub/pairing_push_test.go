package hub

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/apns"
)

func TestPairingPushToExistingDevice(t *testing.T) {
	h := newTestHub(t)
	h.store = newPairStore()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if json.NewDecoder(r.Body).Decode(&payload) == nil {
			select {
			case sent <- payload:
			default:
			}
		}
	}))
	t.Cleanup(srv.Close)
	h.push.direct = apns.NewWithKey(apnsConfig{KeyID: "K", TeamID: "T", Topic: "app.example"}, key)
	h.push.direct.Base = srv.URL
	h.push.devices["existing"] = Device{DeviceID: "existing", Name: "小王的手机", APNSToken: "example-token"}
	code, _ := call(t, h.routes(), "POST", "/api/v1/auth/tokens", h.cfg.Token, `{"name":"小王的新手机","kind":"phone"}`)
	if code != 200 {
		t.Fatalf("pair status %d", code)
	}
	select {
	case payload := <-sent:
		aps := payload["aps"].(map[string]any)
		alert := aps["alert"].(map[string]any)
		if alert["body"] != "有新设备配对：小王的新手机" {
			t.Fatal(alert)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pairing alert was not sent")
	}
}

// A device without a name is not named by its credential id in the receipt.
func TestComputerCodeReceiptNeverNamesTheCredential(t *testing.T) {
	h, f := testLive(t)
	h.notifyComputerCode(principal{ID: "cred_issuer"}, "mach_office")
	var p map[string]any
	if err := json.Unmarshal(f.calls(t, 1)[0].Body, &p); err != nil {
		t.Fatal(err)
	}
	aps := p["aps"].(map[string]any)
	body, _ := aps["alert"].(map[string]any)["body"].(string)
	if strings.Contains(body, "cred_issuer") || body == "" {
		t.Fatalf("alert body %q", body)
	}
	pair, _ := p["pair"].(map[string]any)
	if aps["category"] != pairCategoryReceipt || pair["kind"] != "computer_code" || pair["device_id"] != "cred_issuer" || pair["machine"] != "mach_office" {
		t.Fatalf("payload %v", p)
	}
}

// Through the relay the category and `pair` are sealed with the rest (the extension puts the category on the
// notification and keeps `pair` in userInfo); the relay sees neither the ids nor the category.
func TestRelayPairReceiptsAreSealed(t *testing.T) {
	h, f, priv := relayHub(t)
	h.notifyComputerCode(principal{ID: "cred_issuer", Name: "iPhone"}, "mach_office")
	h.notifyComputerJoining("mach_office")
	h.notifyPairing("iPad", "cred_new")
	got := f.wait(t, 3)
	byKind := map[string]map[string]any{}
	for _, r := range got {
		for _, leak := range []string{"cred_", "mach_", "pair_receipt", "computer_joining", "iPad", "iPhone"} {
			if bytes.Contains(r.Body, []byte(leak)) {
				t.Fatalf("relay saw %q: %s", leak, r.Body)
			}
		}
		p := opened(t, priv, r)
		pair, _ := p["pair"].(map[string]any)
		kind, _ := pair["kind"].(string)
		byKind[kind] = p
	}
	for kind, want := range map[string]struct {
		category string
		pair     map[string]any
	}{
		"computer_code":    {pairCategoryReceipt, map[string]any{"kind": "computer_code", "device_id": "cred_issuer", "machine": "mach_office"}},
		"computer_joining": {pairCategoryJoining, map[string]any{"kind": "computer_joining", "machine": "mach_office"}},
		"device":           {pairCategoryReceipt, map[string]any{"kind": "device", "device_id": "cred_new"}},
	} {
		p, ok := byKind[kind]
		if !ok {
			t.Fatalf("no %s push among %d", kind, len(got))
		}
		if cat := p["aps"].(map[string]any)["category"]; cat != want.category {
			t.Errorf("%s: category %v", kind, cat)
		}
		gotPair, _ := json.Marshal(p["pair"])
		wantPair, _ := json.Marshal(want.pair)
		if !bytes.Equal(gotPair, wantPair) {
			t.Errorf("%s: pair %s, want %s", kind, gotPair, wantPair)
		}
	}
}
