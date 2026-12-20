// Package gotemplatefixture renders the matched catalog document with Go's
// standard html/template package as a native reference for the SSR fixtures.
package gotemplatefixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strconv"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/benchfixture"
)

type pageView struct {
	Title     string
	Payload   benchfixture.Payload
	Bootstrap template.JS
}

const documentTemplate = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>{{.Title}}</title>
</head>
<body>
  <div id="root"><main data-total="{{.Payload.Total}}" data-generated-at="{{.Payload.GeneratedAt}}"><h1>Items ({{len .Payload.Items}})</h1><ul>{{range .Payload.Items}}<li data-item-id="{{.ID}}"><article><h2>{{.Title}}</h2><p>{{.Summary}}</p><dl><dt>Category</dt><dd>{{.Category}}</dd><dt>Price</dt><dd>${{printf "%.2f" .Price}}</dd><dt>Rating</dt><dd>{{printf "%.1f" .Rating}}</dd><dt>Stock</dt><dd>{{.Stock}}</dd></dl></article></li>{{end}}</ul></main></div>
  <script id="__PB_SSR_DATA__" type="application/json">{{.Bootstrap}}</script>
</body>
</html>`

// Renderer holds the parsed native page template.
type Renderer struct {
	tmpl *template.Template
}

// NewRenderer parses the native template once.
func NewRenderer() (*Renderer, error) {
	tmpl, err := template.New("items").Parse(documentTemplate)
	if err != nil {
		return nil, fmt.Errorf("parse native template: %w", err)
	}
	return &Renderer{tmpl: tmpl}, nil
}

// Render executes the catalog document for a request using the same payload
// bytes, items/limit query semantics, and escaping-heavy input as the SSR
// fixtures.
func (r *Renderer) Render(req *http.Request) ([]byte, error) {
	query := req.URL.Query()
	items := 1000
	if rawItems := query.Get("items"); rawItems != "" {
		parsed, err := strconv.Atoi(rawItems)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid items")
		}
		items = parsed
	}
	charset := ""
	if query.Get("charset") == "escape" {
		charset = "escape"
	}
	raw, ok := benchfixture.RawPayload(items, charset)
	if !ok {
		return nil, fmt.Errorf("unknown items")
	}
	var payload benchfixture.Payload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	if rawLimit := query.Get("limit"); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit <= 0 {
			return nil, fmt.Errorf("invalid limit")
		}
		if limit < len(payload.Items) {
			payload.Items = payload.Items[:limit]
		}
	}
	bootstrap, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode bootstrap: %w", err)
	}
	var buf bytes.Buffer
	if err := r.tmpl.Execute(&buf, pageView{
		Title:     fmt.Sprintf("Items (%d)", len(payload.Items)),
		Payload:   payload,
		Bootstrap: template.JS(bootstrap),
	}); err != nil {
		return nil, fmt.Errorf("execute native template: %w", err)
	}
	return buf.Bytes(), nil
}

// ServeHTTP serves GET /render with the native template response.
func (r *Renderer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/render" {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := r.Render(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
