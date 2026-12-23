//go:build !hub_shard || hub_update

package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/updateprogram"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/update"
)

// hub.json's update.url replaces the URL the build was made with (#4522: v0.2.1's pointed at a site that stayed on an
// old release): checks read it, and GET /api/v1/hub/update says which source is in effect and where it came from.
func TestUpdateSourceFromHubJSON(t *testing.T) {
	stale := newPublisher(t, "v0.1.17", 202611011200) // what the build points at
	fresh := newPublisher(t, "0.2.1", 202611110749)
	var asked []string
	stale.asked = func(p string) { asked = append(asked, "stale "+p) }
	fresh.asked = func(p string) { asked = append(asked, "fresh "+p) }
	h, _, _, _ := updatingHub(t, stale, update.Release)
	u := h.upd

	if v := u.view(); v.UpdateURL != stale.srv.URL+"/dl" || v.UpdateFrom != "build" || v.UpdateProxy != "" {
		t.Fatalf("the build's source: %+v", v)
	}
	h.cfg.Update.URL = fresh.srv.URL + "/dl/" // the trailing slash goes
	r, err := u.check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Manifest.Build != 202611110749 || len(asked) != 1 || asked[0] != "fresh "+testFeedPath() {
		t.Fatalf("checked %v, got build %d", asked, r.Manifest.Build)
	}
	v := u.view()
	if v.UpdateURL != fresh.srv.URL+"/dl" || v.UpdateFrom != "hub.json" || !v.CanUpdate || v.Latest == nil || !v.Latest.Newer {
		t.Fatalf("hub.json's source: %+v", v)
	}
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"update_url":"`+fresh.srv.URL+`/dl"`) || !strings.Contains(string(b), `"update_url_from":"hub.json"`) {
		t.Fatalf("GET /api/v1/hub/update: %s", b)
	}
	// The install script hands out the same source as the sums it read there, and so does the install line.
	if h.updateURL() != fresh.srv.URL+"/dl" || h.siteURL() != fresh.srv.URL {
		t.Fatalf("install scripts: %q, %q", h.updateURL(), h.siteURL())
	}

	// A release build made without an update URL updates itself once hub.json gives one.
	h.build.UpdateURL = ""
	if !h.selfUpdates() {
		t.Fatal("a source in hub.json alone")
	}
	h.cfg.Update.URL = ""
	if h.selfUpdates() || u.view().UpdateURL != "" || u.view().UpdateFrom != "" {
		t.Fatalf("no source at all: %+v", u.view())
	}
}

// The GitHub Releases base works as it is, and so do a private publisher's file:// copy and a mirror on this machine;
// what would not work, or would fetch unsigned releases over plain http from elsewhere, is refused with why, and a
// password in it is never shown.
func TestUpdateSourceRefusesABadURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/nwverse/persona/releases/latest/download/": "https://github.com/nwverse/persona/releases/latest/download",
		"file:///srv/persona/dl":          "file:///srv/persona/dl",
		"http://127.0.0.1:8080/dl":        "http://127.0.0.1:8080/dl",
		"http://[::1]:8080/dl":            "http://[::1]:8080/dl",
		"http://localhost/persona/dl":     "http://localhost/persona/dl",
		" https://mirror.example.com/dl ": "https://mirror.example.com/dl",
	} {
		if got, err := updateprogram.ParseUpdateURL(strings.TrimSpace(raw)); err != nil || got != want {
			t.Errorf("%q: %q, %v", raw, got, err)
		}
	}
	p := newPublisher(t, "0.2.1", 202611110749)
	for raw, why := range map[string]string{
		"https://user:s3cret@mirror.example.com/dl":  "user or password",
		"http://mirror.example.com/dl":               "only for this machine",
		"https://mirror.example.com/dl/latest.json":  "names latest.json",
		"https://mirror.example.com/dl?token=s3cret": "query",
		"https://mirror.example.com/dl#s3cret":       "fragment",
		"ftp://mirror.example.com/dl":                "only https://",
		"mirror.example.com/dl":                      "only https://",
		"file://host/dl":                             "absolute directory",
		"https:///dl":                                "no host",
		"https://mirror.example.com:s3cret/dl":       "not a URL",
		"http://user:s3cret@127.0.0.1:8080/dl":       "user or password",
	} {
		t.Run(raw, func(t *testing.T) {
			h, _, _, _ := updatingHub(t, p, update.Release)
			var logged bytes.Buffer
			h.logger = log.New(&logged, "", 0)
			asked := 0
			p.asked = func(string) { asked++ }
			h.cfg.Update.URL = raw
			if h.selfUpdates() || h.updateURL() != "" {
				t.Fatalf("still a source: %q", h.updateURL())
			}
			v := h.upd.view()
			if v.CanUpdate || !strings.Contains(v.Why, "update.url") || !strings.Contains(v.Why, why) {
				t.Fatalf("why_not %q, want %q", v.Why, why)
			}
			if _, err := h.upd.check(context.Background()); err == nil || asked != 0 {
				t.Fatalf("checked anyway (%d requests): %v", asked, err)
			}
			err := h.upd.begin(context.Background(), false)
			h.upd.logSource()
			b, _ := json.Marshal(v)
			for _, text := range []string{string(b), logged.String(), i18n.Localize(err, i18n.Lang("en"))} {
				if strings.Contains(text, "s3cret") {
					t.Fatalf("the secret is shown: %s", text)
				}
			}
			if !strings.Contains(logged.String(), "update.url") {
				t.Fatalf("not logged: %q", logged.String())
			}
		})
	}
}

// proxyServer is an HTTP proxy that forwards plain-http requests and remembers what it was asked and with which
// credentials.
type proxyServer struct {
	*httptest.Server
	mu    sync.Mutex
	asked []string
	auth  []string
}

func newProxyServer(t *testing.T) *proxyServer {
	p := &proxyServer{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "" {
			http.NotFound(w, r) // not a proxy request
			return
		}
		p.mu.Lock()
		p.asked = append(p.asked, r.URL.String())
		p.auth = append(p.auth, r.Header.Get("Proxy-Authorization"))
		p.mu.Unlock()
		out, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *proxyServer) requests() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...), append([]string(nil), p.auth...)
}

// update.proxy carries the update's checks and downloads alone (#4522: HTTPS_PROXY on the whole service broke
// everything else the hub talks to). Its user and password reach the proxy, never the log or the app.
func TestUpdateProxyOnlyForUpdates(t *testing.T) {
	pub := newPublisher(t, "0.2.1", 202611110749)
	proxy := newProxyServer(t)
	h, _, _, _ := updatingHub(t, pub, update.Release)
	var logged bytes.Buffer
	h.logger = log.New(&logged, "", 0)
	pu, _ := url.Parse(proxy.URL)
	h.cfg.Update.Proxy = "http://user:s3cret@" + pu.Host
	h.upd.client = newUpdater(h).client // the hub's own client, not the test publisher's

	r, err := h.upd.check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := update.Download(context.Background(), h.upd.client, h.updateURL(), r.Manifest.Files[runtime.GOOS+"-"+runtime.GOARCH], t.TempDir()); err != nil {
		t.Fatal(err)
	}
	asked, auth := proxy.requests()
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:s3cret"))
	if len(asked) != 2 || !strings.HasSuffix(asked[0], testFeedPath()) || !strings.HasSuffix(asked[1], ".gz") || auth[0] != wantAuth || auth[1] != wantAuth {
		t.Fatalf("through the proxy: %v %v", asked, auth)
	}
	// Anything else the hub fetches goes as it did.
	resp, err := http.Get(pub.srv.URL + testFeedPath())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if asked, _ := proxy.requests(); len(asked) != 2 {
		t.Fatalf("another client went through the update proxy: %v", asked)
	}
	v := h.upd.view()
	h.upd.logSource()
	b, _ := json.Marshal(v)
	if v.UpdateProxy != "http://"+pu.Host || strings.Contains(string(b), "s3cret") || strings.Contains(string(b), "user") {
		t.Fatalf("the app's view of the proxy: %s", b)
	}
	if !strings.Contains(logged.String(), pu.Host) || strings.Contains(logged.String(), "s3cret") || strings.Contains(logged.String(), "user") {
		t.Fatalf("the log: %q", logged.String())
	}
}

// An update.proxy that does not read fails every check with why, and nothing goes around it directly.
func TestUpdateProxyThatDoesNotReadFailsChecks(t *testing.T) {
	pub := newPublisher(t, "0.2.1", 202611110749)
	asked := 0
	pub.asked = func(string) { asked++ }
	h, _, _, _ := updatingHub(t, pub, update.Release)
	var logged bytes.Buffer
	h.logger = log.New(&logged, "", 0)
	h.cfg.Update.Proxy = "socks5://user:s3cret@proxy.example:1080"
	h.upd.client = newUpdater(h).client
	_, err := h.upd.check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "update.proxy") || strings.Contains(err.Error(), "s3cret") || asked != 0 {
		t.Fatalf("checked around a proxy that does not read (%d requests): %v", asked, err)
	}
	h.upd.logSource()
	b, _ := json.Marshal(h.upd.view())
	if !strings.Contains(string(b), "update.proxy") || strings.Contains(string(b), "s3cret") || strings.Contains(logged.String(), "s3cret") {
		t.Fatalf("view %s, log %q", b, logged.String())
	}
}

// Node packages from the update source go through its proxy too, unless node_packages names its own; a mirror of their
// own in node_packages.url does not.
func TestNodePackagesFollowTheUpdateSource(t *testing.T) {
	h := newTestHub(t)
	h.build.UpdateURL = "https://dl.example.com/dl"
	h.cfg.Update = UpdateConfig{URL: "https://github.com/nwverse/persona/releases/latest/download", Proxy: "http://proxy.example:3128"}
	if c := h.devicesConfig(); c.NodePackagesURL != h.cfg.Update.URL || c.NodePackagesProxy != "http://proxy.example:3128" {
		t.Fatalf("from the update source: %+v", c)
	}
	h.cfg.NodePackages.Proxy = "http://other.example:8080"
	if c := h.devicesConfig(); c.NodePackagesURL != h.cfg.Update.URL || c.NodePackagesProxy != "http://other.example:8080" {
		t.Fatalf("their own proxy: %+v", c)
	}
	h.cfg.NodePackages = NodePackagesConfig{URL: "https://lan.example.com/dl"}
	if c := h.devicesConfig(); c.NodePackagesURL != "https://lan.example.com/dl" || c.NodePackagesProxy != "" {
		t.Fatalf("their own mirror: %+v", c)
	}
}

// The hub of #8108: deployed from master 150 commits after v0.5.3, by deploy.sh with no publish.update_url.
const (
	behindHubVersion = "v0.5.3-150-gc0908bfa8-202611141806"
	behindHubBuild   = "202611141806"
)

// behindHub is a hub of behindHubVersion whose build reads its releases from p, logging into the returned lines.
func behindHub(t *testing.T, p *fakePublisher) (*Hub, *syncLog) {
	t.Helper()
	h, _, _, _ := updatingHub(t, p, update.Release)
	h.build = update.Make(behindHubVersion, update.Release, behindHubBuild, p.srv.URL+"/dl")
	h.version = h.build.Version
	logs := &syncLog{}
	h.logger = log.New(logs, "", 0)
	return h, logs
}

const behindLog = "looks stopped"

// A source whose newest release is older than the hub and than the release the hub's code contains (the publish
// site's dl/, frozen on 2026-11-07) says so in GET /api/v1/hub/update, with the source in effect and its newest
// release, instead of only "up to date" (#8108). The fields there before stay as they were.
func TestUpdateSourceBehind(t *testing.T) {
	p := newPublisher(t, "v0.1.17-177-g563f7fde5b-202611071005", 202611071005)
	h, logs := behindHub(t, p)
	if _, err := h.upd.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	v, raw := getUpdate(t, h.upd)
	if !v.SourceBehind || raw["source_behind"] != true {
		t.Fatalf("source_behind = %v (raw %v), want true", v.SourceBehind, raw["source_behind"])
	}
	if v.Latest == nil || v.Latest.Version != "v0.1.17-177-g563f7fde5b-202611071005" || v.Latest.Build != 202611071005 || v.Latest.Newer {
		t.Fatalf("latest = %+v, want the source's newest release, not newer", v.Latest)
	}
	if v.UpdateURL != p.srv.URL+"/dl" || v.UpdateFrom != updateFromBuild || v.State != "idle" || !v.CanUpdate {
		t.Fatalf("update_url = %q from %q, state %q, can_update %v", v.UpdateURL, v.UpdateFrom, v.State, v.CanUpdate)
	}
	if n := logs.about(behindLog); n != 1 {
		t.Fatalf("logged the stopped source %d times: %v", n, logs.lines)
	}
	line := logs.lines[0]
	for _, want := range []string{p.srv.URL + "/dl", "(built in)", "v0.1.17-177-g563f7fde5b-202611071005", behindHubVersion, "hub.json update.url sets another"} {
		if !strings.Contains(line, want) {
			t.Errorf("the log line does not say %q: %s", want, line)
		}
	}
}

// A source as new as the hub, newer, or holding the release the hub's code starts from (GitHub Releases for a hub
// deployed from master after v0.5.3) reports and logs nothing new: no source_behind field at all.
func TestUpdateSourceNotBehind(t *testing.T) {
	for _, c := range []struct {
		name, version string
		build         int64
		newer         bool
	}{
		{"equal", behindHubVersion, 202611141806, false},
		{"newer", "0.5.4", 202611150900, true},
		{"the release the hub's code starts from", "0.5.3", 202611140822, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPublisher(t, c.version, c.build)
			h, logs := behindHub(t, p)
			for range 2 {
				if _, err := h.upd.check(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			v, raw := getUpdate(t, h.upd)
			if _, ok := raw["source_behind"]; ok || v.SourceBehind {
				t.Fatalf("source_behind = %v for a current source", raw["source_behind"])
			}
			if v.Latest == nil || v.Latest.Build != c.build || v.Latest.Newer != c.newer {
				t.Fatalf("latest = %+v, want build %d newer %v", v.Latest, c.build, c.newer)
			}
			if n := logs.about(behindLog); n != 0 {
				t.Fatalf("logged a current source as stopped: %v", logs.lines)
			}
		})
	}
}

// The log line comes once per source and newest release, not at every hourly check (or install script's re-read):
// again when the source's newest release or the source itself changes, and again after the source caught up and fell
// behind once more.
func TestUpdateSourceBehindLogsOnce(t *testing.T) {
	frozen := newPublisher(t, "v0.1.17-177-g563f7fde5b-202611071005", 202611071005)
	h, logs := behindHub(t, frozen)
	u := h.upd
	ctx := context.Background()
	check := func() {
		t.Helper()
		if _, err := u.check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		check()
	}
	u.releaseRead = u.releaseRead.Add(-2 * releaseFreshFor) // an install script reads latest.json again
	u.freshRelease(ctx)
	if n := logs.about(behindLog); n != 1 {
		t.Fatalf("three checks and a re-read logged the stopped source %d times: %v", n, logs.lines)
	}

	// hub.json update.url names another copy, as stopped: said again, as hub.json's.
	other := newPublisher(t, "0.4.0", 202611080000)
	u.client = other.srv.Client()
	h.cfg.Update.URL = other.srv.URL + "/dl"
	check()
	check()
	if n := logs.about(behindLog); n != 2 {
		t.Fatalf("a new stopped source logged %d times in all: %v", n, logs.lines)
	}
	if last := logs.lines[len(logs.lines)-1]; !strings.Contains(last, other.srv.URL+"/dl (hub.json update.url)") || !strings.Contains(last, "0.4.0") {
		t.Fatalf("the second line does not name hub.json's source and its release: %s", last)
	}

	// The source catches up, then falls behind again on the same release: said again.
	current := newPublisher(t, "0.5.3", 202611140822)
	u.client = current.srv.Client()
	h.cfg.Update.URL = current.srv.URL + "/dl"
	check()
	if v := u.view(); v.SourceBehind {
		t.Fatal("source_behind stayed after the source caught up")
	}
	u.client = other.srv.Client()
	h.cfg.Update.URL = other.srv.URL + "/dl"
	check()
	if n := logs.about(behindLog); n != 3 {
		t.Fatalf("falling behind again logged %d times in all: %v", n, logs.lines)
	}
}
