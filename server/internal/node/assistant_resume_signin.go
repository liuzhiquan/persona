package node

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/proto"
)

// Resuming a conversation where its launcher is signed in (#11694).
//
// A conversation resumes where its newest transcript copy is (assistantProfileSelection). Switching from another
// non-managed shell launcher's private profile (<data dir>/profiles/<other>) or external CLAUDE_CONFIG_DIR (such as
// ~/.claude-gpt) to plain claude copies the transcript and its directory to the first signed-in candidate (Persona's
// own profile, then legacyAssistantProfile) and resumes there, keeping the original. Scoped nodes, user-owned
// directories, managed connections (#10453), arbitrary unowned config_dir values, and held live processes stay put.
// Core pure predicates and atomic transcript copying live in internal/node/nodekit/resume_signin.go.

const (
	resumeSignedInKeep = 10 * time.Minute
	resumeOtherKeep    = time.Minute
)

// resumeSignInCache: the sign-in state of a launcher in a profile, as last asked (profileSignIn).
type resumeSignInCache struct {
	mu   sync.Mutex
	seen map[[2]string]resumeSignInAnswer
}

type resumeSignInAnswer struct {
	state string
	at    time.Time
}

// signedInResume is the profile conversation id resumes in on launcher (one that sets no profile of its own), given
// selected, the profile assistantProfileSelection resolved (normalized).
func (n *Node) signedInResume(ctx context.Context, id, launcher, selected string) string {
	if n.sessionScope != nil || selected == "default" {
		return selected
	}
	if _, managed := n.managedLauncher(launcher); managed {
		return selected
	}
	profile := n.assistantConfigPath(selected)
	newest := n.transcriptPath(id)
	if newest == "" || filepath.Base(newest) != id+".jsonl" {
		return selected
	}
	project := filepath.Base(filepath.Dir(newest))
	src := filepath.Join(profile, "projects", project, id+".jsonl")
	if !holdsNewestCopy(src, newest) {
		return selected
	}
	signedOut := func() bool {
		return n.profileSignIn(ctx, launcher, selected) == proto.ClaudeNotLoggedIn
	}
	if !n.isOtherShellLauncherProfile(ctx, id, launcher, selected, signedOut) || !signedOut() {
		return selected
	}
	for _, to := range n.signInCandidates(ctx, launcher, selected) {
		if n.profileSignIn(ctx, launcher, to) != proto.ClaudeLoggedIn {
			continue
		}
		dst := filepath.Join(n.assistantConfigPath(to), "projects", project)
		if err := nodekit.CopyClaudeConversation(filepath.Dir(src), dst, id); err != nil {
			n.logf("assistant %s: %s is signed out of %s and signed in to %s, but the transcript could not be copied there: %v",
				short(id), launcher, profile, n.assistantConfigPath(to), err)
			return selected
		}
		n.setPath(id, filepath.Join(dst, id+".jsonl"))
		n.logf("assistant %s: %s is signed out of %s: resumes in %s, where it is signed in (transcript copied)",
			short(id), launcher, profile, n.assistantConfigPath(to))
		return to
	}
	return selected
}

func (n *Node) isManagedCustomProfile(profile string) bool {
	if profile == "" {
		return false
	}
	n.managed.mu.Lock()
	entries := make([]proto.ManagedLauncher, 0, len(n.managed.byID))
	for name, l := range n.managed.byID {
		if l.Withheld {
			if f, pulled := n.managed.full[name]; pulled && f.Rev == l.Rev {
				l = f
			}
		}
		entries = append(entries, l)
	}
	n.managed.mu.Unlock()
	return nodekit.IsManagedCustomClaudeProfile(profile, entries, func(l proto.ManagedLauncher) string {
		return literalConfigDir(providerEnv(l, "", "", false)["CLAUDE_CONFIG_DIR"], n.home)
	}, sameScopePath)
}

func (n *Node) isOtherShellLauncherProfile(ctx context.Context, id, launcher, selected string, probeFunctions func() bool) bool {
	profile := n.assistantConfigPath(selected)
	recordedLauncher := ""
	if n.state != nil && id != "" {
		if st, ok := n.state.get(id); ok {
			recordedLauncher = st.Launcher
		}
	}
	return nodekit.IsOtherShellLauncherProfile(
		n.home, n.assistantProfilesRoot(), launcher, selected, profile, n.privateProfile(profile),
		n.defaultClaudeDir(), n.userClaudeDir(), recordedLauncher,
		func() (string, error) { return n.legacyAssistantProfile(ctx, launcher) },
		sameScopePath, sessionScopeWithin, sameAssistantProfile, n.assistantConfigPath,
		func(name string) bool { _, ok := n.managedCatalog(name); return ok },
		isDesktopLauncher, n.isManagedCustomProfile,
		func(name string) (string, error) { return n.assistantLauncherProfile(ctx, name) },
		func() ([]proto.Launcher, error) { return n.shellLaunchers(ctx) },
		probeFunctions,
	)
}

func (n *Node) signInCandidates(ctx context.Context, launcher, selected string) []string {
	legacy, err := n.legacyAssistantProfile(ctx, launcher)
	if err != nil {
		legacy = ""
	}
	return nodekit.SignInCandidates(n.home, n.assistantProfilesRoot(), launcher, selected, legacy, sameAssistantProfile, dirExists)
}

// profileSignIn is Claude Code's sign-in state for launcher in profile selected (proto.ClaudeLoggedIn,
// ClaudeNotLoggedIn or ClaudeAuthUnknown), kept for a while (resumeSignedInKeep, resumeOtherKeep).
func (n *Node) profileSignIn(ctx context.Context, launcher, selected string) string {
	key := [2]string{launcher, n.assistantConfigPath(selected)}
	c := &n.resumeSignIn
	c.mu.Lock()
	if a, ok := c.seen[key]; ok {
		keep := resumeOtherKeep
		if a.state == proto.ClaudeLoggedIn {
			keep = resumeSignedInKeep
		}
		if time.Since(a.at) < keep {
			c.mu.Unlock()
			return a.state
		}
	}
	c.mu.Unlock()
	state := proto.ClaudeAuthUnknown
	if st, err := n.claudeAuthStatusProfile(ctx, launcher, selected); err == nil && st.State != "" {
		state = st.State
	}
	c.mu.Lock()
	if c.seen == nil {
		c.seen = map[[2]string]resumeSignInAnswer{}
	}
	c.seen[key] = resumeSignInAnswer{state: state, at: time.Now()}
	c.mu.Unlock()
	return state
}
