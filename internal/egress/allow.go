// Package egress is the sandboxes' network allowlist: which hosts a list
// names, and the forward proxy that lets sandboxes reach only those.
//
// The proxy runs next to each sandbox (`zenith-console egress-proxy`, from
// the console's image). The sandbox has no other way out: the executors put
// it on a network that reaches only the proxy, so a program that ignores the
// proxy variables gets no network instead of an open one.
package egress

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Allowlist is a parsed list of hosts. The zero value allows nothing.
type Allowlist struct {
	entries []entry
}

type entry struct {
	host       string // lower case, no trailing dot; an IP address in its shortest form
	subdomains bool   // host's subdomains, not host itself
	port       string // "" = 80 and 443
}

var hostName = regexp.MustCompile(`^([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

// Parse reads a list of hosts: "github.com" (ports 80 and 443),
// "*.example.com" (its subdomains, not example.com itself), or either with
// one port, "registry.internal:8443". IP addresses are hosts too; an IPv6
// address with a port goes in brackets.
func Parse(hosts []string) (Allowlist, error) {
	var a Allowlist
	var errs []error
	for _, s := range hosts {
		e, err := parseEntry(s)
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", s, err))
			continue
		}
		a.entries = append(a.entries, e)
	}
	return a, errors.Join(errs...)
}

func parseEntry(s string) (entry, error) {
	if strings.ContainsAny(s, "/@") {
		return entry{}, errors.New("give a host name, not a URL or an address range")
	}
	e := entry{host: s}
	if ip, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		e.host = ip.Unmap().String()
		return e, nil
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return entry{}, fmt.Errorf("%q is not a port", p)
		}
		e.host, e.port = h, p
	}
	e.host, e.subdomains = strings.CutPrefix(e.host, "*.")
	e.host = normalize(e.host)
	if ip, err := netip.ParseAddr(e.host); err == nil {
		if e.subdomains {
			return entry{}, errors.New("an IP address has no subdomains")
		}
		e.host = ip.Unmap().String()
		return e, nil
	}
	if len(e.host) > 253 || !hostName.MatchString(e.host) {
		return entry{}, errors.New("not a host name (a wildcard is only allowed as a leading \"*.\")")
	}
	return e, nil
}

// normalize gives a host the form entries have.
func normalize(host string) string {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// Empty reports whether the list names no host.
func (a Allowlist) Empty() bool { return len(a.entries) == 0 }

// Allows reports whether the list names host (a name or an IP address,
// without brackets) with port. Names are compared as written, never by what
// they resolve to.
func (a Allowlist) Allows(host, port string) bool {
	host = normalize(host)
	return slices.ContainsFunc(a.entries, func(e entry) bool {
		if e.port != port && (e.port != "" || (port != "443" && port != "80")) {
			return false
		}
		if e.subdomains {
			return strings.HasSuffix(host, "."+e.host)
		}
		return host == e.host
	})
}

// String is the list in the form Parse reads, comma-separated.
func (a Allowlist) String() string {
	out := make([]string, len(a.entries))
	for i, e := range a.entries {
		h := e.host
		if e.subdomains {
			h = "*." + h
		}
		if e.port != "" {
			h = net.JoinHostPort(h, e.port)
		}
		out[i] = h
	}
	return strings.Join(out, ",")
}
