package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/nedpals/playground/pbssr/runtime"
)

const maxFetchRedirects = 5

type subrequestContextKey struct{}

// contextWithoutValues preserves cancellation and deadlines across origins.
type contextWithoutValues struct{ context.Context }

func (contextWithoutValues) Value(any) any { return nil }

// IsSubrequest reports whether r originated from an in-memory fetch() call during SSR.
func IsSubrequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	v, _ := r.Context().Value(subrequestContextKey{}).(bool)
	return v
}

type subrequestParams struct {
	budget               *runBudget
	observer             runtime.DecisionObserver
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

func fetchTargetKind(resolved, base url.URL) string {
	if sameOrigin(resolved, base) || (resolved.Scheme == "http" && resolved.Host == "127.0.0.1") {
		return "in_process"
	}
	return "outbound"
}

func ctxFetchReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "canceled"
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
	headers.Del("Host")
	headers.Del("Proxy-Authorization")
	hostHeaders := p.reqHeaders

	for {
		kind := fetchTargetKind(resolved, p.baseURL)
		if err := subCtx.Err(); err != nil {
			runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
				Event:      runtime.EventFetchDecision,
				Outcome:    "error",
				Reason:     ctxFetchReason(err),
				TargetKind: kind,
				Method:     method,
			})
			return subrequestResult{ctxErr: err}
		}

		var bodyReader io.Reader
		if hasBody {
			// The first upload was charged during serialization.
			if redirects > 0 {
				if err := p.budget.charge(len(bodyBytes)); err != nil {
					runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
						Event:      runtime.EventFetchDecision,
						Outcome:    "budget_exceeded",
						Reason:     "max_total_fetch_bytes",
						TargetKind: kind,
						Method:     method,
					})
					return subrequestResult{typeErr: err.Error()}
				}
			}
			bodyReader = bytes.NewReader(bodyBytes)
		}

		var res subrequestResult
		if kind == "in_process" {
			res = executeSameOriginSubrequest(subCtx, p, method, resolved, hostHeaders, headers, bodyReader)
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
				runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
					Event:      runtime.EventFetchDecision,
					Outcome:    "denied",
					Reason:     "redirect_error",
					TargetKind: kind,
					Method:     method,
					StatusCode: res.status,
				})
				return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: unexpected redirect response", method, resolved.String())}
			case "manual":
				res.headers.Del("Set-Cookie")
				res.finalURL = resolved.String()
				res.redirected = redirects > 0
				return res
			case "follow":
				if redirects >= maxFetchRedirects {
					runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
						Event:      runtime.EventFetchDecision,
						Outcome:    "denied",
						Reason:     "redirect_limit",
						TargetKind: kind,
						Method:     method,
						StatusCode: res.status,
					})
					return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: too many redirects", method, resolved.String())}
				}
				nextRef, err := url.Parse(loc)
				if err != nil {
					runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
						Event:      runtime.EventFetchDecision,
						Outcome:    "denied",
						Reason:     "invalid_redirect_url",
						TargetKind: kind,
						Method:     method,
						StatusCode: res.status,
					})
					return subrequestResult{typeErr: "fetch: invalid redirect URL: " + loc}
				}
				redirects++
				next := resolved.ResolveReference(nextRef)
				if err := normalizeFetchURL(next); err != nil {
					runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
						Event:      runtime.EventFetchDecision,
						Outcome:    "denied",
						Reason:     "invalid_redirect_url",
						TargetKind: kind,
						Method:     method,
						StatusCode: res.status,
					})
					return subrequestResult{typeErr: "fetch: invalid redirect URL: " + err.Error()}
				}
				if !sameOrigin(*next, resolved) {
					// Application-defined headers can also carry credentials.
					headers = redirectBodyHeaders(headers, hasBody)
					hostHeaders = nil
					if _, stripped := subCtx.(contextWithoutValues); !stripped {
						subCtx = contextWithoutValues{subCtx}
					}
				}
				resolved = *next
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

func redirectBodyHeaders(headers http.Header, hasBody bool) http.Header {
	next := make(http.Header)
	if hasBody {
		for _, key := range []string{"Content-Type", "Content-Encoding", "Content-Language"} {
			if values := headers.Values(key); len(values) > 0 {
				next[key] = values
			}
		}
	}
	return next
}

func emitFetchResponseErr(ctx context.Context, obs runtime.DecisionObserver, targetKind, method string, status int, err error) {
	outcome, reason := "error", "response_error"
	switch {
	case errors.Is(err, ErrResponseBodyTooLarge):
		outcome, reason = "budget_exceeded", "response_body_too_large"
	case errors.Is(err, ErrFetchBytesExceeded):
		outcome, reason = "budget_exceeded", "max_total_fetch_bytes"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		outcome, reason = "error", ctxFetchReason(err)
	}
	runtime.EmitDecision(ctx, obs, runtime.DecisionEvent{
		Event:      runtime.EventFetchDecision,
		Outcome:    outcome,
		Reason:     reason,
		TargetKind: targetKind,
		Method:     method,
		StatusCode: status,
	})
}

func executeSameOriginSubrequest(subCtx context.Context, p subrequestParams, method string, resolved url.URL, hostHeaders, headers http.Header, bodyReader io.Reader) subrequestResult {
	const kind = "in_process"
	if p.handler == nil {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     "no_handler",
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: no HTTP handler configured for SSR", method, resolved.String())}
	}
	if !p.allowJSCredentials && (headers["Cookie"] != nil || headers["Cookie2"] != nil || headers["Authorization"] != nil) {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     "js_credentials_denied",
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: SSR credentials must come from the host request", method, resolved.String())}
	}

	req, err := newSubrequest(method, resolved.RequestURI(), bodyReader)
	if err != nil {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     "invalid_subrequest",
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: invalid subrequest", method, resolved.String())}
	}
	ctx, cancel := context.WithCancel(subCtx)
	defer cancel()
	req = req.WithContext(context.WithValue(ctx, subrequestContextKey{}, true))
	req.Host = resolved.Host
	req.URL.Scheme = resolved.Scheme
	req.URL.Host = resolved.Host
	req.Header = headers.Clone()
	for k, vals := range hostHeaders {
		req.Header.Del(k)
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if p.allowFetch == nil {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     "no_policy",
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: subrequest is not allowed during SSR", method, resolved.String())}
	}
	if !p.allowFetch(req) {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     "policy_denied",
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: subrequest is not allowed during SSR", method, resolved.String())}
	}

	rec := &limitedRecorder{ResponseRecorder: httptest.NewRecorder(), ctx: ctx, cancel: cancel, budget: p.budget, limit: p.maxRespBytes}
	p.handler.ServeHTTP(rec, req)
	if rec.err != nil {
		emitFetchResponseErr(subCtx, p.observer, kind, method, 0, rec.err)
		return responseError(rec.err)
	}
	if err := subCtx.Err(); err != nil {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "error",
			Reason:     ctxFetchReason(err),
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{ctxErr: err}
	}
	res := rec.Result()
	runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
		Event:      runtime.EventFetchDecision,
		Outcome:    "allowed",
		Reason:     "policy_allowed",
		TargetKind: kind,
		Method:     method,
		StatusCode: res.StatusCode,
	})
	return subrequestResult{status: res.StatusCode, headers: res.Header, body: rec.Body.Bytes()}
}

func responseError(err error) subrequestResult {
	switch err {
	case ErrResponseBodyTooLarge:
		return subrequestResult{typeErr: "fetch: SSR subresponse exceeded the buffer limit"}
	case ErrFetchBytesExceeded:
		return subrequestResult{typeErr: err.Error()}
	default:
		return subrequestResult{goErr: err}
	}
}

func executeOutboundSubrequest(subCtx context.Context, p subrequestParams, method string, resolved url.URL, headers http.Header, bodyReader io.Reader) subrequestResult {
	const kind = "outbound"
	if p.disableOutboundFetch || p.allowOutboundFetch == nil {
		reason := "no_policy"
		if p.disableOutboundFetch {
			reason = "outbound_disabled"
		}
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     reason,
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: external network requests are disabled during SSR", method, resolved.String())}
	}
	ctx, cancel := context.WithCancel(subCtx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, resolved.String(), bodyReader)
	if err != nil {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     "invalid_request",
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: invalid outbound request", method, resolved.String())}
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if !p.allowOutboundFetch(req) {
		runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    "denied",
			Reason:     "policy_denied",
			TargetKind: kind,
			Method:     method,
		})
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: outbound request is not allowed during SSR", method, resolved.String())}
	}
	transport := p.transport
	if transport == nil {
		transport = defaultOutboundTransport
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		if subErr := subCtx.Err(); subErr != nil {
			runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
				Event:      runtime.EventFetchDecision,
				Outcome:    "error",
				Reason:     ctxFetchReason(subErr),
				TargetKind: kind,
				Method:     method,
			})
			return subrequestResult{ctxErr: subErr}
		}
		if errors.Is(err, errSSRFBlocked) {
			runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
				Event:      runtime.EventFetchDecision,
				Outcome:    "denied",
				Reason:     "ssrf_blocked",
				TargetKind: kind,
				Method:     method,
			})
		} else {
			runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
				Event:      runtime.EventFetchDecision,
				Outcome:    "error",
				Reason:     "transport_error",
				TargetKind: kind,
				Method:     method,
			})
		}
		return subrequestResult{typeErr: fmt.Sprintf("fetch: %s %s: %v", method, resolved.String(), err)}
	}
	defer resp.Body.Close()
	reader := &responseReader{ctx: ctx, body: resp.Body, budget: p.budget, remaining: p.maxRespBytes}
	if reader.remaining <= 0 {
		reader.remaining = -1
	}
	respBody, err := io.ReadAll(reader)
	if err != nil {
		cancel()
		if subErr := subCtx.Err(); subErr != nil {
			runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
				Event:      runtime.EventFetchDecision,
				Outcome:    "error",
				Reason:     ctxFetchReason(subErr),
				TargetKind: kind,
				Method:     method,
				StatusCode: resp.StatusCode,
			})
			return subrequestResult{ctxErr: subErr}
		}
		emitFetchResponseErr(subCtx, p.observer, kind, method, resp.StatusCode, err)
		return responseError(err)
	}
	runtime.EmitDecision(subCtx, p.observer, runtime.DecisionEvent{
		Event:      runtime.EventFetchDecision,
		Outcome:    "allowed",
		Reason:     "policy_allowed",
		TargetKind: kind,
		Method:     method,
		StatusCode: resp.StatusCode,
	})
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

type responseReader struct {
	ctx       context.Context
	body      io.Reader
	budget    *runBudget
	remaining int
}

func (r *responseReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	// Probe for EOF only at a boundary. Never add one to a configured
	// limit (which may be MaxInt), or return the probe byte to the caller.
	size := min(len(p), 32<<10)
	if r.remaining >= 0 {
		size = min(size, max(1, r.remaining))
	}
	reserved, err := r.budget.reserveRead(r.ctx, size)
	if err != nil {
		return 0, err
	}
	n, err := r.body.Read(p[:max(1, reserved)])
	if chargeErr := r.budget.finishRead(reserved, n); chargeErr != nil {
		return 0, chargeErr
	}
	if r.remaining >= 0 {
		if n > r.remaining {
			return 0, ErrResponseBodyTooLarge
		}
		r.remaining -= n
	}
	return n, err
}

type limitedRecorder struct {
	*httptest.ResponseRecorder
	ctx    context.Context
	cancel context.CancelFunc
	budget *runBudget
	limit  int
	err    error
}

func (r *limitedRecorder) reserve(size int) error {
	if r.err != nil {
		return r.err
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if r.limit > 0 && size > r.limit-r.Body.Len() {
		r.err = ErrResponseBodyTooLarge
	} else {
		r.err = r.budget.charge(size)
	}
	if r.err != nil {
		r.cancel()
	}
	return r.err
}

func (r *limitedRecorder) Write(body []byte) (int, error) {
	if err := r.reserve(len(body)); err != nil {
		return 0, err
	}
	return r.ResponseRecorder.Write(body)
}

func (r *limitedRecorder) WriteString(body string) (int, error) {
	if err := r.reserve(len(body)); err != nil {
		return 0, err
	}
	return r.ResponseRecorder.WriteString(body)
}

type contextAbortedErr struct{}

func (contextAbortedErr) Error() string { return "AbortError: The operation was aborted." }
