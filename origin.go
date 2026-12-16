package pbssr

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	whatwg "github.com/nationallibraryofnorway/whatwg-url/url"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/internal/httpcontract"
)

// ErrInvalidProxyOrigin indicates missing, malformed, or unapproved origin
// metadata from a configured proxy peer.
var ErrInvalidProxyOrigin = httpcontract.ErrInvalidProxyOrigin

// TrustedProxyPolicy allows an explicitly configured, directly connected proxy
// to select a canonical origin. Its zero value trusts no peers.
type TrustedProxyPolicy struct {
	peers   map[netip.Addr]struct{}
	origins map[string]struct{}
}

// NewTrustedProxyPolicy configures exact peer IPs and permitted HTTP(S) origins.
// The directly connected proxy must overwrite X-Forwarded-Host and
// X-Forwarded-Proto with one value each and remove Forwarded and
// X-Forwarded-Port. PBSSR accepts no appended origin chains. The server must
// preserve the actual socket peer in Request.RemoteAddr.
func NewTrustedProxyPolicy(peers []netip.Addr, origins []string) (*TrustedProxyPolicy, error) {
	if len(peers) == 0 || len(origins) == 0 {
		return nil, errors.New("pbssr: trusted proxy policy requires peer IPs and allowed origins")
	}
	p := &TrustedProxyPolicy{
		peers:   make(map[netip.Addr]struct{}, len(peers)),
		origins: make(map[string]struct{}, len(origins)),
	}
	for _, peer := range peers {
		if !peer.IsValid() || peer.Zone() != "" || peer.Unmap().IsUnspecified() || peer.Unmap().IsMulticast() {
			return nil, errors.New("pbssr: trusted proxy requires an unscoped unicast peer IP")
		}
		p.peers[peer.Unmap()] = struct{}{}
	}
	for _, raw := range origins {
		origin, err := parseCanonicalOrigin(raw)
		if raw == "" || err != nil {
			return nil, errors.New("pbssr: trusted proxy requires explicit HTTP(S) origins")
		}
		p.origins[origin.Scheme+"://"+origin.Host] = struct{}{}
	}
	return p, nil
}

type resolvedFetchOptions struct {
	FetchOptions
	origin url.URL
	// prepared is a single immutable snapshot of mutable inputs (headers and
	// serialized Context) created once per prepared execution. It is shared by
	// cache key selection, miss rendering and permitted background refresh.
	prepared *preparedFetchInput
}

func resolveFetchOptions(req *http.Request, opts FetchOptions, proxy *TrustedProxyPolicy) (resolvedFetchOptions, error) {
	var origin *url.URL
	var err error
	if opts.Origin == "" && proxy != nil && proxy.trustsPeer(req) {
		origin, err = proxy.resolve(req.Header)
	} else {
		origin, err = parseCanonicalOrigin(opts.Origin)
	}
	if err != nil {
		return resolvedFetchOptions{}, err
	}
	opts.Origin = origin.Scheme + "://" + origin.Host
	return resolvedFetchOptions{FetchOptions: opts, origin: *origin}, nil
}

func parseCanonicalOrigin(raw string) (*url.URL, error) {
	origin, err := fetch.ParseOrigin(raw)
	if err != nil {
		return nil, err
	}
	// JavaScript URL uses WHATWG parsing. Require it to agree with Go about
	// the authority, including alternate numeric IPv4 spellings.
	browser, err := whatwg.Parse(origin.String())
	if err != nil || browser.Host() != origin.Host {
		return nil, errors.New("pbssr: origin authority must agree with JavaScript URL parsing")
	}
	return origin, nil
}

func (p *TrustedProxyPolicy) trustsPeer(req *http.Request) bool {
	if req == nil || IsSubrequest(req) {
		return false
	}
	peer, err := netip.ParseAddrPort(req.RemoteAddr)
	if err != nil || peer.Addr().Zone() != "" {
		return false
	}
	_, ok := p.peers[peer.Addr().Unmap()]
	return ok
}

func (p *TrustedProxyPolicy) resolve(headers http.Header) (*url.URL, error) {
	var host, scheme string
	for name, values := range headers {
		switch strings.ToLower(name) {
		case "forwarded", "x-forwarded-port":
			return nil, fmt.Errorf("%w: conflicting origin headers", ErrInvalidProxyOrigin)
		case "x-forwarded-host":
			if host != "" || len(values) != 1 || values[0] == "" || strings.ContainsAny(values[0], ",/?#@%\\") {
				return nil, fmt.Errorf("%w: expected one forwarded authority", ErrInvalidProxyOrigin)
			}
			host = values[0]
		case "x-forwarded-proto":
			if scheme != "" || len(values) != 1 {
				return nil, fmt.Errorf("%w: expected one forwarded scheme", ErrInvalidProxyOrigin)
			}
			scheme = strings.ToLower(values[0])
			if scheme != "http" && scheme != "https" {
				return nil, fmt.Errorf("%w: expected an HTTP or HTTPS scheme", ErrInvalidProxyOrigin)
			}
		}
	}
	if host == "" || scheme == "" {
		return nil, fmt.Errorf("%w: forwarded host and scheme are required", ErrInvalidProxyOrigin)
	}
	origin, err := parseCanonicalOrigin(scheme + "://" + host)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed authority", ErrInvalidProxyOrigin)
	}
	if _, allowed := p.origins[origin.Scheme+"://"+origin.Host]; !allowed {
		return nil, fmt.Errorf("%w: origin is outside the allowlist", ErrInvalidProxyOrigin)
	}
	return origin, nil
}
