package models

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/launcherlist"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func hiddenLauncherNames(t *testing.T, s *Component) []string {
	t.Helper()
	names, err := s.readHiddenLaunchers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestLaunchersHiddenUpdateValidationAndHTTPParity(t *testing.T) {
	s, _ := hideTestHub(t, nil, hideListed)
	ctx := context.Background()
	for _, name := range []string{"", " ", "bad name", "1abc", "bad/slash"} {
		if err := s.updateHiddenLauncher(ctx, name, true); err == nil {
			t.Errorf("hide %q succeeded, want invalid-name error", name)
		}
	}
	if got := hiddenLauncherNames(t, s); len(got) != 0 {
		t.Fatalf("invalid names changed launchers.hidden: %v", got)
	}
	if err := s.updateHiddenLauncher(ctx, " alpha ", true); err != nil {
		t.Fatal(err)
	}
	if err := s.updateHiddenLauncher(ctx, "alpha", true); err != nil {
		t.Fatal(err)
	}
	if got := hiddenLauncherNames(t, s); !slices.Equal(got, []string{"alpha"}) {
		t.Fatalf("idempotent normalized add = %v", got)
	}
	for range 2 {
		if rec := request(s, http.MethodDelete, "/api/v1/launchers/claude", ""); rec.Code != http.StatusOK {
			t.Fatalf("HTTP hide: %d %s", rec.Code, rec.Body.String())
		}
	}
	if got := hiddenLauncherNames(t, s); !slices.Equal(got, []string{"alpha", "claude"}) {
		t.Fatalf("HTTP hide and settings add differ: %v", got)
	}
	if rec := request(s, http.MethodPost, "/api/v1/launchers/alpha/restore", ""); rec.Code != http.StatusOK {
		t.Fatalf("HTTP restore: %d %s", rec.Code, rec.Body.String())
	}
	if err := s.updateHiddenLauncher(ctx, "alpha", false); err != nil {
		t.Fatalf("removing an absent name: %v", err)
	}
	if got := hiddenLauncherNames(t, s); !slices.Equal(got, []string{"claude"}) {
		t.Fatalf("restore and absent remove = %v", got)
	}
	if rec := request(s, http.MethodPost, "/api/v1/launchers/bad%20name/restore", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid HTTP restore: %d %s", rec.Code, rec.Body.String())
	}
}

func TestLaunchersHiddenInvalidNameMessage(t *testing.T) {
	_, err := normalizeHiddenLauncherName("bad name")
	if err == nil {
		t.Fatal("invalid launcher name succeeded")
	}
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		got := i18n.Localize(err, lang)
		want := i18n.T(lang, "assistant-models_launchers.err_hidden_name")
		if got != want || strings.Contains(strings.ToLower(got), "claude") {
			t.Errorf("%s error = %q, want %q without a claude restriction", lang, got, want)
		}
	}
}

func TestLaunchersHiddenManagedLauncherAddRejected(t *testing.T) {
	s, _ := hideTestHub(t, nil, hideListed)
	ctx := context.Background()
	putLaunchers(t, s, StoredLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "managed"}})
	if err := s.PutSetting(ctx, LaunchersHiddenKey, []string{"shell"}); err != nil {
		t.Fatal(err)
	}
	proposal, err := s.PrepareLaunchersHiddenSetting(ctx, "add", json.RawMessage(`"managed"`))
	if err == nil {
		if apply := proposal.ApplyFunc(); apply != nil {
			_, _ = apply(ctx)
		}
		t.Fatalf("managed launcher add was accepted; hidden=%v", hiddenLauncherNames(t, s))
	}
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		got := i18n.Localize(err, lang)
		want := i18n.T(lang, "assistant-models_launchers.err_hidden_managed", i18n.Args{"name": "managed"})
		if got != want {
			t.Errorf("%s error = %q, want %q", lang, got, want)
		}
	}
	if got := hiddenLauncherNames(t, s); !slices.Equal(got, []string{"shell"}) {
		t.Fatalf("rejected managed add changed storage: %v", got)
	}

	if err := s.PutSetting(ctx, LaunchersHiddenKey, []string{"managed", "shell"}); err != nil {
		t.Fatal(err)
	}
	remove, err := s.PrepareLaunchersHiddenSetting(ctx, "remove", json.RawMessage(`"managed"`))
	if err != nil || remove.ApplyFunc() == nil {
		t.Fatalf("managed residual remove was rejected: proposal=%+v err=%v", remove, err)
	}
	if _, err := remove.ApplyFunc()(ctx); err != nil {
		t.Fatal(err)
	}
	if got := hiddenLauncherNames(t, s); !slices.Equal(got, []string{"shell"}) {
		t.Fatalf("managed residual remove did not clean storage: %v", got)
	}
}

func TestLaunchersHiddenUpdateInvalidatesLauncherListCache(t *testing.T) {
	s, _ := hideTestHub(t, nil, hideListed)
	for _, hide := range []bool{true, false} {
		s.models.LauncherLists.Seed(launcherlist.KeyOf("server", ""), json.RawMessage(`{"launchers":[]}`), time.Now(), time.Time{})
		if s.models.LauncherLists.Len() == 0 {
			t.Fatal("cache seed did not create an entry")
		}
		if err := s.updateHiddenLauncher(context.Background(), "alpha", hide); err != nil {
			t.Fatal(err)
		}
		if got := s.models.LauncherLists.Len(); got != 0 {
			t.Fatalf("hide=%v left %d launcher cache entries", hide, got)
		}
	}
}

func TestLaunchersHiddenUpdateTakesConfigurationLock(t *testing.T) {
	s, _ := hideTestHub(t, nil, hideListed)
	for _, hide := range []bool{true, false} {
		s.LockModels()
		done := make(chan error, 1)
		go func() { done <- s.updateHiddenLauncher(context.Background(), "alpha", hide) }()
		select {
		case err := <-done:
			s.UnlockModels()
			t.Fatalf("hide=%v answered %v without the configuration lock", hide, err)
		case <-time.After(150 * time.Millisecond):
		}
		s.UnlockModels()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestLaunchersHiddenConcurrentAddsKeepEveryName(t *testing.T) {
	s, _ := hideTestHub(t, nil, hideListed)
	const count = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range count {
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := s.updateHiddenLauncher(context.Background(), fmt.Sprintf("launcher-%d", i), true); err != nil {
					t.Errorf("concurrent add: %v", err)
				}
			}()
		}
	}
	close(start)
	wg.Wait()
	got := hiddenLauncherNames(t, s)
	if len(got) != count {
		t.Fatalf("concurrent idempotent adds saved %d names: %v", len(got), got)
	}
	for i := range count {
		name, occurrences := fmt.Sprintf("launcher-%d", i), 0
		for _, saved := range got {
			if saved == name {
				occurrences++
			}
		}
		if occurrences != 1 {
			t.Errorf("%s occurs %d times in %v", name, occurrences, got)
		}
	}
}
