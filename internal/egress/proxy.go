package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const dialTimeout = 30 * time.Second

// Proxy is a forward proxy for the hosts in Allow: CONNECT tunnels (HTTPS)
// and plain HTTP requests. Everything else gets a 403.
//
// It checks the name a client asks for, not what flows through the tunnel:
// an allowed host that serves other people's content (a code host, a CDN) is
// reachable as a whole.
type Proxy struct {
	Allow Allowlist
	// Upstream is the proxy to go through, if any.
	Upstream httpproxy.Config
	Log      *slog.Logger

	// dialControl replaces refuseLocal in tests, whose servers listen on
	// the loopback address.
	dialControl func(network, address string, c syscall.RawConn) error
}

// nat64 is the prefix that holds IPv4 addresses on IPv6-only networks.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// awsMetadata6 is the EC2 metadata endpoint on IPv6, a unique local address.
var awsMetadata6 = netip.MustParseAddr("fd00:ec2::254")

// refuseLocal stops an allowed name from leading to the proxy itself or to
// a cloud metadata endpoint, whatever its DNS says. Private addresses are
// fine: that is where a private code host or registry lives.
func refuseLocal(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := ap.Addr().WithZone("").Unmap()
	if nat64.Contains(ip) {
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte(b[12:]))
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip == awsMetadata6 {
		return fmt.Errorf("%s is a local address", ip)
	}
	return nil
}

func (p *Proxy) dialer() *net.Dialer {
	c := p.dialControl
	if c == nil {
		c = refuseLocal
	}
	return &net.Dialer{Timeout: dialTimeout, Control: c}
}

// Handler serves proxy requests.
func (p *Proxy) Handler() http.Handler {
	upstream := p.Upstream.ProxyFunc()
	forward := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			// The Host header must name the host that was checked.
			r.Out.Host = r.Out.URL.Host
		},
		Transport: &http.Transport{
			Proxy:                 func(r *http.Request) (*url.URL, error) { return upstream(r.URL) },
			DialContext:           p.dialer().DialContext,
			TLSHandshakeTimeout:   dialTimeout,
			IdleConnTimeout:       time.Minute,
			ExpectContinueTimeout: time.Second,
			DisableCompression:    true,
		},
		FlushInterval: -1,
		ErrorHandler:  func(w http.ResponseWriter, r *http.Request, err error) { p.unreachable(w, r.URL.Host, err) },
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			host, port, err := net.SplitHostPort(r.Host)
			if err != nil {
				http.Error(w, "CONNECT needs host:port", http.StatusBadRequest)
				return
			}
			if !p.Allow.Allows(host, port) {
				p.refuse(w, r.Host)
				return
			}
			p.tunnel(w, r, upstream)
			return
		}
		if r.URL.Scheme != "http" || r.URL.Hostname() == "" {
			http.Error(w, "this is a forward proxy for HTTP and HTTPS", http.StatusBadRequest)
			return
		}
		port := r.URL.Port()
		if port == "" {
			port = "80"
		}
		if !p.Allow.Allows(r.URL.Hostname(), port) {
			p.refuse(w, r.URL.Host)
			return
		}
		forward.ServeHTTP(w, r)
	})
}

func (p *Proxy) refuse(w http.ResponseWriter, host string) {
	p.Log.Warn("refused", "host", host)
	http.Error(w, fmt.Sprintf("%s is not in this sandbox's egress allowlist", host), http.StatusForbidden)
}

func (p *Proxy) unreachable(w http.ResponseWriter, host string, err error) {
	p.Log.Warn("unreachable", "host", host, "error", err)
	http.Error(w, "the egress proxy could not reach "+host, http.StatusBadGateway)
}

// tunnel connects the client to the host it asked for.
func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request, upstream func(*url.URL) (*url.URL, error)) {
	// A client that has sent its last byte still wants the answer, but the
	// request's context ends then.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), dialTimeout)
	defer cancel()
	via, err := upstream(&url.URL{Scheme: "https", Host: r.Host})
	if err != nil {
		p.unreachable(w, r.Host, err)
		return
	}
	var out net.Conn
	if via == nil {
		out, err = p.dialer().DialContext(ctx, "tcp", r.Host)
	} else {
		out, err = p.connectVia(ctx, via, r.Host)
	}
	if err != nil {
		p.unreachable(w, r.Host, err)
		return
	}
	defer func() { _ = out.Close() }()
	in, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "tunnels need HTTP/1.1", http.StatusHTTPVersionNotSupported)
		return
	}
	defer func() { _ = in.Close() }()
	if _, err := io.WriteString(in, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// buf may already hold what the client sent after its request.
		_, _ = io.Copy(out, buf)
		closeWrite(out)
	}()
	_, _ = io.Copy(in, out)
	closeWrite(in)
	<-done
}

// closeWrite passes on the end of one direction; the other may still have
// data to come.
func closeWrite(c net.Conn) {
	if h, ok := c.(interface{ CloseWrite() error }); ok {
		_ = h.CloseWrite()
		return
	}
	_ = c.Close()
}

// connectVia opens a tunnel to host through another proxy.
func (p *Proxy) connectVia(ctx context.Context, via *url.URL, host string) (net.Conn, error) {
	port := via.Port()
	var d interface {
		DialContext(ctx context.Context, network, addr string) (net.Conn, error)
	} = p.dialer()
	switch via.Scheme {
	case "http":
		if port == "" {
			port = "80"
		}
	case "https":
		if port == "" {
			port = "443"
		}
		d = &tls.Dialer{NetDialer: p.dialer()}
	default:
		return nil, fmt.Errorf("the upstream proxy must be http or https, not %q", via.Scheme)
	}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(via.Hostname(), port))
	if err != nil {
		return nil, fmt.Errorf("upstream proxy: %w", err)
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: host}, Host: host, Header: http.Header{}}
	if u := via.User; u != nil {
		pw, _ := u.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pw)))
	}
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	if err := req.Write(c); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("upstream proxy: %w", err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("upstream proxy: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = c.Close()
		return nil, fmt.Errorf("upstream proxy: %s", resp.Status)
	}
	_ = c.SetDeadline(time.Time{})
	return &bufferedConn{Conn: c, r: br}, nil
}

// bufferedConn reads through r, which may hold bytes read past the
// upstream proxy's answer.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func (b *bufferedConn) CloseWrite() error {
	if h, ok := b.Conn.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return b.Close()
}

// The proxy's ports.
const (
	// Port is the proxy itself.
	Port = "3128"
	// CanaryPort answers nothing useful: a sandbox that can connect to it
	// isn't confined to Port, so the network policy isn't in force.
	CanaryPort = "3129"
)

// Environment variables `zenith-console egress-proxy` reads, besides the
// usual proxy variables (its upstream).
const (
	EnvAllow    = "EGRESS_ALLOW"
	EnvLifetime = "EGRESS_LIFETIME"
)

// Serve runs the proxy as configured through getenv until ctx ends or its
// lifetime (a safety net for a console that stopped) is over.
func Serve(ctx context.Context, getenv func(string) string, log *slog.Logger) error {
	allow, err := Parse(strings.FieldsFunc(getenv(EnvAllow), func(r rune) bool { return r == ',' }))
	if err != nil {
		return fmt.Errorf("%s: %w", EnvAllow, err)
	}
	if v := getenv(EnvLifetime); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("%s: %w", EnvLifetime, err)
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	either := func(a, b string) string {
		if v := getenv(a); v != "" {
			return v
		}
		return getenv(b)
	}
	p := &Proxy{Allow: allow, Log: log, Upstream: httpproxy.Config{
		HTTPProxy: either("HTTP_PROXY", "http_proxy"), HTTPSProxy: either("HTTPS_PROXY", "https_proxy"), NoProxy: either("NO_PROXY", "no_proxy")}}

	canary, err := net.Listen("tcp", ":"+CanaryPort)
	if err != nil {
		return err
	}
	defer func() { _ = canary.Close() }()
	go func() {
		for {
			c, err := canary.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	srv := &http.Server{Addr: ":" + Port, Handler: p.Handler(), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	log.Info("egress proxy", "addr", srv.Addr, "allow", allow.String())
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Wait returns once the proxy in this container accepts connections.
func Wait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		c, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", Port))
		if err == nil {
			return c.Close()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the egress proxy did not start: %w", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
