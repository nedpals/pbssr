package fixture

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSONSharedSchema(t *testing.T) {
	entries, err := DecodeJSON([]byte(`{
		"POST /api/items": {"status": 201, "headers": {"X-Created": "yes"}, "body": {"id": 1}},
		"/api/text": {"headers": {"Content-Type": "text/plain"}, "body": "hello"},
		"/api/default": {"body": [1, 2, 3]},
		"/api/empty": {"status": 204}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("entries = %d, want 4", len(entries))
	}
	// Routes are sorted for deterministic callers.
	if entries[0].Route != "/api/default" || entries[1].Route != "/api/empty" || entries[2].Route != "/api/text" || entries[3].Route != "POST /api/items" {
		t.Fatalf("unexpected route order: %+v", entries)
	}

	jsonResp := entries[0].Response
	if jsonResp.NormalizedStatus() != http.StatusOK || jsonResp.Headers.Get("Content-Type") != "application/json" || string(jsonResp.Body) != "[1, 2, 3]" {
		t.Fatalf("default JSON entry = %+v", jsonResp)
	}
	textResp := entries[2].Response
	if textResp.Headers.Get("Content-Type") != "text/plain" || string(textResp.Body) != "hello" {
		t.Fatalf("string body entry = %+v", textResp)
	}
	postResp := entries[3].Response
	if postResp.Status != http.StatusCreated || postResp.Headers.Get("X-Created") != "yes" || postResp.Headers.Get("Content-Type") != "application/json" {
		t.Fatalf("POST entry = %+v", postResp)
	}

	rec := httptest.NewRecorder()
	postResp.Write(rec, httptest.NewRequest(http.MethodHead, "/api/items", nil))
	if rec.Code != http.StatusCreated || rec.Body.Len() != 0 {
		t.Fatalf("HEAD write: code=%d body=%q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	entries[1].Response.Write(rec, httptest.NewRequest(http.MethodGet, "/api/empty", nil))
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("204 write: code=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestDecodeJSONRejectsInvalidInputsWithRedactedRoutes(t *testing.T) {
	for name, raw := range map[string]string{
		"invalid json":   `{`,
		"null root":      `null`,
		"invalid status": `{"/api?token=SECRET":{"status":999}}`,
		"invalid body":   `{"/api/posts":{"body":"ok"},"/api/bad":{"body":"unterminated}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeJSON([]byte(raw))
			if err == nil {
				t.Fatal("expected error")
			}
			if strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("error leaked route query: %v", err)
			}
		})
	}
}
