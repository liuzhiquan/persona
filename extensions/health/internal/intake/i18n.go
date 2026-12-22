package intake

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

// tr renders package-local copy. Arguments alternate name/value and are
// substituted as {name}; all values are numbers or short internally generated
// labels, never raw notes, IDs or paths.
func tr(lang, key string, args ...any) string {
	messages := translations[lang]
	value := messages[key]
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
