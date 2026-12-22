package prompts_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	rootSigAsk       = "ask"
	rootSigEscalated = "escalated"
)

// rootGolden compares a rendered prompt with testdata/<name>.golden. UPDATE_GOLDEN=1
// regenerates it, with the same nonempty-file guard as the Assistant root helper.
func rootGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := writeRootGolden(path, got); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (UPDATE_GOLDEN=1 writes it)", name, err)
	}
	if got != string(want) {
		t.Errorf("%s differs from %s\n--- got ---\n%s\n--- want ---\n%s", name, path, got, want)
	}
}

func writeRootGolden(path, got string) error {
	if got == "" {
		if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
			return fmt.Errorf("%s: refusing to replace a nonempty golden with an empty render", path)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(got), 0o644)
}

func TestGoldenSuperviseAsk(t *testing.T) {
	got := prompts.RenderSupervise(prompts.Supervise{Leader: true, Asked: true, AskMinutes: 5,
		Entries: []prompts.SuperviseEntry{{ID: "todo_1", Title: "修登录崩溃", Kind: rootSigAsk, DoneWhen: []string{"PR 合并到 main"},
			Machine: "box", Session: "a1b2c3d4", Last: "改好了，要推到远端",
			Asks: []prompts.SuperviseAsk{
				{ID: "ix_1", Kind: proto.IxQuestion, Machine: "box", Session: "a1b2c3d4", Text: "- 用哪个分支？（选项：main / feat/x）"},
				{ID: "ix_2", Kind: proto.IxPermission, Machine: "box", Session: "e5f6a7b8", Text: "允许运行 Bash：git push", Raised: true}},
			Decisions: "- 用哪个分支？→ feat/x（用户在卡片上选的）"}}})
	rootGolden(t, "supervise.ask", got)
	for _, fact := range []string{"Question routing: timeout_minutes=5", "signal=ask", "interaction_id=ix_1", "用哪个分支？", "machine=box", "session_id=a1b2c3d4"} {
		if !strings.Contains(got, fact) {
			t.Errorf("supervision payload lacks fact %q:\n%s", fact, got)
		}
	}
	escalated := prompts.RenderSupervise(prompts.Supervise{Escalated: true,
		Entries: []prompts.SuperviseEntry{{ID: "todo_1", Title: "修登录崩溃", Kind: rootSigEscalated, Detail: "要推到远端分支，需要你同意",
			Recommend: "允许", Asks: []prompts.SuperviseAsk{{ID: "ix_2", Kind: proto.IxPermission, Machine: "box", Session: "e5f6a7b8",
				Text: "允许运行 Bash：git push"}}}}})
	rootGolden(t, "supervise.ask_escalated", escalated)
	if !strings.Contains(escalated, "signal=escalated") || !strings.Contains(escalated, "要推到远端分支") {
		t.Errorf("escalated payload lacks task facts:\n%s", escalated)
	}
}

func TestGoldenCardWakeRetry(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans", "ja"} {
		rootGolden(t, "card_wake_retry_"+lang,
			prompts.RenderCardWakeRetry(prompts.CardWakeRetry{
				Language: lang, Original: "The owner chose A.", OwnerAnswer: true,
			})+"\n\n"+prompts.RenderCardWakeRetry(prompts.CardWakeRetry{
				Language: lang, Original: "interaction_id=ix_example",
			})+"\n\n"+prompts.RenderCardWakeRetry(prompts.CardWakeRetry{
				Language: lang, Original: "interaction_id=ix_example", TodoID: "todo_example",
			}))
	}
}
