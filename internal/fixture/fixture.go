package fixture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// Response is a compiled static response shared by pbssr-check and fetchtest.
type Response struct {
	Status  int
	Headers http.Header
	Body    []byte
}

// NormalizedStatus returns the configured status or 200 when omitted.
func (r Response) NormalizedStatus() int {
	if r.Status == 0 {
		return http.StatusOK
	}
	return r.Status
}

// Write serves r with HEAD and bodyless-status semantics.
func (r Response) Write(w http.ResponseWriter, req *http.Request) {
	status := r.NormalizedStatus()
	for key, values := range r.Headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(status)
	if requestMethod(req) == http.MethodHead || !statusAllowsBody(status) || len(r.Body) == 0 {
		return
	}
	_, _ = w.Write(r.Body)
}

// Entry is one decoded route fixture. Route is the JSON key exactly as written
// so callers can apply their own route syntax and matching rules.
type Entry struct {
	Route    string
	Response Response
}

type jsonEntry struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
}

// DecodeJSON decodes the shared pbssr-check/fetchtest fixture schema:
// { "<route>": { "status": 200, "headers": { ... }, "body": ... } }.
//
// Semantics:
//   - status 0 defaults to 200.
//   - a JSON string body is served as raw UTF-8 bytes without forcing JSON content type.
//   - any other JSON body value is kept as trimmed JSON bytes and defaults
//     Content-Type to application/json when no Content-Type is configured.
func DecodeJSON(data []byte) ([]Entry, error) {
	var raw map[string]jsonEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode fixtures JSON: %w", err)
	}
	if raw == nil {
		return nil, errors.New("fixtures JSON must be a JSON object")
	}

	routes := make([]string, 0, len(raw))
	for route := range raw {
		routes = append(routes, route)
	}
	slices.Sort(routes)

	entries := make([]Entry, 0, len(routes))
	for _, route := range routes {
		entry := raw[route]
		status := entry.Status
		if status == 0 {
			status = http.StatusOK
		}
		if status < 100 || status > 599 {
			return nil, fmt.Errorf("invalid HTTP status %d for %q", status, RedactPattern(route))
		}

		headers := make(http.Header, len(entry.Headers))
		for key, value := range entry.Headers {
			headers.Set(key, value)
		}

		var body []byte
		trimmed := bytes.TrimSpace(entry.Body)
		if len(trimmed) > 0 {
			if trimmed[0] == '"' {
				var text string
				if err := json.Unmarshal(trimmed, &text); err != nil {
					return nil, fmt.Errorf("decode string body for %q: %w", RedactPattern(route), err)
				}
				body = []byte(text)
			} else {
				body = bytes.Clone(trimmed)
				if headers.Get("Content-Type") == "" {
					headers.Set("Content-Type", "application/json")
				}
			}
		}

		entries = append(entries, Entry{
			Route: route,
			Response: Response{
				Status:  status,
				Headers: headers,
				Body:    body,
			},
		})
	}
	return entries, nil
}

func requestMethod(r *http.Request) string {
	if r == nil || r.Method == "" {
		return http.MethodGet
	}
	return r.Method
}

func statusAllowsBody(status int) bool {
	return (status < 100 || status >= 200) &&
		status != http.StatusNoContent &&
		status != http.StatusNotModified
}
