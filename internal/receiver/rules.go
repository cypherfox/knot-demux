// Package receiver decides which addresses demux may connect to on behalf of
// its tenants, so that a sink cannot probe the network demux runs in.
package receiver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxURLLength  = 2048
	lookupTimeout = 5 * time.Second
	// attemptTimeout leaves time to try another address of the same host.
	attemptTimeout = 4 * time.Second
)

var (
	errScheme  = errors.New("the URL must start with wss://")
	errInvalid = errors.New("this is not a valid URL: use one such as wss://receiver.example.com/events")
	// ErrAddress is the same answer for unknown and for private names, as the difference
	// would tell which names exist in demux's own network.
	ErrAddress = errors.New("the host must have a public address")
)

// LookupFunc resolves a host name.
type LookupFunc func(ctx context.Context, host string) ([]netip.Addr, error)

// ConnectFunc opens a TCP connection to a host and port.
type ConnectFunc func(ctx context.Context, hostPort string) (net.Conn, error)

// LookupDNS resolves a name exactly as written. Without the final dot, the
// search domains of a Kubernetes pod would apply, which slow down unknown names
// and so tell them from private ones.
func LookupDNS(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", strings.TrimSuffix(host, ".")+".")
}

// Rules check the URLs of sinks: they must use TLS and a public address,
// unless the operator allows an exception.
type Rules struct {
	Allowed Exceptions
	Lookup  LookupFunc
	// Connect replaces the network in tests.
	Connect ConnectFunc
}

// Check returns the URL in its normalized form, in which equal targets have
// equal URLs, or an error that may be shown to the user.
//
// A name can resolve to another address later, so a connection must also pass
// Allows.
func (r Rules) Check(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > maxURLLength {
		return "", fmt.Errorf("the URL is too long: at most %d characters are allowed", maxURLLength)
	}
	scheme, _, found := strings.Cut(raw, "://")
	scheme = strings.ToLower(scheme)
	if !found || (scheme != "wss" && scheme != "ws") {
		return "", errScheme
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errInvalid
	}
	if u.User != nil {
		return "", errors.New("the URL must not contain a user name or password: use the token instead")
	}
	if strings.Contains(raw, "#") {
		return "", errors.New("the URL must not contain a # part, because receivers never see it")
	}
	if err := normalize(u); err != nil {
		return "", err
	}

	host := u.Hostname()
	addrs := []netip.Addr{}
	if addr, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, addr)
	} else if !r.Allowed.host(host) {
		ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
		defer cancel()
		// No public host has a name without a dot.
		if strings.Contains(strings.TrimSuffix(host, "."), ".") {
			addrs, err = r.Lookup(ctx, host)
		}
		if err != nil || len(addrs) == 0 {
			addrs = []netip.Addr{{}} // the zero address is never allowed
		}
	}
	for _, addr := range addrs {
		if !r.Allows(scheme, host, addr) {
			if scheme == "ws" {
				return "", errScheme
			}
			return "", ErrAddress
		}
	}
	return u.String(), nil
}

// Dial connects to a host and port if the rules allow the address at this
// moment. It returns ErrAddress if they don't.
func (r Rules) Dial(ctx context.Context, scheme, hostPort string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		return nil, err
	}
	connect := r.Connect
	if connect == nil {
		connect = func(ctx context.Context, hostPort string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp", hostPort)
		}
	}
	if r.Allowed.host(host) {
		return connect(ctx, hostPort)
	}
	var addrs []netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, addr)
	} else {
		lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
		defer cancel()
		// Whether a name exists is as secret as its address.
		if addrs, err = r.Lookup(lookup, host); err != nil {
			return nil, ErrAddress
		}
	}
	failure := ErrAddress
	for _, addr := range addrs {
		if !r.Allows(scheme, host, addr) {
			continue
		}
		attempt, cancel := context.WithTimeout(ctx, attemptTimeout)
		conn, err := connect(attempt, net.JoinHostPort(addr.Unmap().String(), port))
		cancel()
		if err == nil {
			return conn, nil
		}
		failure = err
	}
	return nil, failure
}

var hostName = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_.-]*[a-z0-9_])?\.?$`)

func normalize(u *url.URL) error {
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return errInvalid
		}
		if host = addr.String(); addr.Is6() {
			host = "[" + host + "]"
		}
	} else if !hostName.MatchString(host) {
		return errInvalid
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") {
		return errInvalid
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return errInvalid
		}
		if port = strconv.Itoa(n); port == map[string]string{"wss": "443", "ws": "80"}[u.Scheme] {
			port = ""
		}
	}
	u.Host = host
	if port != "" {
		u.Host += ":" + port
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return nil
}

// Allows reports whether demux may connect to this address of a host.
func (r Rules) Allows(scheme, host string, addr netip.Addr) bool {
	return r.Allowed.host(host) || r.Allowed.addr(addr) || (scheme == "wss" && public(addr))
}

// Special-purpose networks that are not for public services, from the IANA
// registries. Some embed an IPv4 address and could lead back to a private one.
var special = prefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15",
	"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
	"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
)

// All public IPv6 addresses are assigned from here.
var globalIPv6 = netip.MustParsePrefix("2000::/3")

func prefixes(list ...string) (out []netip.Prefix) {
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func public(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || (addr.Is6() && !globalIPv6.Contains(addr)) {
		return false
	}
	return !slices.ContainsFunc(special, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// Exceptions are the hosts and networks an operator allows although they break
// the rules. Plain ws:// is allowed for them too.
type Exceptions struct {
	hosts    []string // names, or "*.example.com" for all names below
	networks []netip.Prefix
}

// ParseExceptions reads host names, addresses and networks, separated by
// commas or spaces.
func ParseExceptions(list string) (Exceptions, error) {
	var e Exceptions
	for _, item := range strings.FieldsFunc(strings.ToLower(list), func(r rune) bool {
		return strings.ContainsRune(", \t\r\n", r)
	}) {
		if addr, err := netip.ParseAddr(item); err == nil && addr.Zone() == "" {
			addr = addr.Unmap()
			e.networks = append(e.networks, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		if network, err := netip.ParsePrefix(item); err == nil {
			if network != network.Masked() {
				return Exceptions{}, fmt.Errorf("%q is not a network: did you mean %s?", item, network.Masked())
			}
			e.networks = append(e.networks, network)
			continue
		}
		if !hostName.MatchString(strings.TrimPrefix(item, "*.")) {
			return Exceptions{}, fmt.Errorf("%q is not a host name, *.domain, address or network", item)
		}
		e.hosts = append(e.hosts, strings.TrimSuffix(item, "."))
	}
	return e, nil
}

// String lists the exceptions, separated by spaces.
func (e Exceptions) String() string {
	out := slices.Clone(e.hosts)
	for _, n := range e.networks {
		out = append(out, n.String())
	}
	return strings.Join(out, " ")
}

func (e Exceptions) host(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	return slices.ContainsFunc(e.hosts, func(allowed string) bool {
		if domain, wildcard := strings.CutPrefix(allowed, "*"); wildcard {
			return strings.HasSuffix(name, domain)
		}
		return name == allowed
	})
}

func (e Exceptions) addr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return slices.ContainsFunc(e.networks, func(n netip.Prefix) bool { return n.Contains(addr) })
}
