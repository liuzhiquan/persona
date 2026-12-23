package archive

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed locales/*.json
var localeFiles embed.FS

var translations = loadTranslations()

func loadTranslations() map[string]map[string]string {
	out := make(map[string]map[string]string, 3)
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		raw, err := localeFiles.ReadFile("locales/" + lang + ".json")
		if err != nil {
			panic(err)
		}
		var messages map[string]string
		if err := json.Unmarshal(raw, &messages); err != nil {
			panic(err)
		}
		out[lang] = messages
	}
	return out
}

func normalizeLocale(value string) string {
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

func (a *Archive) language(locale string) string {
	if lang := normalizeLocale(locale); lang != "" {
		return lang
	}
	if lang := normalizeLocale(a.locale); lang != "" {
		return lang
	}
	// The protocol's empty hub locale means zh-Hans.
	return "zh-Hans"
}

// tr renders package-local copy. Arguments alternate name/value; values are
// counts, short enum labels or internally generated timestamps, never raw
// metadata, stream IDs, device IDs, paths or credentials.
func tr(lang, key string, args ...any) string {
	value := translations[lang][key]
	if value == "" {
		value = translations["en"][key]
	}
	if value == "" {
		return key
	}
	for i := 0; i+1 < len(args); i += 2 {
		name, ok := args[i].(string)
		if !ok {
			continue
		}
		value = strings.ReplaceAll(value, "{"+name+"}", fmt.Sprint(args[i+1]))
	}
	return value
}
