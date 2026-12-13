package fetch

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"testing"
)

func TestPublicOutboundAddresses(t *testing.T) {
	for _, raw := range []string{
		"0.1.2.3", "127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.0.1",
		"169.254.10.20", "100.64.0.1", "192.0.0.9", "192.0.2.1", "192.88.99.1",
		"198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "::ffff:100.64.0.1", "fc00::1", "fe80::1", "ff02::1",
		"64:ff9b::1", "100::1", "2001::1", "2001:db8::1", "2002::1", "3fff::1", "5f00::1",
		"2606:4700::1111%local",
	} {
		if isPublicAddr(netip.MustParseAddr(raw)) {
			t.Errorf("%s was allowed", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "::ffff:8.8.8.8", "2606:4700::1111"} {
		if !isPublicAddr(netip.MustParseAddr(raw)) {
			t.Errorf("%s was denied", raw)
		}
	}
}

func TestDialPublicChecksResolutionAndDialsOnlyCheckedIPs(t *testing.T) {
	dialErr := errors.New("fake dial outcome")
	tests := []struct {
		name    string
		host    string
		answers []netip.Addr
		want    []string
	}{
		{"public answers", "api.example", []netip.Addr{netip.MustParseAddr("::ffff:8.8.8.8"), netip.MustParseAddr("2606:4700::1111")}, []string{"8.8.8.8:443", "[2606:4700::1111]:443"}},
		{"mixed answers", "api.example", []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("192.0.2.1")}, nil},
		{"no answers", "api.example", nil, nil},
		{"public literal", "8.8.8.8", nil, []string{"8.8.8.8:443"}},
		{"mapped special-use literal", "::ffff:192.0.2.1", nil, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var dialed []string
			var lookups int
			_, err := dialPublic(t.Context(), "tcp", net.JoinHostPort(test.host, "443"),
				func(_ context.Context, network, host string) ([]netip.Addr, error) {
					lookups++
					if network != "ip" || host != test.host {
						t.Fatalf("unexpected lookup %s %s", network, host)
					}
					return test.answers, nil
				},
				func(_ context.Context, network, address string) (net.Conn, error) {
					if network != "tcp" {
						t.Fatalf("unexpected dial network %s", network)
					}
					dialed = append(dialed, address)
					return nil, dialErr
				},
			)
			wantLookups := 1
			if _, err := netip.ParseAddr(test.host); err == nil {
				wantLookups = 0
			}
			if err == nil || errors.Is(err, dialErr) != (test.want != nil) || lookups != wantLookups || !reflect.DeepEqual(dialed, test.want) {
				t.Fatalf("dialed %v, lookups=%d, err=%v. Want %v, lookups=%d", dialed, lookups, err, test.want, wantLookups)
			}
		})
	}
}

func TestSafeTransportIgnoresAmbientProxyDialAndTLSSettings(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example:8080")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:8080")
	t.Setenv("NO_PROXY", "")

	defaultTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = defaultTransport })
	http.DefaultTransport = &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("ambient TLS dial")
		},
		Dial: func(string, string) (net.Conn, error) {
			return nil, errors.New("ambient dial")
		},
		TLSClientConfig: &tls.Config{ServerName: "ambient.example"},
	}

	transport := newSafeOutboundTransport()
	if transport.Proxy != nil || transport.Dial != nil || transport.DialTLS != nil ||
		transport.DialTLSContext != nil || transport.TLSClientConfig != nil || transport.TLSNextProto != nil {
		t.Fatal("built-in outbound transport inherited HTTP defaults")
	}
	direct := errors.New("fake direct dial")
	calls := make(chan string, 2)
	transport.DialContext = func(_ context.Context, _, address string) (net.Conn, error) {
		calls <- address
		return nil, direct
	}
	for _, scheme := range []string{"http", "https"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, scheme+"://api.example:8443/data", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := transport.RoundTrip(req); !errors.Is(err, direct) {
			t.Fatalf("%s RoundTrip returned %v", scheme, err)
		}
		if got := <-calls; got != "api.example:8443" {
			t.Fatalf("%s dialed %q", scheme, got)
		}
	}
}
