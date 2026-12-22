package inboxtranslate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
)

type textsModelHost struct {
	fakeHost
	answer string
}

func (h *textsModelHost) ModelJSON(_ context.Context, _ string, _ string, _ string, _ int, out any) error {
	if h.answer == "" {
		return errNoFake
	}
	return json.Unmarshal([]byte(h.answer), out)
}

// Short texts keep their order and are cached by the model that translated them: a changed fingerprint is asked again.
func TestTranslateTextsKeepsOrderAndCaches(t *testing.T) {
	h := &textsModelHost{fakeHost: fakeHost{FakeBase: platformtest.NewBase(t)}}
	c := New(h)
	translate := func(answer, fingerprint string, texts ...string) ([]string, error) {
		h.answer = answer
		return c.translateTextsForModel(context.Background(), texts, "zh-Hans", ShortTextMax, fingerprint)
	}
	out, err := translate(`{"texts":["你好","明天见"]}`, "fp1", "Hello", "", "See you tomorrow")
	if err != nil || strings.Join(out, "|") != "你好||明天见" {
		t.Fatalf("%q %v", out, err)
	}
	// Cached now: a model that would answer wrongly is not asked.
	if out, err = translate(`{"texts":["错"]}`, "fp1", "See you tomorrow"); err != nil || out[0] != "明天见" {
		t.Fatalf("%q %v", out, err)
	}
	if out, err = translate(`{"texts":["新模型"]}`, "fp2", "See you tomorrow"); err != nil || out[0] != "新模型" {
		t.Fatalf("stale cache: %q %v", out, err)
	}
	if _, err := c.translateTextsForModel(context.Background(), []string{"x"}, "klingon", ShortTextMax, "fp2"); err == nil {
		t.Fatal("unknown language accepted")
	}
	// A count that does not line up is an error, not a shifted list.
	if _, err = translate(`{"texts":["一"]}`, "fp2", "one", "two"); err == nil {
		t.Fatal("misaligned answer accepted")
	}
	h.answer = ""
	if _, err = translate("", "fp2", "three"); err == nil {
		t.Fatal("model error swallowed")
	}
}
