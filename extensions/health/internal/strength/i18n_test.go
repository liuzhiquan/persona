package strength

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
)

var placeholderPattern = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

func TestLocaleFilesHaveSameKeysAndPlaceholders(t *testing.T) {
	english := translations["en"]
	if len(english) == 0 {
		t.Fatal("empty English catalog")
	}
	for _, lang := range []string{"ja", "zh-Hans"} {
		other := translations[lang]
		for key, value := range english {
			if value == "" {
				t.Fatalf("en %q is empty", key)
			}
			if other[key] == "" {
				t.Fatalf("%s missing %q", lang, key)
			}
			want := placeholderSet(english[key])
			got := placeholderSet(other[key])
			if !equalStrings(want, got) {
				t.Fatalf("%s %q placeholders %v != %v", lang, key, got, want)
			}
		}
		for key, value := range other {
			if value == "" {
				t.Fatalf("%s %q is empty", lang, key)
			}
			if english[key] == "" {
				t.Fatalf("%s has extra key %q missing from en", lang, key)
			}
		}
	}
}

func TestEveryStaticallyReferencedMessageExists(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller unavailable")
	}
	dir := filepath.Dir(file)
	sources := []string{"page_render.go", "page_action.go", "service.go", "card.go", "i18n.go"}
	trPattern := regexp.MustCompile(`tr\([^,]+,\s*"([a-z0-9_.]+)"`)
	countPattern := regexp.MustCompile(`countText\([^,]+,\s*"([a-z0-9_.]+)",\s*"([a-z0-9_.]+)"`)
	for _, source := range sources {
		raw, err := os.ReadFile(filepath.Join(dir, source))
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range trPattern.FindAllStringSubmatch(string(raw), -1) {
			if strings.HasSuffix(match[1], ".") {
				continue // dynamic muscle./equipment. prefix
			}
			if english := translations["en"][match[1]]; english == "" {
				t.Fatalf("%s references missing message %q", source, match[1])
			}
		}
		for _, match := range countPattern.FindAllStringSubmatch(string(raw), -1) {
			for _, key := range match[1:] {
				if translations["en"][key] == "" {
					t.Fatalf("%s references missing count message %q", source, key)
				}
			}
		}
	}
}

func placeholderSet(value string) []string {
	matches := placeholderPattern.FindAllStringSubmatch(value, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, match[1])
	}
	sort.Strings(out)
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
