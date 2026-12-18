package benchfixture

import (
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

// MarshalPayload returns the compact JSON encoding of payload.
func MarshalPayload(payload Payload) ([]byte, error) {
	return json.Marshal(payload)
}

type apiFixture struct {
	mu   sync.RWMutex
	raws map[int][]byte
}

// NewAPIHandler serves GET /api/items. The optional limit query selects the
// number of items, defaulting to 1000. Known benchmark sizes are serialized
// once at construction so the handler does not allocate per request.
func NewAPIHandler() http.Handler {
	known := []int{20, 1000}
	raws := make(map[int][]byte, len(known))
	for _, count := range known {
		raw, err := MarshalPayload(BuildPayload(count))
		if err != nil {
			panic(err)
		}
		raws[count] = raw
	}
	f := &apiFixture{raws: raws}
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
	count := 1000
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			http.Error(w, "invalid limit", http.StatusBadRequest)
			return
		}
		count = parsed
	}
	raw := f.rawFor(count)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	_, _ = w.Write(raw)
}

func (f *apiFixture) rawFor(count int) []byte {
	f.mu.RLock()
	raw, ok := f.raws[count]
	f.mu.RUnlock()
	if ok {
		return raw
	}
	encoded, err := MarshalPayload(BuildPayload(count))
	if err != nil {
		return nil
	}
	f.mu.Lock()
	if existing, ok := f.raws[count]; ok {
		f.mu.Unlock()
		return existing
	}
	f.raws[count] = encoded
	f.mu.Unlock()
	return encoded
}
