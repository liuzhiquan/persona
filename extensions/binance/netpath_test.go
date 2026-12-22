package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

func envLookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func TestSandboxedMarkerAndHostProxies(t *testing.T) {
	if !sandboxed(envLookup(map[string]string{"PERSONA_EXTENSION_SANDBOXED": "1"})) {
		t.Fatal("sandbox marker not recognized")
	}
	if !sandboxed(envLookup(map[string]string{"PERSONA_EXTENSION_SANDBOXED": "1", "HTTP_PROXY": "http://proxy.example:3128"})) {
		t.Fatal("sandbox marker must be authoritative")
	}
	oldHub := map[string]string{"HTTPS_PROXY": "http://127.0.0.1:3128", "HTTP_PROXY": "http://127.0.0.1:3128",
		"https_proxy": "http://127.0.0.1:3128", "http_proxy": "http://127.0.0.1:3128",
		"ALL_PROXY": "http://127.0.0.1:3128", "all_proxy": "http://127.0.0.1:3128", "NO_PROXY": "", "no_proxy": ""}
	if !sandboxed(envLookup(oldHub)) {
		t.Fatal("old hub sandbox shape not recognized")
	}
	for name, env := range map[string]map[string]string{
		"corporate":            {"HTTP_PROXY": "http://proxy.example:3128", "HTTPS_PROXY": "http://proxy.example:3128", "NO_PROXY": ""},
		"local 127.0.0.1:7890": {"HTTP_PROXY": "http://127.0.0.1:7890"},
		"local with NO_PROXY":  {"HTTP_PROXY": "http://127.0.0.1:7890", "NO_PROXY": "localhost,127.0.0.1"},
		"mixed":                {"HTTP_PROXY": "http://127.0.0.1:3128", "HTTPS_PROXY": "http://proxy.example:3128", "NO_PROXY": ""},
		"empty":                {},
	} {
		if sandboxed(envLookup(env)) {
			t.Errorf("%s environment taken for the sandbox", name)
		}
	}
}

func TestEnvUpstreamUsesEnvironmentProxyOnlyInSandbox(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"marker", map[string]string{"PERSONA_EXTENSION_SANDBOXED": "1", "HTTPS_PROXY": "http://ext:cred@127.0.0.1:3128"},
			"http://ext:cred@127.0.0.1:3128"},
		{"old hub", map[string]string{"HTTPS_PROXY": "http://127.0.0.1:3128", "NO_PROXY": ""},
			"http://127.0.0.1:3128"},
		{"corporate outside sandbox", map[string]string{"HTTP_PROXY": "http://proxy.example.com:3128",
			"HTTPS_PROXY": "http://proxy.example.com:3128"}, ""},
		{"local outside sandbox", map[string]string{"HTTP_PROXY": "http://127.0.0.1:7890",
			"HTTPS_PROXY": "http://127.0.0.1:7890"}, ""},
		{"none", map[string]string{}, ""},
	} {
		up, err := envUpstreamFrom(envLookup(tc.env))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := ""
		if up != nil {
			got = up.String()
		}
		if got != tc.want {
			t.Errorf("%s: upstream = %q, want %q", tc.name, got, tc.want)
		}
	}
}

type connectCall struct {
	target string
	auth   string
}

type fakeConnectProxy struct {
	t        *testing.T
	ln       net.Listener
	mu       sync.Mutex
	conns    []net.Conn
	connects []connectCall
}

func newFakeConnectProxy(t *testing.T) *fakeConnectProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeConnectProxy{t: t, ln: ln}
	go p.serve()
	t.Cleanup(func() {
		_ = ln.Close()
		p.mu.Lock()
		for _, c := range p.conns {
			_ = c.Close()
		}
		p.conns = nil
		p.mu.Unlock()
	})
	return p
}

func (p *fakeConnectProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		p.conns = append(p.conns, c)
		p.mu.Unlock()
		go p.handle(c)
	}
}

func (p *fakeConnectProxy) handle(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		headers := map[string]string{}
		for {
			h, err := br.ReadString('\n')
			if err != nil {
				return
			}
			h = strings.TrimRight(h, "\r\n")
			if h == "" {
				break
			}
			if k, v, ok := strings.Cut(h, ":"); ok {
				headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != http.MethodConnect {
			return
		}
		p.mu.Lock()
		p.connects = append(p.connects, connectCall{target: fields[1], auth: headers["proxy-authorization"]})
		p.mu.Unlock()
		if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
	}
}

func (p *fakeConnectProxy) port() string {
	_, port, _ := net.SplitHostPort(p.ln.Addr().String())
	return port
}

func (p *fakeConnectProxy) calls() []connectCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.connects)
}

func (p *fakeConnectProxy) targets() []string {
	out := []string{}
	for _, c := range p.calls() {
		out = append(out, c.target)
	}
	return out
}

func dialWithProxyURL(t *testing.T, proxyPort string, env map[string]string) (net.Conn, error) {
	t.Helper()
	proxy, err := parseProxyURL("http://host.persona.internal:" + proxyPort)
	if err != nil {
		t.Fatal(err)
	}
	d := newDialer(proxy, func() (*url.URL, error) { return envUpstreamFrom(envLookup(env)) })
	return d.DialContext(context.Background(), "tcp", "api.binance.com:443")
}

func TestProxyURLDialerChainsThroughEgressProxyOnlyInSandbox(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  func(egressPort string) map[string]string
	}{
		{"marker", func(port string) map[string]string {
			return map[string]string{"PERSONA_EXTENSION_SANDBOXED": "1",
				"HTTPS_PROXY": "http://ext:cred@127.0.0.1:" + port}
		}},
		{"old hub", func(port string) map[string]string {
			return map[string]string{"HTTPS_PROXY": "http://127.0.0.1:" + port, "NO_PROXY": "", "no_proxy": ""}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			egress := newFakeConnectProxy(t)
			conn, err := dialWithProxyURL(t, "7890", tc.env(egress.port()))
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.Close()
			want := []string{"host.persona.internal:7890", "api.binance.com:443"}
			if got := egress.targets(); !slices.Equal(got, want) {
				t.Fatalf("CONNECT targets = %v, want %v", got, want)
			}
			calls := egress.calls()
			if len(calls) > 0 && tc.name == "marker" {
				wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("ext:cred"))
				if calls[0].auth != wantAuth {
					t.Fatalf("egress proxy auth = %q, want %q", calls[0].auth, wantAuth)
				}
			}
		})
	}
}

func TestProxyURLDialerDialsLoopbackDirectlyOutsideSandbox(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  func(hostProxyPort string) map[string]string
	}{
		{"no proxy", func(string) map[string]string { return map[string]string{} }},
		{"corporate proxy", func(port string) map[string]string {
			return map[string]string{"HTTP_PROXY": "http://127.0.0.1:" + port, "HTTPS_PROXY": "http://127.0.0.1:" + port,
				"no_proxy": "localhost,127.0.0.1"}
		}},
		{"local 127.0.0.1 proxy", func(port string) map[string]string {
			return map[string]string{"HTTP_PROXY": "http://127.0.0.1:" + port, "HTTPS_PROXY": "http://127.0.0.1:" + port}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			localProxy := newFakeConnectProxy(t)
			hostProxy := newFakeConnectProxy(t)
			conn, err := dialWithProxyURL(t, localProxy.port(), tc.env(hostProxy.port()))
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.Close()
			if got := localProxy.targets(); !slices.Equal(got, []string{"api.binance.com:443"}) {
				t.Fatalf("proxy_url proxy targets = %v, want only api.binance.com:443", got)
			}
			if got := hostProxy.targets(); len(got) != 0 {
				t.Fatalf("host proxy received %v; it must not be used as the egress proxy", got)
			}
		})
	}
}
