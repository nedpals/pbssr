package pbssr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const maxFetchRedirects = 5

var defaultOutboundTransport = newSafeOutboundTransport()

func newSafeOutboundTransport() *http.Transport {
	var t *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		t = base.Clone()
	} else {
		t = &http.Transport{}
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("pbssr: invalid dial address %q: %w", host, err)
			}
			addr = addr.Unmap()
			if !isPublicAddr(addr) {
				return fmt.Errorf("pbssr: SSRF protection blocked non-public address %s", addr)
			}
			return nil
		},
	}
	t.DialContext = dialer.DialContext
	return t
}

func isPublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsUnspecified() {
		return false
	}
	return true
}

type subrequestContextKey struct{}

// IsSubrequest reports whether r originated from an in-memory fetch() call during SSR.
func IsSubrequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	v, _ := r.Context().Value(subrequestContextKey{}).(bool)
	return v
}

type subrequestParams struct {
	handler              http.Handler
	allowFetch           func(*http.Request) bool
	allowJSCredentials   bool
	transport            http.RoundTripper
	disableOutboundFetch bool
	allowOutboundFetch   func(*http.Request) bool
	maxRespBytes         int
	reqHeaders           http.Header
	fetchHeaders         http.Header
	baseURL              url.URL
	resolvedURL          url.URL
	method               string
	bodyBytes            []byte
	hasBody              bool
	redirectMode         string
}

type subrequestResult struct {
	status     int
	finalURL   string
	headers    http.Header
	body       []byte
	redirected bool
	typeErr    string
	goErr      error
	ctxErr     error
}

func executeSubrequest(subCtx context.Context, p subrequestParams) subrequestResult {
	redirects := 0
	resolved := p.resolvedURL
	method := p.method
	bodyBytes := p.bodyBytes
	hasBody := p.hasBody
	headers := p.fetchHeaders

	for {
		if err := subCtx.Err(); err != nil {
			return subrequestResult{ctxErr: err}
		}

		if (resolved.Scheme != "http" && resolved.Scheme != "https") || resolved.Host == "" || resolved.User != nil || resolved.Opaque != "" {
			return subrequestResult{typeErr: "fetch: unsupported or invalid URL: " + resolved.String()}
		}

		sameOrigin := resolved.Scheme == p.baseURL.Scheme && strings.EqualFold(resolved.Host, p.baseURL.Host)
		// Modules initialized before a request can retain the Goja location's in-memory origin.
		inMemoryOrigin := resolved.Scheme == "http" && resolved.Host == "127.0.0.1"

		var bodyReader io.Reader
		if hasBody {
			bodyReader = bytes.NewReader(bodyBytes)
		}

		var res subrequestResult
		if sameOrigin || inMemoryOrigin {
			res = executeSameOriginSubrequest(subCtx, p, method, resolved, headers, bodyReader)
		} else {
			res = executeOutboundSubrequest(subCtx, p, method, resolved, headers, bodyReader)
		}
		if res.ctxErr != nil || res.typeErr != "" || res.goErr != nil {
			return res
		}

		loc := res.headers.Get("Location")
		if isRedirectStatus(res.status) && loc != "" {
			switch p.redirectMode {
			case "error":
				return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: unexpected redirect response", method, resolved.String())}
			case "manual":
				res.headers.Del("Set-Cookie")
				res.finalURL = resolved.String()
				res.redirected = redirects > 0
				return res
			case "follow":
				if redirects >= maxFetchRedirects {
					return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: too many redirects", method, resolved.String())}
				}
				nextRef, err := url.Parse(loc)
				if err != nil {
					return subrequestResult{typeErr: "fetch: invalid redirect URL: " + loc}
				}
				redirects++
				prevResolved := resolved
				resolved = *resolved.ResolveReference(nextRef)
				if resolved.Scheme != prevResolved.Scheme || !strings.EqualFold(resolved.Host, prevResolved.Host) {
					headers.Del("Authorization")
					headers.Del("Cookie")
				}
				if res.status == http.StatusSeeOther ||
					((res.status == http.StatusMovedPermanently || res.status == http.StatusFound) && method == http.MethodPost) {
					method = http.MethodGet
					bodyBytes = nil
					hasBody = false
					headers.Del("Content-Type")
					headers.Del("Content-Length")
					headers.Del("Content-Encoding")
					headers.Del("Content-Language")
					headers.Del("Content-Location")
				}
				continue
			}
		}

		res.headers.Del("Set-Cookie")
		res.finalURL = resolved.String()
		res.redirected = redirects > 0
		return res
	}
}

func executeSameOriginSubrequest(subCtx context.Context, p subrequestParams, method string, resolved url.URL, headers http.Header, bodyReader io.Reader) subrequestResult {
	if p.handler == nil {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: no HTTP handler configured for SSR", method, resolved.String())}
	}
	if !p.allowJSCredentials && (headers["Cookie"] != nil || headers["Authorization"] != nil) {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: SSR credentials must come from the host request", method, resolved.String())}
	}

	target := resolved.RequestURI()
	if target == "" {
		target = "/"
	}
	req, err := newSubrequest(method, target, bodyReader)
	if err != nil {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: invalid subrequest", method, resolved.String())}
	}
	req = req.WithContext(context.WithValue(subCtx, subrequestContextKey{}, true))
	req.Host = resolved.Host
	req.URL.Scheme = resolved.Scheme
	req.URL.Host = resolved.Host
	for k, vals := range p.reqHeaders {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	for k, vals := range headers {
		req.Header.Del(k)
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if p.allowFetch != nil && !p.allowFetch(req) {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: subrequest is not allowed during SSR", method, resolved.String())}
	}

	rec := httptest.NewRecorder()
	if p.maxRespBytes > 0 {
		limited := &limitedRecorder{ResponseRecorder: rec, remaining: p.maxRespBytes}
		p.handler.ServeHTTP(limited, req)
		if limited.exceeded {
			return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: SSR subresponse exceeded the buffer limit", method, resolved.String())}
		}
	} else {
		p.handler.ServeHTTP(rec, req)
	}

	if err := subCtx.Err(); err != nil {
		return subrequestResult{ctxErr: err}
	}

	res := rec.Result()
	respBody, readErr := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if readErr != nil {
		return subrequestResult{goErr: readErr}
	}
	return subrequestResult{
		status:  res.StatusCode,
		headers: res.Header,
		body:    respBody,
	}
}

func executeOutboundSubrequest(subCtx context.Context, p subrequestParams, method string, resolved url.URL, headers http.Header, bodyReader io.Reader) subrequestResult {
	if p.disableOutboundFetch {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: external network requests are disabled during SSR", method, resolved.String())}
	}
	req, err := http.NewRequestWithContext(subCtx, method, resolved.String(), bodyReader)
	if err != nil {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: invalid outbound request", method, resolved.String())}
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if p.allowOutboundFetch != nil && !p.allowOutboundFetch(req) {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: outbound request is not allowed during SSR", method, resolved.String())}
	}
	transport := p.transport
	if transport == nil {
		transport = defaultOutboundTransport
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		if subErr := subCtx.Err(); subErr != nil {
			return subrequestResult{ctxErr: subErr}
		}
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: %v", method, resolved.String(), err)}
	}
	var respBody []byte
	if p.maxRespBytes > 0 {
		respBody, err = io.ReadAll(io.LimitReader(resp.Body, int64(p.maxRespBytes)+1))
	} else {
		respBody, err = io.ReadAll(resp.Body)
	}
	_ = resp.Body.Close()
	if err != nil {
		if subErr := subCtx.Err(); subErr != nil {
			return subrequestResult{ctxErr: subErr}
		}
		return subrequestResult{goErr: err}
	}
	if p.maxRespBytes > 0 && len(respBody) > p.maxRespBytes {
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: SSR subresponse exceeded the buffer limit", method, resolved.String())}
	}
	return subrequestResult{
		status:  resp.StatusCode,
		headers: resp.Header,
		body:    respBody,
	}
}

func isRedirectStatus(code int) bool {
	return code == http.StatusMovedPermanently ||
		code == http.StatusFound ||
		code == http.StatusSeeOther ||
		code == http.StatusTemporaryRedirect ||
		code == http.StatusPermanentRedirect
}

// Isolate request-line parser panics while retaining server request semantics.
func newSubrequest(method, target string, body io.Reader) (req *http.Request, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("pbssr: invalid subrequest")
		}
	}()
	return httptest.NewRequest(method, target, body), nil
}

var errFetchResponseTooLarge = errors.New("pbssr: fetch response too large")

type limitedRecorder struct {
	*httptest.ResponseRecorder
	remaining int
	exceeded  bool
}

func (r *limitedRecorder) reserve(size int) bool {
	if r.exceeded || size > r.remaining {
		r.exceeded = true
		return false
	}
	r.remaining -= size
	return true
}

func (r *limitedRecorder) Write(body []byte) (int, error) {
	if !r.reserve(len(body)) {
		return 0, errFetchResponseTooLarge
	}
	return r.ResponseRecorder.Write(body)
}

func (r *limitedRecorder) WriteString(body string) (int, error) {
	if !r.reserve(len(body)) {
		return 0, errFetchResponseTooLarge
	}
	return r.ResponseRecorder.WriteString(body)
}

type contextAbortedErr struct{}

func (contextAbortedErr) Error() string { return "AbortError: The operation was aborted." }
