package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/net/http/httpproxy"
)

func mustParse(t *testing.T, hosts ...string) Allowlist {
	t.Helper()
	a, err := Parse(hosts)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAllows(t *testing.T) {
	a := mustParse(t, "GitHub.com.", "*.example.com", "registry.internal:8443", "10.0.0.5:3000", "[2001:db8::1]:8080", "2001:DB8::2")
	for addr, want := range map[string]bool{
		"github.com:443":          true,
		"GITHUB.com.:80":          true,
		"github.com:22":           false,
		"api.github.com:443":      false,
		"github.com.evil.com:443": false,
		"evilgithub.com:443":      false,
		"a.example.com:443":       true,
		"a.b.example.com:443":     true,
		"example.com:443":         false,
		"notexample.com:443":      false,
		"registry.internal:8443":  true,
		"registry.internal:443":   false,
		"10.0.0.5:3000":           true,
		"[::ffff:10.0.0.5]:3000":  true,
		"10.0.0.5:443":            false,
		"[2001:db8:0::1]:8080":    true,
		"[2001:db8::2]:443":       true,
		":443":                    false,
	} {
		h, p, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.Allows(h, p); got != want {
			t.Errorf("Allows(%s) = %v", addr, got)
		}
	}
	if (Allowlist{}).Allows("github.com", "443") {
		t.Error("an empty list allows a host")
	}
	// The proxy gets the list as text.
	if again := mustParse(t, strings.Split(a.String(), ",")...); again.String() != a.String() || !again.Allows("10.0.0.5", "3000") || !again.Allows("2001:db8::1", "8080") {
		t.Errorf("String = %q", a.String())
	}
}

func TestParseErrors(t *testing.T) {
	for _, s := range []string{"https://github.com", "10.0.0.0/8", "*", "*.", "a.*.com", "git*.com", "host:0", "host:http", "host:99999", "*.10.0.0.1", "user@host", "a b", ""} {
		if _, err := Parse([]string{s}); err == nil {
			t.Errorf("Parse(%q) succeeded", s)
		}
	}
}

func TestRefuseLocal(t *testing.T) {
	for addr, ok := range map[string]bool{
		"140.82.112.3:443": true, "10.0.0.5:443": true, "[2606:50c0::1]:443": true, "[64:ff9b::8c52:7003]:443": true, "[fd00::1]:443": true,
		"127.0.0.1:80": false, "169.254.169.254:80": false, "0.0.0.0:80": false, "[::1]:80": false, "[fe80::1%eth0]:80": false,
		"[::ffff:169.254.169.254]:80": false, "[fd00:ec2::254]:80": false, "[64:ff9b::a9fe:a9fe]:80": false, "224.0.0.1:80": false,
	} {
		if err := refuseLocal("tcp", addr, nil); (err == nil) != ok {
			t.Errorf("refuseLocal(%s) = %v", addr, err)
		}
	}
}

// start runs a proxy on the loopback address, where it may dial anything.
func start(t *testing.T, p *Proxy) *url.URL {
	t.Helper()
	p.Log = slog.New(slog.DiscardHandler)
	p.dialControl = func(string, string, syscall.RawConn) error { return nil }
	srv := httptest.NewServer(p.Handler())
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u
}

func client(proxy *url.URL) *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // a test server's certificate
}

func get(t *testing.T, c *http.Client, u string) (int, string, error) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

func TestProxy(t *testing.T) {
	hello := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "hello "+r.Host) })
	plain, secure, other := httptest.NewServer(hello), httptest.NewTLSServer(hello), httptest.NewTLSServer(hello)
	defer plain.Close()
	defer secure.Close()
	defer other.Close()
	proxy := start(t, &Proxy{Allow: mustParse(t, plain.Listener.Addr().String(), secure.Listener.Addr().String())})
	c := client(proxy)

	for _, s := range []*httptest.Server{plain, secure} {
		if code, body, err := get(t, c, s.URL); err != nil || code != 200 || body != "hello "+s.Listener.Addr().String() {
			t.Errorf("%s = %d %q %v", s.URL, code, body, err)
		}
	}
	if _, _, err := get(t, c, other.URL); err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("a host that isn't listed: %v", err)
	}
	if code, body, err := get(t, c, "http://example.com/"); err != nil || code != 403 || !strings.Contains(body, "example.com is not in this sandbox's egress allowlist") {
		t.Errorf("a plain request to a host that isn't listed = %d %q %v", code, body, err)
	}
	// The Host header can't name another host than the one checked.
	conn, err := net.Dial("tcp", proxy.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET "+plain.URL+"/ HTTP/1.1\r\nHost: other.example.com\r\nConnection: close\r\n\r\n")
	if b, _ := io.ReadAll(conn); !strings.HasSuffix(string(b), "hello "+plain.Listener.Addr().String()) {
		t.Errorf("with another Host header: %q", b)
	}
}

// TestTunnelHalfClose checks that a client that has sent everything still
// gets the whole answer, and that bytes sent along with the CONNECT arrive.
func TestTunnelHalfClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		b, _ := io.ReadAll(c) // until the client's end
		_, _ = c.Write(append([]byte("got "), b...))
	}()
	proxy := start(t, &Proxy{Allow: mustParse(t, ln.Addr().String())})
	c, err := net.Dial("tcp", proxy.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	addr := ln.Addr().String()
	_, _ = io.WriteString(c, "CONNECT "+addr+" HTTP/1.1\r\nHost: "+addr+"\r\n\r\nearly")
	_ = c.(*net.TCPConn).CloseWrite()
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT = %v %v", resp, err)
	}
	if b, _ := io.ReadAll(br); string(b) != "got early" {
		t.Errorf("answer = %q", b)
	}
}

func TestUpstream(t *testing.T) {
	hello := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello") })
	plain, secure, direct := httptest.NewServer(hello), httptest.NewTLSServer(hello), httptest.NewTLSServer(hello)
	defer plain.Close()
	defer secure.Close()
	defer direct.Close()
	addr := func(s *httptest.Server) string { return s.Listener.Addr().String() }

	// The upstream is this same proxy, behind a login.
	inner := &Proxy{Allow: mustParse(t, addr(plain), addr(secure)), Log: slog.New(slog.DiscardHandler),
		dialControl: func(string, string, syscall.RawConn) error { return nil }}
	var seen []string
	h := inner.Handler()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNz" { // user:pass
			http.Error(w, "login", http.StatusProxyAuthRequired)
			return
		}
		seen = append(seen, r.Method+" "+r.Host)
		h.ServeHTTP(w, r)
	}))
	defer up.Close()

	allow := mustParse(t, addr(plain), addr(secure), addr(direct), "blocked-upstream.example.com")
	// "localhost" and loopback addresses never go through a proxy by
	// default, so ask the proxy function directly for these.
	p := &Proxy{Allow: allow, Upstream: httpproxy.Config{}}
	proxy := start(t, p)
	via, _ := url.Parse("http://user:pass@" + addr(up))
	conn, err := p.connectVia(t.Context(), via, addr(secure))
	if err != nil {
		t.Fatal(err)
	}
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // a test server's certificate
	if err := tc.Handshake(); err != nil {
		t.Errorf("TLS through the upstream: %v", err)
	}
	_ = tc.Close()
	if len(seen) != 1 || seen[0] != "CONNECT "+addr(secure) {
		t.Errorf("upstream saw %q", seen)
	}
	if _, err := p.connectVia(t.Context(), via, "blocked-upstream.example.com:443"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("refused by the upstream: %v", err)
	}
	via.User = nil
	if _, err := p.connectVia(t.Context(), via, addr(secure)); err == nil || !strings.Contains(err.Error(), "407") {
		t.Errorf("without the login: %v", err)
	}
	if code, _, err := get(t, client(proxy), direct.URL); err != nil || code != 200 {
		t.Errorf("direct = %d %v", code, err)
	}

	// Names do go through it.
	p2 := &Proxy{Allow: mustParse(t, "named.example.com"), Upstream: httpproxy.Config{HTTPProxy: "http://user:pass@" + addr(up), HTTPSProxy: "http://user:pass@" + addr(up)}}
	c := client(start(t, p2))
	seen = nil
	if code, _, err := get(t, c, "http://named.example.com/"); err != nil || code != 403 {
		t.Errorf("plain = %d %v", code, err)
	}
	if _, _, err := get(t, c, "https://named.example.com/"); err == nil {
		t.Error("the upstream refuses this host")
	}
	if len(seen) != 2 || seen[0] != "GET named.example.com" || seen[1] != "CONNECT named.example.com:443" {
		t.Errorf("upstream saw %q", seen)
	}
}

func TestServeSettings(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for k, v := range map[string]string{EnvAllow: "https://x", EnvLifetime: "soon"} {
		get := func(n string) string {
			if n == k {
				return v
			}
			return ""
		}
		if err := Serve(context.Background(), get, log); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
}
