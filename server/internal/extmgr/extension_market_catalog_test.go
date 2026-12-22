package extmgr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/update"
)

// GET /api/v1/extensions/-/catalog carries this build's edition and read-only catalog hints: the entry's kind and,
// for an extension pack, how many members it brings.
func TestCatalogEditionAndPackHints(t *testing.T) {
	h, phone, _ := marketHub(t)
	pack := declarativePackage(t, `{"manifest_version":1,"id":"example-pack","name":"Example Pack","version":"1.0.0",
		"extension_pack":[{"id":"member-a"},{"id":"member-b"}]}`)
	tool := declarativePackage(t, `{"manifest_version":1,"id":"example-tool","name":"Example Tool","version":"1.0.0",
		"contributes":{"providers":[{"id":"example-tool-provider","name":"Example Tool","base_url":"https://example.com"}]}}`)
	bundleMarketFixture(t, h, phone, map[string]string{"example-pack": pack, "example-tool": tool})

	code, out := call(t, h.routes(), "GET", "/api/v1/extensions/-/catalog", phone, "")
	if code != 200 {
		t.Fatalf("catalog: %d %v", code, out)
	}
	if got, want := out["edition"], string(update.ThisEdition); got != want {
		t.Fatalf("edition = %v, want %v", got, want)
	}
	if out["platform"] != extension.Platform() {
		t.Fatalf("platform = %v, want %v", out["platform"], extension.Platform())
	}
	if _, ok := out["markets"]; !ok {
		t.Fatalf("catalog has no markets: %v", out)
	}
	items, _ := out["extensions"].([]any)
	byID := map[string]map[string]any{}
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		byID[it["id"].(string)] = it
	}
	if item := byID["example-pack"]; item == nil || item["kind"] != "extension_pack" || item["pack_member_count"] != float64(2) {
		t.Fatalf("pack hints = %v", item)
	}
	if item := byID["example-tool"]; item == nil || item["kind"] != "providers" {
		t.Fatalf("tool hints = %v", item)
	} else if _, present := item["pack_member_count"]; present {
		t.Fatalf("non-pack carries pack_member_count: %v", item)
	}
}

// The catalog response serializes both edition values and keeps the legacy plugins key for the old path.
func TestCatalogResponseEditionSerialization(t *testing.T) {
	for _, edition := range []nodeproto.Edition{nodeproto.EditionFull, nodeproto.EditionCore} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/extensions/-/catalog", nil)
		raw, err := json.Marshal(newCatalogResponse(req, []any{}, []CatalogItem{}, edition))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if out["edition"] != string(edition) {
			t.Fatalf("edition = %v, want %q", out["edition"], edition)
		}
		if items, ok := out["extensions"].([]any); !ok || len(items) != 0 {
			t.Fatalf("extensions = %v, want empty list", out["extensions"])
		}
		if _, present := out["plugins"]; present {
			t.Fatalf("current path carries plugins: %v", out)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/-/catalog", nil)
	req = req.WithContext(context.WithValue(req.Context(), legacyExtensionsKey{}, true))
	raw, err := json.Marshal(newCatalogResponse(req, []any{}, []CatalogItem{}, nodeproto.EditionCore))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if items, ok := out["plugins"].([]any); !ok || len(items) != 0 {
		t.Fatalf("legacy plugins = %v, want empty list", out["plugins"])
	}
	if _, present := out["extensions"]; present {
		t.Fatalf("legacy path carries extensions: %v", out)
	}
	if out["edition"] != string(nodeproto.EditionCore) {
		t.Fatalf("legacy edition = %v", out["edition"])
	}
}
