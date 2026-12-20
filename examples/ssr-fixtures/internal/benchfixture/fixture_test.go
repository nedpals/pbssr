package benchfixture

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIHandlerGenuinePayloadsAndEscaping(t *testing.T) {
	handler := NewAPIHandler()

	for _, count := range []int{20, 100, 1000} {
		req := httptest.NewRequest(http.MethodGet, "/api/items?items="+jsonNumber(count), nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("items=%d status = %d, want 200", count, rec.Code)
		}
		var payload Payload
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("items=%d decode: %v", count, err)
		}
		if payload.Total != count || len(payload.Items) != count {
			t.Fatalf("items=%d payload total=%d items=%d, want %d", count, payload.Total, len(payload.Items), count)
		}
		if payload.Items[0].ID != 1 || payload.Items[count-1].ID != count {
			t.Fatalf("items=%d item ids = %d..%d", count, payload.Items[0].ID, payload.Items[count-1].ID)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/items?items=1000&limit=20", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("limit request status = %d, want 200", rec.Code)
	}
	var full Payload
	if err := json.Unmarshal(rec.Body.Bytes(), &full); err != nil {
		t.Fatalf("limit request decode: %v", err)
	}
	if full.Total != 1000 || len(full.Items) != 1000 {
		t.Fatalf("limit must not shrink API payload: total=%d items=%d", full.Total, len(full.Items))
	}

	escReq := httptest.NewRequest(http.MethodGet, "/api/items?items=20&charset=escape", nil)
	escRec := httptest.NewRecorder()
	handler.ServeHTTP(escRec, escReq)
	if escRec.Code != http.StatusOK {
		t.Fatalf("escape status = %d, want 200", escRec.Code)
	}
	raw := escRec.Body.Bytes()
	if !bytes.Contains(raw, []byte("</script><img src=x onerror=alert(1)>")) {
		t.Fatalf("escape payload must keep raw HTML-sensitive JSON characters: %s", raw[:min(len(raw), 200)])
	}
	var escaped Payload
	if err := json.Unmarshal(raw, &escaped); err != nil {
		t.Fatalf("escape payload decode: %v", err)
	}
	if len(escaped.Items) != 20 || !strings.Contains(escaped.Items[0].Summary, "</script>") {
		t.Fatalf("unexpected escape payload: items=%d summary=%q", len(escaped.Items), escaped.Items[0].Summary)
	}

	for _, target := range []string{"/api/items?items=101", "/api/items?items=bad", "/api/items?items=0"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", target, rec.Code)
		}
	}
}

func jsonNumber(value int) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}
