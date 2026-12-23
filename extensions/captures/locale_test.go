package main

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
)

func TestAllViewMessagesExistInEveryLanguage(t *testing.T) {
	base := allMessages["en"]
	baseKeys := make([]string, 0, len(base))
	for key, value := range base {
		if value == "" {
			t.Fatalf("empty English message %s", key)
		}
		baseKeys = append(baseKeys, key)
	}
	sort.Strings(baseKeys)
	for _, locale := range []string{"zh-Hans", "ja"} {
		other := allMessages[locale]
		keys := make([]string, 0, len(other))
		for key, value := range other {
			if value == "" {
				t.Fatalf("%s: empty message %s", locale, key)
			}
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(baseKeys, keys) {
			t.Fatalf("%s message keys differ: %v", locale, symmetricDifference(baseKeys, keys))
		}
	}
	if languageFor("") != "zh-Hans" || languageFor("ja-JP") != "ja" || languageFor("en-US") != "en" {
		t.Fatal("locale fallback does not follow the protocol")
	}
}

func symmetricDifference(a, b []string) []string {
	inA := make(map[string]bool, len(a))
	for _, value := range a {
		inA[value] = true
	}
	inB := make(map[string]bool, len(b))
	for _, value := range b {
		inB[value] = true
	}
	var out []string
	for value := range inA {
		if !inB[value] {
			out = append(out, "-"+value)
		}
	}
	for value := range inB {
		if !inA[value] {
			out = append(out, "+"+value)
		}
	}
	sort.Strings(out)
	return out
}

func TestPackageTranslationsAndManifestProjection(t *testing.T) {
	for locale, raw := range Locales {
		var translation struct {
			Name        string            `json:"name"`
			Description string            `json:"description"`
			UI          map[string]string `json:"ui"`
		}
		if err := json.Unmarshal(raw, &translation); err != nil {
			t.Fatalf("%s: %v", locale, err)
		}
		if translation.Name == "" || translation.Description == "" ||
			translation.UI[InboxPage] == "" || translation.UI[ActiveCard] == "" {
			t.Fatalf("%s: incomplete translation %+v", locale, translation)
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(manifest, &fields); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"icon", "tags", "replaces"} {
		if _, exists := fields[removed]; exists {
			t.Fatalf("packaged manifest still contains source-only %s", removed)
		}
	}
	if string(fields["id"]) != `"captures"` || string(fields["publisher"]) != `"nwverse"` {
		t.Fatalf("unexpected identity: %s %s", fields["id"], fields["publisher"])
	}
}
