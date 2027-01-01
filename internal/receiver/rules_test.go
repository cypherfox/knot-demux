package receiver_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/cypherfox/knot-demux/internal/receiver"
)

var names = map[string]string{
	"hooks.example.com":  "93.184.216.34 2606:2800:220:1::1",
	"inside.example.com": "10.1.2.3",
	"mixed.example.com":  "93.184.216.34 127.0.0.1",
	"mixed.corp":         "10.1.2.3 10.9.0.1",
	"receiver.internal":  "10.9.0.1",
	"a.apps.internal":    "10.9.0.2",
	"apps.internal":      "10.9.0.3",
}

func lookup(_ context.Context, host string) (addrs []netip.Addr, err error) {
	for _, a := range strings.Fields(names[host]) {
		addrs = append(addrs, netip.MustParseAddr(a))
	}
	if addrs == nil {
		err = errors.New("no such host")
	}
	return addrs, err
}

func rules(t *testing.T, allowed string) receiver.Rules {
	t.Helper()
	e, err := receiver.ParseExceptions(allowed)
	if err != nil {
		t.Fatal(err)
	}
	return receiver.Rules{Allowed: e, Lookup: lookup}
}

func TestAcceptedURLsAreNormalized(t *testing.T) {
	r := rules(t, "")
	for raw, want := range map[string]string{
		"wss://hooks.example.com/knot?a=1":      "wss://hooks.example.com/knot?a=1",
		" WSS://Hooks.Example.COM:443 ":         "wss://hooks.example.com/",
		"wss://hooks.example.com:8443/A":        "wss://hooks.example.com:8443/A",
		"wss://93.184.216.34/":                  "wss://93.184.216.34/",
		"wss://[2606:2800:220:1:0:0:0:1]:443/x": "wss://[2606:2800:220:1::1]/x",
		"wss://hooks.example.com/a%2Fb":         "wss://hooks.example.com/a%2Fb",
	} {
		if got, err := r.Check(t.Context(), raw); err != nil || got != want {
			t.Errorf("Check(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestRefusedURLs(t *testing.T) {
	r := rules(t, "")
	for raw, reason := range map[string]string{
		"":                                "must start with wss://",
		"hooks.example.com":               "must start with wss://",
		"https://hooks.example.com":       "must start with wss://",
		"ws://hooks.example.com":          "must start with wss://",
		"wss://":                          "not a valid",
		"wss:///path":                     "not a valid",
		"wss://hooks.example.com:0":       "not a valid",
		"wss://hooks.example.com:99999":   "not a valid",
		"wss://hooks.example.com:":        "not a valid",
		"wss://ho oks.example.com":        "not a valid",
		"wss://hööks.example.com":         "not a valid",
		"wss://[fe80::1%25eth0]/":         "not a valid",
		"wss://user:pw@hooks.example.com": "token",
		"wss://hooks.example.com/#part":   "#",
		"wss://hooks.example.com/" + strings.Repeat("a", 2048): "long",
	} {
		got, err := r.Check(t.Context(), raw)
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("Check(%q) = %q, %v; want a reason with %q", raw, got, err, reason)
		}
	}
}

// The answer must not tell which names exist in demux's own network.
func TestPrivateAndUnknownNamesGetTheSameAnswer(t *testing.T) {
	r := rules(t, "")
	_, unknown := r.Check(t.Context(), "wss://nowhere.example.com")
	if unknown == nil || !strings.Contains(unknown.Error(), "public") {
		t.Fatalf("unknown name: %v", unknown)
	}
	r.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		if !strings.Contains(host, ".") {
			t.Errorf("looked up %q, although no public host has such a name", host)
		}
		return lookup(ctx, host)
	}
	for _, host := range []string{"inside.example.com", "mixed.example.com", "receiver.internal", "postgres", "postgres."} {
		if _, err := r.Check(t.Context(), "wss://"+host); err == nil || err.Error() != unknown.Error() {
			t.Errorf("%s: %v, want %v", host, err, unknown)
		}
	}
}

func TestOnlyPublicAddressesAreAllowed(t *testing.T) {
	r := rules(t, "")
	for _, a := range strings.Fields(`0.0.0.0 0.1.2.3 10.0.0.1 100.64.0.1 127.0.0.1 127.8.8.8 169.254.169.254
		172.16.0.1 172.31.255.255 192.0.0.8 192.0.2.1 192.88.99.1 192.168.1.1 198.18.0.1 198.51.100.1 203.0.113.1 224.0.0.1
		240.0.0.1 255.255.255.255 :: ::1 ::ffff:10.0.0.1 ::ffff:127.0.0.1 ::7f00:1 64:ff9b::a00:1 64:ff9b:1::1 100::1
		2001::1 2001:db8::1 2002:a00:1::1 3fff::1 5f00::1 fc00::1 fd12::1 fe80::1 fec0::1 ff02::1`) {
		if r.Allows("wss", "x", netip.MustParseAddr(a)) {
			t.Errorf("%s is allowed", a)
		}
	}
	for _, a := range strings.Fields(`1.1.1.1 93.184.216.34 172.15.0.1 172.32.0.1 100.63.0.1 100.128.0.1 192.167.0.1
		::ffff:1.1.1.1 2606:4700::1111 2a00:1450::1 2001:4860:4860::8888`) {
		if !r.Allows("wss", "x", netip.MustParseAddr(a)) {
			t.Errorf("%s is refused", a)
		}
	}
	if r.Allows("ws", "x", netip.MustParseAddr("1.1.1.1")) {
		t.Error("ws:// to a public address is allowed")
	}
}

func TestOperatorExceptions(t *testing.T) {
	r := rules(t, "receiver.internal,*.apps.internal 10.1.0.0/16 192.168.7.7, fd00::/8")
	for _, raw := range []string{
		"ws://receiver.internal:9000/", "wss://RECEIVER.internal/", "ws://a.apps.internal/",
		"ws://inside.example.com/", "wss://inside.example.com/", "ws://10.1.255.255/", "ws://192.168.7.7/",
		"ws://[fd12::1]/", "wss://hooks.example.com/",
	} {
		if _, err := r.Check(t.Context(), raw); err != nil {
			t.Errorf("Check(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{
		"ws://hooks.example.com/", // public, but without TLS
		"ws://apps.internal/",     // the wildcard covers only names below it
		"wss://10.2.0.1/", "ws://192.168.7.8/",
		"wss://mixed.corp/", "ws://mixed.corp/", // one address is outside the network
		"wss://xreceiver.internal/", "http://receiver.internal/",
	} {
		if _, err := r.Check(t.Context(), raw); err == nil {
			t.Errorf("Check(%q) is allowed", raw)
		}
	}
}

func TestMalformedExceptionsAreRefused(t *testing.T) {
	for _, s := range []string{"10.0.0.0/33", "*", "*.", "a.*.b", "ws://receiver", "receiver:9000", "foo/bar", "10.1.2.3/8"} {
		if _, err := receiver.ParseExceptions(s); err == nil || !strings.Contains(err.Error(), s) {
			t.Errorf("ParseExceptions(%q): error = %v, want one naming it", s, err)
		}
	}
}

// The address can have changed since the URL was checked.
func TestDialChecksTheAddressItConnectsTo(t *testing.T) {
	for _, tc := range []struct {
		scheme, host string
		want         []string // addresses tried
	}{
		{"wss", "hooks.example.com", []string{"93.184.216.34:443", "[2606:2800:220:1::1]:443"}},
		{"ws", "hooks.example.com", nil},
		{"wss", "inside.example.com", nil},
		{"wss", "mixed.example.com", []string{"93.184.216.34:443"}},
		{"wss", "unknown.example.com", nil},
		{"wss", "127.0.0.1", nil},
		{"wss", "::ffff:127.0.0.1", nil},
		{"ws", "10.9.0.1", []string{"10.9.0.1:443"}},
		{"ws", "a.apps.internal", []string{"10.9.0.2:443"}},
		// Listed by name: left to the system, which knows search domains.
		{"ws", "receiver", []string{"receiver:443"}},
	} {
		var tried []string
		r := rules(t, "receiver 10.9.0.0/16")
		r.Connect = func(_ context.Context, hostPort string) (net.Conn, error) {
			tried = append(tried, hostPort)
			return nil, errors.New("refused")
		}
		_, err := r.Dial(t.Context(), tc.scheme, net.JoinHostPort(tc.host, "443"))
		if !slices.Equal(tried, tc.want) {
			t.Errorf("%s://%s: tried %q, want %q", tc.scheme, tc.host, tried, tc.want)
		}
		if refused := errors.Is(err, receiver.ErrAddress); refused != (tc.want == nil) {
			t.Errorf("%s://%s: error = %v", tc.scheme, tc.host, err)
		}
	}
}
