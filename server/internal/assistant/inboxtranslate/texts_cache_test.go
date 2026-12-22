package inboxtranslate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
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
		return c.translateTextsForModel(context.Background(), texts, "zh-Hans", "简体中文", ShortTextMax, fingerprint)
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
	if _, err := c.Texts(context.Background(), []string{"x"}, "klingon"); err == nil {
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

// A bad target is a parameter error even when the translation model's configuration cannot be read; it is rejected
// before resolving the model fingerprint.
func TestTranslateTextsRejectsTargetBeforeFingerprint(t *testing.T) {
	base := platformtest.NewBase(t)
	readErr := errors.New("model settings unavailable")
	base.MemStore().FailKey(models.ModelRecordKey(models.PurposeTranslate), readErr)
	h := &failingFingerprintHost{fakeHost: fakeHost{FakeBase: base}, models: models.New(failingModelsHost{Host: nil, base: base})}
	c := New(h)
	ctx := models.WithManagedSnapshot(context.Background(), nil)
	if _, err := c.Texts(ctx, []string{"Hello"}, "klingon"); err == nil {
		t.Fatal("invalid target accepted")
	} else if msg := (*i18n.Message)(nil); !errors.As(err, &msg) || msg.Key != "inbox-errors.translation_target" {
		t.Fatalf("invalid target error: %v", err)
	}
	if _, err := c.Texts(ctx, []string{"Hello"}, "ja"); err == nil || !strings.Contains(err.Error(), readErr.Error()) {
		t.Fatalf("valid target did not reach the failing model read: %v", err)
	}
}

type failingFingerprintHost struct {
	fakeHost
	models *models.Component
}

func (h *failingFingerprintHost) Models() *models.Component { return h.models }

// failingModelsHost reaches the model-record read with the fake platform base; the other models Host methods are nil
// because resolving this API purpose never calls them.
type failingModelsHost struct {
	models.Host
	base *platformtest.FakeBase
}

func (h failingModelsHost) Store() platform.Store                         { return h.base.Store() }
func (h failingModelsHost) Lang(ctx context.Context) i18n.Lang            { return h.base.Lang(ctx) }
func (h failingModelsHost) Hello(ctx context.Context) assistantwire.Hello { return h.base.Hello(ctx) }
