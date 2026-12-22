package main

import (
	"embed"
	"encoding/json"
	"strings"

	"github.com/nwverse/persona/sdk/go/ext"
)

//go:embed locales/messages/*.json
var messageFiles embed.FS

var messages = loadMessages()

func loadMessages() map[string]map[string]string {
	out := make(map[string]map[string]string)
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		raw, err := messageFiles.ReadFile("locales/messages/" + lang + ".json")
		if err != nil {
			panic(err)
		}
		var labels map[string]string
		if err := json.Unmarshal(raw, &labels); err != nil {
			panic(err)
		}
		out[lang] = labels
	}
	return out
}

// matchLocale accepts the usual Accept-Language-ish value the hub sends and
// maps the three languages this package ships. Empty or unsupported values
// return "" so the caller can try the hub locale and then the protocol default.
func matchLocale(value string) string {
	first, _, _ := strings.Cut(value, ",")
	first, _, _ = strings.Cut(first, ";")
	base, _, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(first)), "_", "-"), "-")
	switch base {
	case "en":
		return "en"
	case "ja":
		return "ja"
	case "zh":
		return "zh-Hans"
	default:
		return ""
	}
}

func (svc *service) language(req *ext.UIRequest) string {
	if req != nil {
		if lang := matchLocale(req.Locale); lang != "" {
			return lang
		}
	}
	if lang := matchLocale(svc.hubLanguage()); lang != "" {
		return lang
	}
	// The protocol's empty hub locale means zh-Hans.
	return "zh-Hans"
}

func text(lang, key string) string {
	if value := messages[lang][key]; value != "" {
		return value
	}
	return messages["en"][key]
}
