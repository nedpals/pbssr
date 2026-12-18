// Package httpcontract holds the small shared error-to-response contract used
// by the net/http and PocketBase adapters. It intentionally contains no
// response abstraction or middleware pipeline.
package httpcontract

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"strings"

	"github.com/nedpals/playground/pbssr/runtime"
)

// Canonical render error sentinels. Owning packages alias these variables so
// errors.Is keeps working across pbssr, runtime, fetch and pocketbase.
var (
	ErrBundleNotFound          = runtime.ErrBundleNotFound
	ErrBusy                    = runtime.ErrBusy
	ErrClosed                  = runtime.ErrClosed
	ErrRequestBodyTooLarge     = errors.New("pbssr: request body too large")
	ErrResponseBodyTooLarge    = errors.New("pbssr: response body too large")
	ErrInvalidProxyOrigin      = errors.New("pbssr: invalid trusted proxy origin")
	ErrRequestHeadersTooLarge  = errors.New("pbssr: request headers too large")
	ErrResponseHeadersTooLarge = errors.New("pbssr: response headers too large")
)

// IsSupportedDocumentMethod reports whether PBSSR accepts method as an HTTP
// document request method.
func IsSupportedDocumentMethod(method string) bool {
	switch method {
	case http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodOptions:
		return true
	default:
		return false
	}
}

// ErrorAction is the mutually exclusive pre-commit disposition for a render error.
type ErrorAction uint8

const (
	// ActionFallbackOrError allows configured host fallback or writes a sanitized status.
	ActionFallbackOrError ErrorAction = iota
	// ActionDeny never invokes fallback; writes a sanitized client/policy status.
	ActionDeny
	// ActionIgnoreCanceled skips fallback and writes nothing when the client disconnected.
	ActionIgnoreCanceled
)

// Disposition is the canonical adapter behavior for a render error before a
// response has committed.
type Disposition struct {
	Action         ErrorAction
	StatusCode     int
	RetryAfter     bool
	PrivateHeaders bool
	// DenialReason is the bounded observer reason for errors that never invoke
	// host fallback.
	DenialReason string
}

// Classify maps a render error and the originating request to its canonical
// status, header policy and fallback eligibility.
func Classify(err error, req *http.Request) Disposition {
	if err == nil {
		return Disposition{Action: ActionFallbackOrError, StatusCode: http.StatusInternalServerError}
	}
	if req != nil && errors.Is(err, context.Canceled) && req.Context().Err() != nil {
		return Disposition{
			Action:       ActionIgnoreCanceled,
			DenialReason: "request_canceled",
		}
	}
	switch {
	case errors.Is(err, ErrInvalidProxyOrigin):
		return Disposition{
			Action:         ActionDeny,
			StatusCode:     http.StatusBadRequest,
			PrivateHeaders: true,
			DenialReason:   "invalid_proxy_origin",
		}
	case errors.Is(err, ErrRequestHeadersTooLarge):
		return Disposition{
			Action:         ActionDeny,
			StatusCode:     http.StatusRequestHeaderFieldsTooLarge,
			PrivateHeaders: true,
			DenialReason:   "request_headers_too_large",
		}
	case errors.Is(err, ErrRequestBodyTooLarge):
		return Disposition{
			Action:       ActionDeny,
			StatusCode:   http.StatusRequestEntityTooLarge,
			DenialReason: "request_body_too_large",
		}
	}

	d := Disposition{Action: ActionFallbackOrError}
	switch {
	case errors.Is(err, ErrBusy):
		d.StatusCode = http.StatusServiceUnavailable
		d.RetryAfter = true
	case errors.Is(err, ErrClosed), errors.Is(err, ErrBundleNotFound), errors.Is(err, fs.ErrNotExist):
		d.StatusCode = http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		d.StatusCode = http.StatusGatewayTimeout
	case errors.Is(err, ErrResponseBodyTooLarge), errors.Is(err, ErrResponseHeadersTooLarge):
		d.StatusCode = http.StatusBadGateway
	default:
		d.StatusCode = http.StatusInternalServerError
	}
	return d
}

// Request flags carry adapter decisions without forwarding credentials to JS.
type requestFlag uint8

const (
	Authenticated requestFlag = iota
	CachedPage
)

func (f requestFlag) With(req *http.Request) *http.Request {
	if req == nil {
		return nil
	}
	return req.WithContext(context.WithValue(req.Context(), f, true))
}
func (f requestFlag) IsSet(req *http.Request) bool {
	return req != nil && req.Context().Value(f) == true
}

// PrivateResponse replaces any host policy for an adapter-owned error.
func PrivateResponse(h http.Header) {
	if h == nil {
		return
	}
	for k := range h {
		if strings.EqualFold(k, "Cache-Control") {
			delete(h, k)
		}
	}
	h.Set("Cache-Control", "private, no-store")
}
