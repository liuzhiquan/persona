package strength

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

// tr renders package-local copy. Arguments alternate name/value and replace
// {name}; values are counts, dates, lengths or validated short labels. Raw
// notes and identifiers are never substituted into status text.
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

func countText(lang, oneKey, manyKey string, count int) string {
	key := manyKey
	if count == 1 {
		key = oneKey
	}
	return tr(lang, key, "count", count)
}

func muscleName(lang, key string) string {
	if value := tr(lang, "muscle."+key); value != "muscle."+key {
		return value
	}
	return strings.ReplaceAll(key, "_", " ")
}

func equipmentName(lang, key string) string {
	if key == "" {
		return ""
	}
	if value := tr(lang, "equipment."+key); value != "equipment."+key {
		return value
	}
	return strings.ReplaceAll(key, "_", " ")
}

func joinNames(values []string, limit int) string {
	if len(values) > limit {
		values = values[:limit]
	}
	return strings.Join(values, ", ")
}
