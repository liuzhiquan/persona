package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInsideVisibleConfinesAReadToItsFolders(t *testing.T) {
	tmp := t.TempDir()
	work := filepath.Join(tmp, "work")
	site := filepath.Join(work, "site")
	notes := filepath.Join(tmp, "notes")
	for _, p := range []string{"work/site/a.css", "work/site/img/p.png", "work/site/.hidden/x.css", "work/site/.env.css",
		"work/site/notes.txt", "work/css/shared.css", "notes/b.css"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(tmp, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, p), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"work/site/out.css": filepath.Join(notes, "b.css"), "work/site/alias.css": "a.css",
		"work/site/dot.css": ".hidden/x.css", "work/site/kind.css": "notes.txt",
		"work/site/shared.css": "../css/shared.css", "work/site/dir": notes, "site-link": site,
	} {
		if err := os.Symlink(target, filepath.Join(tmp, link)); err != nil {
			t.Fatal(err)
		}
	}
	siteLink := filepath.Join(tmp, "site-link")
	in := func(p string) string { return filepath.Join(site, p) }
	for _, tc := range []struct {
		name  string
		path  string
		roots []string
		want  bool
	}{
		{"no roots confine nothing", in("out.css"), nil, true},
		{"a file in the folder", in("a.css"), []string{site}, true},
		{"a file below it", in("img/p.png"), []string{site}, true},
		{"a hidden folder", in(".hidden/x.css"), []string{site}, false},
		{"a hidden file", in(".env.css"), []string{site}, false},
		{"outside every folder", filepath.Join(work, "css", "shared.css"), []string{site}, false},
		{"inside the second folder", filepath.Join(work, "css", "shared.css"), []string{site, work}, true},
		{"climbing out by name", site + "/../../notes/b.css", []string{site}, false},
		{"a link out of every folder", in("out.css"), []string{site, work}, false},
		{"a link to a folder out", in("dir/b.css"), []string{site, work}, false},
		{"a link inside", in("alias.css"), []string{site}, true},
		{"a link to a hidden file", in("dot.css"), []string{site}, false},
		{"a link to another kind of file", in("kind.css"), []string{site}, false},
		{"a link into a folder that is not a root", in("shared.css"), []string{site}, false},
		{"a link into the second folder", in("shared.css"), []string{site, work}, true},
		{"a folder named through a link", filepath.Join(siteLink, "a.css"), []string{siteLink}, true},
		{"the folder itself", site, []string{site}, false},
		{"a relative folder", in("a.css"), []string{"site"}, false},
		{"too many folders", in("a.css"), strings.Split(strings.Repeat(site+",", maxReadRoots+1), ",")[:maxReadRoots+1], false},
		{"a file that is not there", in("missing.css"), []string{site}, false},
	} {
		if got := InsideVisible(tc.path, tc.roots, filepath.EvalSymlinks); got != tc.want {
			t.Errorf("%s: InsideVisible(%s, %v) = %v, want %v", tc.name, tc.path, tc.roots, got, tc.want)
		}
	}
}
