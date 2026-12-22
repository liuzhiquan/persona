package main

import (
	"embed"
	"encoding/json"
	"strconv"
	"strings"
)

//go:embed l10n/en.json
var englishTranslation []byte

//go:embed l10n/zh-Hans.json
var chineseTranslation []byte

//go:embed l10n/ja.json
var japaneseTranslation []byte

// Locales are the package's manifest translations, kept for the same packaging checks as other top-level extensions.
var Locales = map[string][]byte{
	"en":      englishTranslation,
	"zh-Hans": chineseTranslation,
	"ja":      japaneseTranslation,
}

//go:embed locales/messages/*.json
var messageFiles embed.FS

type messages map[string]string

var allMessages = loadMessages()

func loadMessages() map[string]messages {
	out := make(map[string]messages, 3)
	for _, locale := range []string{"en", "zh-Hans", "ja"} {
		raw, err := messageFiles.ReadFile("locales/messages/" + locale + ".json")
		if err != nil {
			panic(err)
		}
		var parsed messages
		if err := json.Unmarshal(raw, &parsed); err != nil {
			panic(err)
		}
		out[locale] = parsed
	}
	return out
}

func languageFor(locale string) string {
	first, _, _ := strings.Cut(locale, ",")
	first, _, _ = strings.Cut(first, ";")
	base, _, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(first)), "_", "-"), "-")
	switch base {
	case "zh", "", "*":
		// The protocol's empty locale means the host's default, which is zh-Hans.
		return "zh-Hans"
	case "ja":
		return "ja"
	default:
		return "en"
	}
}

func wordsFor(locale string) messages {
	return allMessages[languageFor(locale)]
}

func (w messages) text(key string) string { return w[key] }

func (w messages) count(key string, count int) string {
	return strings.ReplaceAll(w[key], "{count}", itoa(count))
}

func (w messages) format(key string, pairs ...string) string {
	return strings.NewReplacer(pairs...).Replace(w[key])
}

func itoa(value int) string { return strconv.Itoa(value) }
