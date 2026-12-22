package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func viewNode(t *testing.T, targets map[string]viewTarget) *Node {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(viewTargetsConfig{ViewTargets: targets})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, viewTargetsFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return &Node{dir: dir}
}

func viewReq(slug string, rev int64, md string) assistantwire.ViewMaterializeRequest {
	sum := sha256.Sum256([]byte(md))
	return assistantwire.ViewMaterializeRequest{TargetSlug: slug, Rev: rev, ActiveMarkdown: md, ActiveSHA256: hex.EncodeToString(sum[:])}
}

func readViewFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestViewMaterializeRefusesUnlistedTargets(t *testing.T) {
	work := t.TempDir()
	n := viewNode(t, map[string]viewTarget{"team-rules": {ActivePath: filepath.Join(work, "RULES.md")}})
	for _, slug := range []string{"other", "", "../team-rules"} {
		_, err := n.viewMaterialize(context.Background(), viewReq(slug, 1, "x\n"))
		if refusalCode(err) != assistantwire.CodeViewTargetNotAllowed {
			t.Fatalf("slug %q: want target_not_allowed, got %v", slug, err)
		}
	}
	// No configuration at all: every slug is refused.
	empty := &Node{dir: t.TempDir()}
	if _, err := empty.viewMaterialize(context.Background(), viewReq("team-rules", 1, "x\n")); refusalCode(err) != assistantwire.CodeViewTargetNotAllowed {
		t.Fatalf("no config: want target_not_allowed, got %v", err)
	}
	if entries, _ := os.ReadDir(work); len(entries) != 0 {
		t.Fatalf("a refused call wrote %d files", len(entries))
	}
}

func TestViewMaterializeChecksDigest(t *testing.T) {
	work := t.TempDir()
	n := viewNode(t, map[string]viewTarget{"r": {ActivePath: filepath.Join(work, "RULES.md")}})
	req := viewReq("r", 1, "a\n")
	req.ActiveMarkdown = "b\n"
	if _, err := n.viewMaterialize(context.Background(), req); refusalCode(err) != assistantwire.CodeViewBadDigest {
		t.Fatalf("want bad_digest, got %v", err)
	}
}

func TestViewMaterializeRefusesSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	work, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "victim.md")
	if err := os.WriteFile(secret, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(work, "RULES.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(work, "out")); err != nil {
		t.Fatal(err)
	}
	n := viewNode(t, map[string]viewTarget{
		"file-link": {ActivePath: filepath.Join(work, "RULES.md")},
		"hist-link": {ActivePath: filepath.Join(work, "OK.md"), HistoryPath: filepath.Join(work, "RULES.md")},
	})
	if _, err := n.viewMaterialize(context.Background(), viewReq("file-link", 1, "new\n")); refusalCode(err) != assistantwire.CodeViewUnsafePath {
		t.Fatalf("active link: want unsafe_path, got %v", err)
	}
	req := viewReq("hist-link", 1, "new\n")
	req.HistoryMarkdown = "h\n"
	if _, err := n.viewMaterialize(context.Background(), req); refusalCode(err) != assistantwire.CodeViewUnsafePath {
		t.Fatalf("history link: want unsafe_path, got %v", err)
	}
	if got := readViewFile(t, secret); got != "keep\n" {
		t.Fatalf("the file behind the link changed: %q", got)
	}
	// The root itself refuses a name that leads out through a linked folder.
	root, err := os.OpenRoot(work)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := atomicRootWrite(root, "out/victim.md", []byte("x")); err == nil {
		t.Fatal("a write through a link out of the folder succeeded")
	}
	if got := readViewFile(t, secret); got != "keep\n" {
		t.Fatalf("the file behind the folder link changed: %q", got)
	}
}

func TestViewMaterializeIdempotentAndHandEditBackups(t *testing.T) {
	work := t.TempDir()
	active := filepath.Join(work, "RULES.md")
	n := viewNode(t, map[string]viewTarget{"r": {ActivePath: active}})
	ctx := context.Background()
	other := filepath.Join(work, "RULES.md.manual-conflict-notes.bak") // a look-alike that is not a backup
	unrelated := filepath.Join(work, "OTHER.md.manual-conflict-20260101T000000.000000000Z.bak")
	for _, p := range []string{other, unrelated} {
		if err := os.WriteFile(p, []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res, err := n.viewMaterialize(ctx, viewReq("r", 1, "v1\n"))
	if err != nil || !res.ActiveWritten || res.ManualEditOverwritten {
		t.Fatalf("first write: %+v %v", res, err)
	}
	if st, _ := os.Stat(active); st.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v, want 0644", st.Mode().Perm())
	}
	// The same digest again writes nothing.
	before, _ := os.Stat(active)
	res, err = n.viewMaterialize(ctx, viewReq("r", 1, "v1\n"))
	if err != nil || res.ActiveWritten {
		t.Fatalf("same digest: %+v %v", res, err)
	}
	if after, _ := os.Stat(active); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("same digest touched the file")
	}
	// A new revision over the node's own write needs no backup.
	if res, err = n.viewMaterialize(ctx, viewReq("r", 2, "v2\n")); err != nil || !res.ActiveWritten || res.ManualEditOverwritten {
		t.Fatalf("update: %+v %v", res, err)
	}

	// Hand edits, five times: each is kept, and only the newest three backups stay.
	var kept []string
	for i := 0; i < 5; i++ {
		edit := "hand edit " + string(rune('a'+i)) + "\n"
		if err := os.WriteFile(active, []byte(edit), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err = n.viewMaterialize(ctx, viewReq("r", int64(3+i), "v"+string(rune('3'+i))+"\n"))
		if err != nil || !res.ManualEditOverwritten || res.BackupPath == "" || strings.Contains(res.BackupPath, "/") {
			t.Fatalf("hand edit %d: %+v %v", i, res, err)
		}
		if got := readViewFile(t, filepath.Join(work, res.BackupPath)); got != edit {
			t.Fatalf("backup %d holds %q", i, got)
		}
		kept = append(kept, res.BackupPath)
	}
	entries, _ := os.ReadDir(work)
	var backups []string
	for _, e := range entries {
		if isViewBackup("RULES.md", e.Name()) {
			backups = append(backups, e.Name())
		}
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("temporary file left: %s", e.Name())
		}
	}
	if len(backups) != viewBackupsKept || strings.Join(backups, ",") != strings.Join(kept[2:], ",") {
		t.Fatalf("backups %v, want the newest three of %v", backups, kept)
	}
	for _, p := range []string{other, unrelated} {
		if readViewFile(t, p) != "mine\n" {
			t.Fatalf("%s was touched", p)
		}
	}
	if got := readViewFile(t, active); got != "v7\n" {
		t.Fatalf("active %q", got)
	}
}

func TestViewMaterializeExistingFileWithoutStateIsBackedUp(t *testing.T) {
	work := t.TempDir()
	active := filepath.Join(work, "RULES.md")
	if err := os.WriteFile(active, []byte("written before the view was managed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	n := viewNode(t, map[string]viewTarget{"r": {ActivePath: active}})
	res, err := n.viewMaterialize(context.Background(), viewReq("r", 1, "v1\n"))
	if err != nil || !res.ManualEditOverwritten || res.BackupPath == "" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestViewMaterializeHistoryKeepsBytesOutsideRegion(t *testing.T) {
	work := t.TempDir()
	active, history := filepath.Join(work, "RULES.md"), filepath.Join(work, "HISTORY.md")
	n := viewNode(t, map[string]viewTarget{"r": {ActivePath: active, HistoryPath: history}})
	ctx := context.Background()

	// A missing history file is made with only the region.
	req := viewReq("r", 1, "v1\n")
	req.HistoryMarkdown = "- rev 1"
	if res, err := n.viewMaterialize(ctx, req); err != nil || !res.HistoryWritten {
		t.Fatalf("%+v %v", res, err)
	}
	if got, want := readViewFile(t, history), viewHistoryStart+"\n- rev 1\n"+viewHistoryEnd+"\n"; got != want {
		t.Fatalf("new history %q, want %q", got, want)
	}

	// Existing content above and below the region, with odd bytes, survives unchanged.
	head := "# History\r\n\n"
	tail := "\n" + viewLegacyHistory + "\nold line \t \x00 trailing  \n\n\nno newline at end"
	if err := os.WriteFile(history, []byte(head+viewHistoryStart+"\nstale\n"+viewHistoryEnd+tail), 0o644); err != nil {
		t.Fatal(err)
	}
	req = viewReq("r", 2, "v2\n")
	req.HistoryMarkdown = "- rev 2\n- rev 1\n"
	if res, err := n.viewMaterialize(ctx, req); err != nil || !res.HistoryWritten {
		t.Fatalf("%+v %v", res, err)
	}
	if got, want := readViewFile(t, history), head+viewHistoryStart+"\n- rev 2\n- rev 1\n"+viewHistoryEnd+tail; got != want {
		t.Fatalf("history %q, want %q", got, want)
	}
	// The same history again writes nothing.
	if res, err := n.viewMaterialize(ctx, req); err != nil || res.HistoryWritten || res.ActiveWritten {
		t.Fatalf("repeat: %+v %v", res, err)
	}

	// A file without a region keeps all of it below the legacy marker.
	legacy := "older notes\nkept as is"
	if err := os.WriteFile(history, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	req = viewReq("r", 3, "v3\n")
	req.HistoryMarkdown = "- rev 3\n"
	if _, err := n.viewMaterialize(ctx, req); err != nil {
		t.Fatal(err)
	}
	got := readViewFile(t, history)
	if !strings.HasPrefix(got, viewHistoryStart+"\n- rev 3\n"+viewHistoryEnd) || !strings.HasSuffix(got, viewLegacyHistory+"\n"+legacy) {
		t.Fatalf("legacy history %q", got)
	}
}

func viewGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestViewMaterializeCommitsOnlyItsFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	viewGit(t, repo, "init", "-q", "-b", "main")
	for _, f := range []string{"other.txt", "staged.txt"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte("base\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	viewGit(t, repo, "add", ".")
	viewGit(t, repo, "commit", "-q", "-m", "base")
	// Work in progress the commit must not take: an unstaged change, a staged change and an untracked file.
	_ = os.WriteFile(filepath.Join(repo, "other.txt"), []byte("unstaged\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("staged\n"), 0o644)
	viewGit(t, repo, "add", "staged.txt")
	_ = os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("new\n"), 0o644)

	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	n := viewNode(t, map[string]viewTarget{"team-rules": {
		ActivePath: filepath.Join(repo, "RULES.md"), HistoryPath: filepath.Join(repo, "HISTORY.md"), GitCommit: true}})
	req := viewReq("team-rules", 4, "rules\n")
	req.HistoryMarkdown = "- rev 4\n"
	req.Reason = "expired\nrule"
	res, err := n.viewMaterialize(context.Background(), req)
	if err != nil || !res.GitCommitted || res.GitError != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if got := viewGit(t, repo, "log", "-1", "--format=%s"); got != "chore(view): sync team-rules rev 4 (expired rule)" {
		t.Fatalf("subject %q", got)
	}
	if got := viewGit(t, repo, "show", "--name-only", "--format=", "HEAD"); got != "HISTORY.md\nRULES.md" {
		t.Fatalf("committed files %q", got)
	}
	// The work in progress is as it was: other.txt still unstaged, staged.txt still staged, untracked.txt untracked.
	if got := viewGit(t, repo, "diff", "--name-only"); got != "other.txt" {
		t.Fatalf("unstaged changes now %q", got)
	}
	if got := viewGit(t, repo, "diff", "--cached", "--name-only"); got != "staged.txt" {
		t.Fatalf("staged changes now %q", got)
	}
	if got := viewGit(t, repo, "ls-files", "--others", "--exclude-standard", "untracked.txt"); got != "untracked.txt" {
		t.Fatalf("untracked file now %q", got)
	}

	// The same content again: nothing written, no commit.
	head := viewGit(t, repo, "rev-parse", "HEAD")
	if res, err = n.viewMaterialize(context.Background(), req); err != nil || res.GitCommitted || res.ActiveWritten {
		t.Fatalf("repeat: %+v %v", res, err)
	}
	if viewGit(t, repo, "rev-parse", "HEAD") != head {
		t.Fatal("a repeat made a commit")
	}
}

func TestIsViewBackupIsExact(t *testing.T) {
	ok := "RULES.md.manual-conflict-20261201T050800.000000000Z.bak"
	for name, want := range map[string]bool{
		ok:                               true,
		"RULES.md.manual-conflict-x.bak": false,
		"RULES.md.manual-conflict-20261201T050800.000000000Z.bak.extra": false,
		"XRULES.md.manual-conflict-20261201T050800.000000000Z.bak":      false,
		"RULES.md.manual-conflict-20261201T050800.000000000Z.bak/../x":  false,
		"RULES.md.manual-conflict-20261201T050800.000000000Zjunk.bak":   false,
	} {
		if got := isViewBackup("RULES.md", name); got != want {
			t.Errorf("isViewBackup(%q) = %v, want %v", name, got, want)
		}
	}
}
