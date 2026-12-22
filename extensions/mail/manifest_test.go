package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The connector contribution and network grant are the existing Mail contract.
// Keep them exact while the built-in and packaged distributions coexist.
func TestPackagedManifestPreservesMailContract(t *testing.T) {
	var got map[string]any
	if err := json.Unmarshal(manifest, &got); err != nil {
		t.Fatal(err)
	}
	if _, present := got["icon"]; present {
		t.Fatal("packaged manifest still carries the source-only icon path")
	}

	wantRuntime := map[string]any{
		"command": map[string]any{
			"linux-amd64":  "bin/mail-linux-amd64",
			"linux-arm64":  "bin/mail-linux-arm64",
			"darwin-amd64": "bin/mail-darwin-amd64",
			"darwin-arm64": "bin/mail-darwin-arm64",
		},
		"rpc": "stdio",
	}
	if !reflect.DeepEqual(got["runtime"], wantRuntime) {
		t.Fatalf("runtime changed:\n got %#v\nwant %#v", got["runtime"], wantRuntime)
	}

	wantPermissions := map[string]any{
		"network": []any{
			"oauth2.googleapis.com",
			"gmail.googleapis.com",
			"login.microsoftonline.com",
			"imap.gmail.com",
			"smtp.gmail.com",
			"outlook.office365.com",
			"smtp.office365.com",
		},
	}
	if !reflect.DeepEqual(got["permissions"], wantPermissions) {
		t.Fatalf("permissions changed:\n got %#v\nwant %#v", got["permissions"], wantPermissions)
	}

	contributes, ok := got["contributes"].(map[string]any)
	if !ok {
		t.Fatalf("contributes is %T", got["contributes"])
	}
	connectors, ok := contributes["connectors"].([]any)
	if !ok || len(connectors) != 1 {
		t.Fatalf("connectors is %#v", contributes["connectors"])
	}
	wantConnector := map[string]any{
		"id":             "mail",
		"name":           "Mail",
		"capabilities":   []any{"status", "tools", "actions", "archive"},
		"agent_tools":    []any{"mail_*"},
		"confirm_always": []any{},
		"poll_seconds":   float64(360),
		"visible_writes": []any{
			map[string]any{
				"action":              "mail_send",
				"audience":            "human_external",
				"format":              "plain",
				"visible_text_fields": []any{"subject", "text", "html"},
			},
			map[string]any{
				"action":   "mail_move",
				"audience": "owner_internal",
			},
		},
	}
	if !reflect.DeepEqual(connectors[0], wantConnector) {
		t.Fatalf("connector changed:\n got %#v\nwant %#v", connectors[0], wantConnector)
	}
}
