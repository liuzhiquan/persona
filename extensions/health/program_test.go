package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestManifestIsReadOnlyAndDeclaresOnlyTheHomePage(t *testing.T) {
	var source map[string]any
	if err := json.Unmarshal(authorManifest, &source); err != nil {
		t.Fatal(err)
	}
	if source["id"] != "health" || source["publisher"] != "nwverse" || source["manifest_version"] != float64(1) {
		t.Fatalf("identity fields: %+v", source)
	}
	permissions, _ := source["permissions"].(map[string]any)
	if len(permissions) != 0 {
		t.Fatalf("package root requests permissions: %+v", permissions)
	}
	contributes, _ := source["contributes"].(map[string]any)
	if len(contributes) != 1 {
		t.Fatalf("contributions = %+v, want only ui.home", contributes)
	}
	ui, _ := contributes["ui"].([]any)
	if len(ui) != 1 {
		t.Fatalf("ui contributions = %+v", ui)
	}
	page, _ := ui[0].(map[string]any)
	if page["id"] != homeUI || page["placement"] != "nav_page" {
		t.Fatalf("home contribution = %+v", page)
	}
	for _, point := range []string{"mcp_tools", "shortcuts", "schedules", "tools", "device_relay", "app_endpoints"} {
		if _, exists := contributes[point]; exists {
			t.Fatalf("package root declares executable contribution %q", point)
		}
	}

	var packaged map[string]json.RawMessage
	if err := json.Unmarshal(manifest, &packaged); err != nil {
		t.Fatal(err)
	}
	if _, exists := packaged["icon"]; exists {
		t.Fatal("packaged runtime manifest must omit the source icon field")
	}
	var program extProgramInfo
	if err := json.Unmarshal(manifest, &program); err != nil {
		t.Fatal(err)
	}
	if program.ID != "health" || program.Version != "0.1.0" {
		t.Fatalf("program identity %+v", program)
	}
}

type extProgramInfo struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

func TestPackageTranslationsCoverEveryMessageAndManifestTitle(t *testing.T) {
	base := messages["en"]
	if len(base) == 0 {
		t.Fatal("no English messages")
	}
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		raw, err := os.ReadFile(filepath.Join("l10n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var translation struct {
			Name        string            `json:"name"`
			Description string            `json:"description"`
			UI          map[string]string `json:"ui"`
		}
		if err := json.Unmarshal(raw, &translation); err != nil {
			t.Fatal(err)
		}
		if translation.Name == "" || translation.Description == "" || translation.UI[homeUI] == "" {
			t.Fatalf("%s manifest translation is incomplete: %+v", lang, translation)
		}
		if len(messages[lang]) != len(base) {
			t.Fatalf("%s has %d message keys, English has %d", lang, len(messages[lang]), len(base))
		}
		for key := range base {
			if messages[lang][key] == "" {
				t.Fatalf("%s misses message %q", lang, key)
			}
		}
	}
}

func TestProtocolConformanceAndInstallRender(t *testing.T) {
	// Check performs the initialize handshake and renders every declared UI
	// contribution against the public wire contract.
	exttest.Check(t, manifest, exttest.Serve(t, Program()))

	host := exttest.StartWith(t, manifest, exttest.Serve(t, Program()), func(params *wire.InitializeParams) {
		params.Hub.Locale = "en"
	})
	var view wire.View
	err := host.Call("ui.render", wire.UIParams{
		Contribution: homeUI,
		Placement:    "nav_page",
		UIVersion:    6,
		Locale:       "en",
	}, &view)
	if err != nil {
		t.Fatalf("ui.render over protocol: %v", err)
	}
	if view.Title != "Health" || len(view.Sections) != 3 || !view.NoCache {
		t.Fatalf("home view over protocol: %+v", view)
	}
}

func TestDisableAndUninstallStopWithoutPackageState(t *testing.T) {
	dataDir := t.TempDir()
	run := exttest.Serve(t, Program())
	exttest.StartWith(t, manifest, run, func(params *wire.InitializeParams) {
		params.Hub.Locale = "en"
		if params.Extension != nil {
			params.Extension.DataDir = dataDir
		}
		if params.Plugin != nil {
			params.Plugin.DataDir = dataDir
		}
	})

	// The hub closes stdin when it disables or stops an extension. Uninstall
	// then removes the package; this root requested no storage, so neither
	// transition may leave files behind.
	if err := run.ToProgram.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	select {
	case err := <-run.Exited:
		if err != nil {
			t.Fatalf("program exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("program did not stop after the hub closed stdin")
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("package left state after disable/uninstall: %v", entries)
	}
}

func TestAttributedIconAndLicenseArePackaged(t *testing.T) {
	icon, err := os.ReadFile(filepath.Join("assets", "icon.png"))
	if err != nil {
		t.Fatal(err)
	}
	if len(icon) < 1024 || string(icon[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("icon is not a nonempty PNG: %d bytes", len(icon))
	}
	license, err := os.ReadFile(filepath.Join("assets", "LICENSE"))
	if err != nil {
		t.Fatal(err)
	}
	if len(license) == 0 {
		t.Fatal("empty icon license")
	}
}
