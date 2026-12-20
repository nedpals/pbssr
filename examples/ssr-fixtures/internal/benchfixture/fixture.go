package benchfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
)

// Item matches the fields used by the items-1000 SSR fixtures.
type Item struct {
	ID       int     `json:"id"`
	Title    string  `json:"title"`
	Category string  `json:"category"`
	Price    float64 `json:"price"`
	Rating   float64 `json:"rating"`
	Stock    int     `json:"stock"`
	Summary  string  `json:"summary"`
}

// Payload matches the JSON shape consumed by the items fixtures.
type Payload struct {
	GeneratedAt string `json:"generatedAt"`
	Total       int    `json:"total"`
	Items       []Item `json:"items"`
}

var (
	categories = []string{"Apparel", "Footwear", "Outdoor", "Accessories", "Training", "Recovery"}
	summaries  = []string{
		"Lightweight everyday carry with breathable fabric and reinforced seams for long days.",
		"Balanced cushioning and dependable grip built for mixed terrain and rainy commutes.",
		"Compact, packable design with weather-resistant finish and quick-drying lining.",
	}
)

// BuildPayload generates the deterministic item fixture for count items.
func BuildPayload(count int) Payload {
	items := make([]Item, count)
	for i := range items {
		id := i + 1
		items[i] = Item{
			ID:       id,
			Title:    fmt.Sprintf("Field Gear Model %04d", id),
			Category: categories[i%len(categories)],
			Price:    float64(19+id%480) + float64(id%100)/100,
			Rating:   float64(30+id%20) / 10,
			Stock:    id % 37,
			Summary:  summaries[i%len(summaries)],
		}
	}
	return Payload{
		GeneratedAt: "2026-12-15T00:00:00.000Z",
		Total:       count,
		Items:       items,
	}
}

// BuildEscapingPayload generates the deterministic escaping-heavy Unicode
// fixture used by the SSR escaping tests.
func BuildEscapingPayload(count int) Payload {
	items := make([]Item, count)
	for i := range items {
		id := i + 1
		items[i] = Item{
			ID:       id,
			Title:    fmt.Sprintf("Field <Gear> & \"Model\" 'é' %04d 🧵🚀 東京", id),
			Category: `Outdoor & <Camp> "Gear" 'Café' 中文`,
			Price:    float64(19+id%480) + float64(id%100)/100,
			Rating:   float64(30+id%20) / 10,
			Stock:    id % 37,
			Summary:  `Lightweight <b>carry</b> & "weather" 'ready' </script><img src=x onerror=alert(1)> Café naïve 日本語 🔥`,
		}
	}
	return Payload{
		GeneratedAt: `2026-12-15T00:00:00.000Z & "<safe>" '東京'`,
		Total:       count,
		Items:       items,
	}
}

// MarshalPayload returns the compact JSON encoding of payload.
func MarshalPayload(payload Payload) ([]byte, error) {
	return json.Marshal(payload)
}

// MarshalPayloadNoEscapeHTML returns compact JSON with literal HTML-sensitive
// characters, matching the escaping-heavy fixture API payload.
func MarshalPayloadNoEscapeHTML(payload Payload) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

type payloadKey struct {
	items   int
	charset string
}

type apiFixture struct {
	raws map[payloadKey][]byte
}

var knownItemCounts = []int{20, 100, 1000}

var (
	payloadCacheOnce sync.Once
	payloadCache     map[payloadKey][]byte
)

func cachedPayloads() map[payloadKey][]byte {
	payloadCacheOnce.Do(func() {
		raws := make(map[payloadKey][]byte, len(knownItemCounts)*2)
		for _, count := range knownItemCounts {
			raw, err := MarshalPayload(BuildPayload(count))
			if err != nil {
				panic(err)
			}
			raws[payloadKey{items: count}] = raw
			escaped, err := MarshalPayloadNoEscapeHTML(BuildEscapingPayload(count))
			if err != nil {
				panic(err)
			}
			raws[payloadKey{items: count, charset: "escape"}] = escaped
		}
		payloadCache = raws
	})
	return payloadCache
}

// RawPayload returns the pre-serialized API payload bytes for a known item
// count and charset. The returned slice is read-only.
func RawPayload(count int, charset string) ([]byte, bool) {
	if charset != "" && charset != "escape" {
		return nil, false
	}
	raw, ok := cachedPayloads()[payloadKey{items: count, charset: charset}]
	return raw, ok
}

// NewAPIHandler serves GET /api/items. The items query selects a genuine
// 20-, 100-, or 1,000-item payload (default 1000); the limit query is left to
// the renderer so limited output after loading the full payload stays
// distinguishable from a genuinely small input. charset=escape selects the
// deterministic escaping-heavy payload. Known payloads are serialized once at
// construction so the handler does not allocate per request.
func NewAPIHandler() http.Handler {
	f := &apiFixture{raws: cachedPayloads()}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/items", f.serveItems)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

func (f *apiFixture) serveItems(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	count := 1000
	if rawCount := query.Get("items"); rawCount != "" {
		parsed, err := strconv.Atoi(rawCount)
		if err != nil || parsed <= 0 {
			http.Error(w, "invalid items", http.StatusBadRequest)
			return
		}
		count = parsed
	}
	charset := ""
	if query.Get("charset") == "escape" {
		charset = "escape"
	}
	raw, ok := f.raws[payloadKey{items: count, charset: charset}]
	if !ok {
		http.Error(w, "unknown items", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	_, _ = w.Write(raw)
}
