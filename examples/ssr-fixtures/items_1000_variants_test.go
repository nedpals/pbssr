package ssrfixtures_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	xhtml "golang.org/x/net/html"
)

const (
	items1000PreactBundlePath            = "dist/items-1000-preact.cjs"
	items1000PreactPrecompiledBundlePath = "dist/items-1000-preact-precompiled.cjs"
	items1000SolidBundlePath             = "dist/items-solid/server/ssr/entry-server.cjs"
	items1000SvelteBundlePath            = "dist/items-svelte/server/ssr/entry-server.cjs"
	items1000VueSFCBundlePath            = "dist/items-1000-vue.cjs"
	items1000PlainBundlePath             = "dist/items-1000-plain.cjs"
	items1000PlainFastBundlePath         = "dist/items-1000-plain-fast.cjs"
	items1000StreamBundlePath            = "dist/items-1000-stream.cjs"
	items1000PaginatedCount              = 100
	items1000SmallCount                  = 20
)

type items1000RenderVariant struct {
	name       string
	bundlePath string
	limit      int
	charset    string
	wantItems  int
}

type items1000BaseVariant struct {
	name       string
	bundlePath string
}

var items1000BaseVariants = []items1000BaseVariant{
	{name: "react", bundlePath: items1000BundlePath},
	{name: "preact", bundlePath: items1000PreactBundlePath},
	{name: "preact-precompiled", bundlePath: items1000PreactPrecompiledBundlePath},
	{name: "solid", bundlePath: items1000SolidBundlePath},
	{name: "svelte", bundlePath: items1000SvelteBundlePath},
	{name: "vue-sfc", bundlePath: items1000VueSFCBundlePath},
	{name: "plain", bundlePath: items1000PlainBundlePath},
	{name: "plain-fast", bundlePath: items1000PlainFastBundlePath},
}

var items1000CompiledVariantBases = []items1000BaseVariant{
	{name: "preact-precompiled", bundlePath: items1000PreactPrecompiledBundlePath},
	{name: "svelte", bundlePath: items1000SvelteBundlePath},
	{name: "solid", bundlePath: items1000SolidBundlePath},
	{name: "vue-sfc", bundlePath: items1000VueSFCBundlePath},
	{name: "plain-fast", bundlePath: items1000PlainFastBundlePath},
}

func buildItems1000RenderVariants() []items1000RenderVariant {
	variants := make([]items1000RenderVariant, 0, len(items1000BaseVariants)*4+1)
	for _, base := range items1000BaseVariants {
		variants = append(variants,
			items1000RenderVariant{name: base.name, bundlePath: base.bundlePath, wantItems: items1000Count},
			items1000RenderVariant{name: base.name + "-limit-20", bundlePath: base.bundlePath, limit: items1000SmallCount, wantItems: items1000SmallCount},
			items1000RenderVariant{name: base.name + "-escape", bundlePath: base.bundlePath, charset: "escape", wantItems: items1000Count},
			items1000RenderVariant{name: base.name + "-limit-20-escape", bundlePath: base.bundlePath, limit: items1000SmallCount, charset: "escape", wantItems: items1000SmallCount},
		)
	}
	variants = append(variants, items1000RenderVariant{
		name:       "react-limit-100",
		bundlePath: items1000BundlePath,
		limit:      items1000PaginatedCount,
		wantItems:  items1000PaginatedCount,
	})
	return variants
}

var items1000RenderVariants = buildItems1000RenderVariants()

func items1000VariantRequest(variant items1000RenderVariant) *http.Request {
	target := "http://127.0.0.1/"
	query := url.Values{}
	if variant.limit > 0 {
		query.Set("limit", strconv.Itoa(variant.limit))
	}
	if variant.charset != "" {
		query.Set("charset", variant.charset)
	}
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	return httptest.NewRequest(http.MethodGet, target, nil)
}

func items1000ExpectedProjection(payload profileItemsPayload) items1000Projection {
	projection := items1000Projection{
		Total:       strconv.Itoa(payload.Total),
		GeneratedAt: payload.GeneratedAt,
		Heading:     fmt.Sprintf("Items (%d)", len(payload.Items)),
		Items:       make([]items1000ProjectedItem, 0, len(payload.Items)),
	}
	for _, item := range payload.Items {
		projection.Items = append(projection.Items, items1000ProjectedItem{
			ID:       strconv.Itoa(item.ID),
			Title:    item.Title,
			Summary:  item.Summary,
			Category: item.Category,
			Price:    fmt.Sprintf("$%.2f", item.Price),
			Rating:   fmt.Sprintf("%.1f", item.Rating),
			Stock:    strconv.Itoa(item.Stock),
		})
	}
	return projection
}

func items1000SlicedPayload(payload profileItemsPayload, limit int) profileItemsPayload {
	if limit <= 0 || limit >= len(payload.Items) {
		return payload
	}
	return profileItemsPayload{
		GeneratedAt: payload.GeneratedAt,
		Total:       payload.Total,
		Items:       append([]profileItem(nil), payload.Items[:limit]...),
	}
}

type items1000ProjectedItem struct {
	ID       string
	Title    string
	Summary  string
	Category string
	Price    string
	Rating   string
	Stock    string
}

type items1000Projection struct {
	Total       string
	GeneratedAt string
	Heading     string
	Items       []items1000ProjectedItem
}

func items1000Attr(node *xhtml.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func items1000Text(node *xhtml.Node) string {
	var out strings.Builder
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current.Type == xhtml.TextNode {
			out.WriteString(current.Data)
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return out.String()
}

func findHTMLElement(node *xhtml.Node, tag string) *xhtml.Node {
	if node.Type == xhtml.ElementNode && node.Data == tag {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findHTMLElement(child, tag); found != nil {
			return found
		}
	}
	return nil
}

func collectHTMLElements(node *xhtml.Node, out *[]*xhtml.Node) {
	if node.Type == xhtml.ElementNode {
		*out = append(*out, node)
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		collectHTMLElements(child, out)
	}
}

func projectItems1000HTML(tb testing.TB, markup string) items1000Projection {
	tb.Helper()
	doc, err := xhtml.Parse(strings.NewReader(markup))
	if err != nil {
		tb.Fatalf("parse HTML: %v", err)
	}
	mainNode := findHTMLElement(doc, "main")
	if mainNode == nil {
		tb.Fatalf("rendered HTML missing <main>")
	}
	heading := findHTMLElement(mainNode, "h1")
	if heading == nil {
		tb.Fatalf("rendered HTML missing <h1>")
	}
	list := findHTMLElement(mainNode, "ul")
	if list == nil {
		tb.Fatalf("rendered HTML missing <ul>")
	}
	projection := items1000Projection{
		Total:       items1000Attr(mainNode, "data-total"),
		GeneratedAt: items1000Attr(mainNode, "data-generated-at"),
		Heading:     items1000Text(heading),
	}
	for child := list.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != xhtml.ElementNode {
			continue
		}
		if child.Data != "li" {
			tb.Fatalf("unexpected <%s> child in item list", child.Data)
		}
		article := findHTMLElement(child, "article")
		if article == nil {
			tb.Fatalf("item %q missing <article>", items1000Attr(child, "data-item-id"))
		}
		title := findHTMLElement(article, "h2")
		summary := findHTMLElement(article, "p")
		details := findHTMLElement(article, "dl")
		if title == nil || summary == nil || details == nil {
			tb.Fatalf("item %q missing h2/p/dl structure", items1000Attr(child, "data-item-id"))
		}
		var terms, values []string
		for field := details.FirstChild; field != nil; field = field.NextSibling {
			if field.Type != xhtml.ElementNode {
				continue
			}
			switch field.Data {
			case "dt":
				terms = append(terms, items1000Text(field))
			case "dd":
				values = append(values, items1000Text(field))
			default:
				tb.Fatalf("unexpected <%s> in item <dl>", field.Data)
			}
		}
		if !slices.Equal(terms, []string{"Category", "Price", "Rating", "Stock"}) {
			tb.Fatalf("item %q dt labels = %v", items1000Attr(child, "data-item-id"), terms)
		}
		if len(values) != 4 {
			tb.Fatalf("item %q dd count = %d, want 4", items1000Attr(child, "data-item-id"), len(values))
		}
		projection.Items = append(projection.Items, items1000ProjectedItem{
			ID:       items1000Attr(child, "data-item-id"),
			Title:    items1000Text(title),
			Summary:  items1000Text(summary),
			Category: values[0],
			Price:    values[1],
			Rating:   values[2],
			Stock:    values[3],
		})
	}
	return projection
}

func items1000BootstrapScript(tb testing.TB, markup string) string {
	tb.Helper()
	doc, err := xhtml.Parse(strings.NewReader(markup))
	if err != nil {
		tb.Fatalf("parse HTML for bootstrap: %v", err)
	}
	var elements []*xhtml.Node
	collectHTMLElements(doc, &elements)
	var script *xhtml.Node
	for _, element := range elements {
		if element.Data == "script" {
			if script != nil {
				tb.Fatalf("rendered HTML has multiple <script> elements")
			}
			script = element
		}
	}
	if script == nil {
		tb.Fatalf("rendered HTML missing <script>")
	}
	if got := items1000Attr(script, "id"); got != "__PB_SSR_DATA__" {
		tb.Fatalf("bootstrap script id = %q, want __PB_SSR_DATA__", got)
	}
	if got := items1000Attr(script, "type"); got != "application/json" {
		tb.Fatalf("bootstrap script type = %q, want application/json", got)
	}
	var out strings.Builder
	for child := script.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == xhtml.TextNode {
			out.WriteString(child.Data)
		}
	}
	return out.String()
}

func assertItems1000Bootstrap(tb testing.TB, markup string, want profileItemsPayload) {
	tb.Helper()
	raw := items1000BootstrapScript(tb, markup)
	if strings.ContainsAny(raw, "<>&") {
		tb.Fatalf("bootstrap script contains unescaped HTML character: %q", raw)
	}
	var got profileItemsPayload
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		tb.Fatalf("invalid __PB_SSR_DATA__ JSON: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		tb.Fatalf("bootstrap payload mismatch: got %d items total=%d generatedAt=%q, want %d items total=%d generatedAt=%q",
			len(got.Items), got.Total, got.GeneratedAt, len(want.Items), want.Total, want.GeneratedAt)
	}
}

func assertEscapingHTMLSafe(tb testing.TB, markup string) {
	tb.Helper()
	if got := strings.Count(markup, "<script"); got != 1 {
		tb.Fatalf("rendered HTML has %d literal <script occurrences, want 1", got)
	}
	if got := strings.Count(markup, "</script>"); got != 1 {
		tb.Fatalf("rendered HTML has %d literal </script> occurrences, want 1", got)
	}
	doc, err := xhtml.Parse(strings.NewReader(markup))
	if err != nil {
		tb.Fatalf("parse HTML for safety check: %v", err)
	}
	var elements []*xhtml.Node
	collectHTMLElements(doc, &elements)
	for _, element := range elements {
		if element.Data == "img" {
			tb.Fatalf("escaping payload produced a literal <img> element")
		}
		if element.Data == "script" && items1000Attr(element, "id") != "__PB_SSR_DATA__" {
			tb.Fatalf("escaping payload produced an unexpected <script> element")
		}
		for _, attr := range element.Attr {
			if strings.HasPrefix(strings.ToLower(attr.Key), "on") {
				tb.Fatalf("escaping payload produced event handler attribute %q", attr.Key)
			}
		}
	}
}

func fetchItems1000VariantBody(tb testing.TB, r *pbssr.Renderer, variant items1000RenderVariant) (string, http.Header) {
	tb.Helper()
	res, err := r.Fetch(items1000VariantRequest(variant), pbssr.FetchOptions{})
	if err != nil {
		tb.Fatalf("fetch %s: %v", variant.name, err)
	}
	body, readErr := io.ReadAll(res.Body)
	closeErr := res.Body.Close()
	if readErr != nil {
		tb.Fatalf("read %s: %v", variant.name, readErr)
	}
	if closeErr != nil {
		tb.Fatalf("close %s: %v", variant.name, closeErr)
	}
	if res.StatusCode != http.StatusOK {
		tb.Fatalf("%s status = %d, want 200", variant.name, res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		tb.Fatalf("%s content-type = %q, want text/html", variant.name, ct)
	}
	timings := parseServerTiming(res.Header.Get("Server-Timing"))
	for _, name := range []string{"fetch", "text", "parse", "render", "serialize", "total"} {
		if _, ok := timings[name]; !ok {
			tb.Fatalf("%s Server-Timing missing %q phase: %q", variant.name, name, res.Header.Get("Server-Timing"))
		}
	}
	return string(body), res.Header
}

// TestItems1000CompiledVariants verifies the precompiled Preact, Svelte 5,
// SolidJS, Vue compiled SFC, and plain-fast variants for both the 1,000-item
// and 20-item catalog, DOM equivalence with standard Preact, escaping-heavy
// payload safety, and valid __PB_SSR_DATA__ bootstrap JSON.
func TestItems1000CompiledVariants(t *testing.T) {
	ensureBuilt(t)
	standardPayload := buildProfilePayload(items1000Count)
	escapingPayload := buildEscapingProfilePayload(items1000Count)
	standardRaw := mustMarshalProfilePayload(t, standardPayload)

	cases := []struct {
		name    string
		limit   int
		charset string
		payload profileItemsPayload
	}{
		{name: "1000", payload: standardPayload},
		{name: "limit-20", limit: items1000SmallCount, payload: items1000SlicedPayload(standardPayload, items1000SmallCount)},
		{name: "escape-1000", charset: "escape", payload: escapingPayload},
		{name: "escape-limit-20", limit: items1000SmallCount, charset: "escape", payload: items1000SlicedPayload(escapingPayload, items1000SmallCount)},
	}

	reference := newItems1000RendererForBundle(standardRaw, items1000PreactBundlePath)
	t.Cleanup(func() { _ = reference.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := reference.Warmup(ctx, 1); err != nil {
		cancel()
		t.Fatalf("warmup reference preact: %v", err)
	}
	cancel()
	referenceProjections := make(map[string]items1000Projection, len(cases))
	for _, tc := range cases {
		variant := items1000RenderVariant{
			name:       "preact/" + tc.name,
			bundlePath: items1000PreactBundlePath,
			limit:      tc.limit,
			charset:    tc.charset,
			wantItems:  len(tc.payload.Items),
		}
		markup, _ := fetchItems1000VariantBody(t, reference, variant)
		projection := projectItems1000HTML(t, markup)
		expected := items1000ExpectedProjection(tc.payload)
		if !reflect.DeepEqual(projection, expected) {
			t.Fatalf("reference preact %s DOM mismatch: got %d items (total=%q generatedAt=%q heading=%q), want %d items",
				tc.name, len(projection.Items), projection.Total, projection.GeneratedAt, projection.Heading, len(expected.Items))
		}
		assertItems1000Bootstrap(t, markup, tc.payload)
		if tc.charset == "escape" {
			assertEscapingHTMLSafe(t, markup)
		}
		referenceProjections[tc.name] = projection
	}

	for _, base := range items1000CompiledVariantBases {
		t.Run(base.name, func(t *testing.T) {
			r := newItems1000RendererForBundle(standardRaw, base.bundlePath)
			t.Cleanup(func() { _ = r.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if err := r.Warmup(ctx, 1); err != nil {
				cancel()
				t.Fatalf("warmup %s: %v", base.name, err)
			}
			cancel()

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					variant := items1000RenderVariant{
						name:       base.name + "/" + tc.name,
						bundlePath: base.bundlePath,
						limit:      tc.limit,
						charset:    tc.charset,
						wantItems:  len(tc.payload.Items),
					}
					markup, _ := fetchItems1000VariantBody(t, r, variant)
					if got := strings.Count(markup, "data-item-id="); got != variant.wantItems {
						t.Fatalf("%s rendered items = %d, want %d", variant.name, got, variant.wantItems)
					}
					if wantTitle := fmt.Sprintf("<title>Items (%d)</title>", variant.wantItems); !strings.Contains(markup, wantTitle) {
						t.Fatalf("%s missing %q", variant.name, wantTitle)
					}
					projection := projectItems1000HTML(t, markup)
					if !reflect.DeepEqual(projection, referenceProjections[tc.name]) {
						t.Fatalf("%s semantic DOM differs from standard Preact (got %d items, want %d)",
							variant.name, len(projection.Items), len(referenceProjections[tc.name].Items))
					}
					assertItems1000Bootstrap(t, markup, tc.payload)
					if tc.charset == "escape" {
						assertEscapingHTMLSafe(t, markup)
					}
				})
			}
		})
	}
}

type items1000TTFBWriter struct {
	header     http.Header
	status     int
	body       bytes.Buffer
	capture    bool
	bytes      int64
	writes     int
	flushes    int
	started    time.Time
	firstWrite time.Time
}

func newItems1000TTFBWriter(capture bool) *items1000TTFBWriter {
	return &items1000TTFBWriter{
		header:  make(http.Header, 8),
		capture: capture,
		started: time.Now(),
	}
}

func (w *items1000TTFBWriter) Header() http.Header { return w.header }
func (w *items1000TTFBWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *items1000TTFBWriter) Write(p []byte) (int, error) {
	if w.firstWrite.IsZero() {
		w.firstWrite = time.Now()
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.bytes += int64(len(p))
	w.writes++
	if w.capture {
		_, _ = w.body.Write(p)
	}
	return len(p), nil
}
func (w *items1000TTFBWriter) Flush() {
	w.flushes++
}

func (w *items1000TTFBWriter) timeToFirstByte() time.Duration {
	if w.firstWrite.IsZero() {
		return 0
	}
	return w.firstWrite.Sub(w.started)
}

func (w *items1000TTFBWriter) totalDuration() time.Duration {
	return time.Since(w.started)
}

func TestItems1000RenderVariants(t *testing.T) {
	ensureBuilt(t)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))

	for _, variant := range items1000RenderVariants {
		t.Run(variant.name, func(t *testing.T) {
			r := newItems1000RendererForBundle(payloadRaw, variant.bundlePath)
			t.Cleanup(func() { _ = r.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := r.Warmup(ctx, 1); err != nil {
				t.Fatalf("warmup %s: %v", variant.name, err)
			}

			res, err := r.Fetch(items1000VariantRequest(variant), pbssr.FetchOptions{})
			if err != nil {
				t.Fatalf("fetch %s: %v", variant.name, err)
			}
			body, readErr := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if readErr != nil {
				t.Fatalf("read %s: %v", variant.name, readErr)
			}
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", variant.name, res.StatusCode)
			}
			if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Fatalf("%s content-type = %q, want text/html", variant.name, ct)
			}
			html := string(body)
			if got := strings.Count(html, "data-item-id="); got != variant.wantItems {
				t.Fatalf("%s rendered items = %d, want %d", variant.name, got, variant.wantItems)
			}
			if wantTitle := fmt.Sprintf("<title>Items (%d)</title>", variant.wantItems); !strings.Contains(html, wantTitle) {
				t.Fatalf("%s missing %q", variant.name, wantTitle)
			}
			if !strings.Contains(html, `<script id="__PB_SSR_DATA__" type="application/json">`) {
				t.Fatalf("%s missing SSR bootstrap script", variant.name)
			}
			timings := parseServerTiming(res.Header.Get("Server-Timing"))
			for _, name := range []string{"fetch", "text", "parse", "render", "serialize", "total"} {
				if _, ok := timings[name]; !ok {
					t.Fatalf("%s Server-Timing missing %q phase: %q", variant.name, name, res.Header.Get("Server-Timing"))
				}
			}
		})
	}
}

func newItems1000StreamRenderer(payloadRaw []byte) *pbssr.Renderer {
	return newItems1000RendererForBundle(payloadRaw, items1000StreamBundlePath)
}

func serveItems1000Stream(tb testing.TB, r *pbssr.Renderer, capture bool) *items1000TTFBWriter {
	tb.Helper()
	w := newItems1000TTFBWriter(capture)
	if err := r.ServeFetch(w, items1000VariantRequest(items1000RenderVariant{}), pbssr.FetchOptions{}); err != nil {
		tb.Fatalf("ServeFetch stream: %v", err)
	}
	if w.status != http.StatusOK || w.bytes == 0 {
		tb.Fatalf("stream response: status=%d bytes=%d writes=%d", w.status, w.bytes, w.writes)
	}
	return w
}

func TestItems1000StreamingTTFB(t *testing.T) {
	ensureBuilt(t)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	r := newItems1000StreamRenderer(payloadRaw)
	t.Cleanup(func() { _ = r.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.Warmup(ctx, 1); err != nil {
		t.Fatalf("warmup stream renderer: %v", err)
	}

	w := serveItems1000Stream(t, r, true)
	ttfb := w.timeToFirstByte()
	total := w.totalDuration()
	html := w.body.String()
	if got := strings.Count(html, "data-item-id="); got != items1000Count {
		t.Fatalf("streamed rendered items = %d, want %d", got, items1000Count)
	}
	if !strings.Contains(html, `<script id="__PB_SSR_DATA__" type="application/json">`) {
		t.Fatalf("streamed page missing SSR bootstrap script")
	}
	if !strings.Contains(html, "Loading items...") {
		t.Fatalf("streamed page missing Suspense fallback shell")
	}
	if w.writes < 2 {
		t.Fatalf("stream writes = %d, want multiple chunks", w.writes)
	}
	if w.flushes == 0 {
		t.Fatalf("stream did not flush any chunks")
	}
	if ttfb <= 0 || total <= 0 {
		t.Fatalf("stream timings: ttfb=%v total=%v", ttfb, total)
	}
	t.Logf("streamed page: ttfb=%v total=%v bytes=%d writes=%d flushes=%d", ttfb, total, w.bytes, w.writes, w.flushes)
}

func runItems1000StreamVariant(b *testing.B, r *pbssr.Renderer) (int64, int, int) {
	b.Helper()
	var ttfbTotal time.Duration
	var lastBytes int64
	var lastWrites, lastFlushes int
	for i := 0; i < b.N; i++ {
		w := newItems1000TTFBWriter(false)
		if err := r.ServeFetch(w, items1000VariantRequest(items1000RenderVariant{}), pbssr.FetchOptions{}); err != nil {
			b.Fatalf("stream ServeFetch: %v", err)
		}
		if w.status != http.StatusOK || w.bytes == 0 || w.firstWrite.IsZero() {
			b.Fatalf("stream response: status=%d bytes=%d writes=%d", w.status, w.bytes, w.writes)
		}
		ttfbTotal += w.timeToFirstByte()
		lastBytes = w.bytes
		lastWrites = w.writes
		lastFlushes = w.flushes
	}
	return int64(ttfbTotal / time.Duration(b.N)), int(lastBytes), lastWrites + lastFlushes
}

func BenchmarkItems1000RenderVariants(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	for _, variant := range items1000RenderVariants {
		b.Run(variant.name, func(b *testing.B) {
			ensureBuilt(b)
			r := newItems1000RendererForBundle(payloadRaw, variant.bundlePath)
			b.Cleanup(func() { _ = r.Close() })
			if err := r.Warmup(context.Background(), 4); err != nil {
				b.Fatalf("warmup %s: %v", variant.name, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			var bodyLen int
			for i := 0; i < b.N; i++ {
				res, err := r.Fetch(items1000VariantRequest(variant), pbssr.FetchOptions{})
				if err != nil {
					b.Fatalf("fetch %s: %v", variant.name, err)
				}
				n, readErr := io.Copy(io.Discard, res.Body)
				closeErr := res.Body.Close()
				if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
					b.Fatalf("read %s: status=%d bytes=%d readErr=%v closeErr=%v", variant.name, res.StatusCode, n, readErr, closeErr)
				}
				bodyLen = int(n)
			}
			b.StopTimer()
			b.ReportMetric(float64(len(payloadRaw)), "json-B")
			b.ReportMetric(float64(bodyLen), "body-B")
		})
	}
}

func BenchmarkItems1000StreamServeFetch(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000StreamRenderer(payloadRaw)
	b.Cleanup(func() { _ = r.Close() })
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup stream renderer: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	ttfb, bodyLen, chunks := runItems1000StreamVariant(b, r)
	b.StopTimer()
	b.ReportMetric(float64(ttfb)/1e6, "ttfb-ms/op")
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(bodyLen), "body-B")
	b.ReportMetric(float64(chunks), "writes+flushes")
}

// TestProfileItems1000RenderVariants compares full-page wall and render phase
// timings for React, Preact, plain markup, and paginated React, plus streaming
// time-to-first-byte. It requires PBSSR_PROFILE_ITEMS=1.
func TestProfileItems1000RenderVariants(t *testing.T) {
	if os.Getenv("PBSSR_PROFILE_ITEMS") != "1" {
		t.Skip("set PBSSR_PROFILE_ITEMS=1 or run scripts/profile-1000-items.sh")
	}
	ensureBuilt(t)
	iterations := envInt("PBSSR_PROFILE_ITERS", 20)
	warmupRenders := envInt("PBSSR_PROFILE_WARMUP", 2)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))

	t.Logf("render variants: iterations=%d warmup=%d items=%d json=%dB", iterations, warmupRenders, items1000Count, len(payloadRaw))
	t.Logf("variant                  wall-p50 wall-p95 | fetch-p50 text-p50 parse-p50 render-p50 serialize-p50 total-p50 | body-B")
	for _, variant := range items1000RenderVariants {
		r := newItems1000RendererForBundle(payloadRaw, variant.bundlePath)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if err := r.Warmup(ctx, 4); err != nil {
			cancel()
			_ = r.Close()
			t.Fatalf("warmup %s: %v", variant.name, err)
		}
		cancel()
		opts := pbssr.FetchOptions{}
		phases := make(map[string][]float64)
		wallSamples := make([]float64, 0, iterations)
		var bodyLen int
		for i := 0; i < warmupRenders+iterations; i++ {
			start := time.Now()
			res, err := r.Fetch(items1000VariantRequest(variant), opts)
			if err != nil {
				_ = r.Close()
				t.Fatalf("variant %s render %d: %v", variant.name, i, err)
			}
			body, readErr := io.ReadAll(res.Body)
			closeErr := res.Body.Close()
			elapsed := time.Since(start)
			if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK {
				_ = r.Close()
				t.Fatalf("variant %s render %d: status=%d readErr=%v closeErr=%v", variant.name, i, res.StatusCode, readErr, closeErr)
			}
			if i < warmupRenders {
				continue
			}
			wallSamples = append(wallSamples, float64(elapsed.Nanoseconds())/1e6)
			for name, ms := range parseServerTiming(res.Header.Get("Server-Timing")) {
				phases[name] = append(phases[name], ms)
			}
			bodyLen = len(body)
		}
		_ = r.Close()
		wall := summarizeDurations(wallSamples)
		phaseP50 := func(name string) float64 {
			if len(phases[name]) > 0 {
				return summarizeDurations(phases[name]).P50
			}
			return 0
		}
		t.Logf("%-24s %8.3f %9.3f | %9.3f %8.3f %9.3f %10.3f %13.3f %9.3f | %d",
			variant.name, wall.P50, wall.P95,
			phaseP50("fetch"), phaseP50("text"), phaseP50("parse"), phaseP50("render"), phaseP50("serialize"), phaseP50("total"),
			bodyLen)
	}

	r := newItems1000StreamRenderer(payloadRaw)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	if err := r.Warmup(ctx, 4); err != nil {
		cancel()
		_ = r.Close()
		t.Fatalf("warmup stream: %v", err)
	}
	cancel()
	ttfbSamples := make([]float64, 0, iterations)
	totalSamples := make([]float64, 0, iterations)
	var lastBytes int64
	var lastWrites, lastFlushes int
	for i := 0; i < warmupRenders+iterations; i++ {
		w := serveItems1000Stream(t, r, false)
		if i < warmupRenders {
			continue
		}
		ttfbSamples = append(ttfbSamples, float64(w.timeToFirstByte().Nanoseconds())/1e6)
		totalSamples = append(totalSamples, float64(w.totalDuration().Nanoseconds())/1e6)
		lastBytes = w.bytes
		lastWrites = w.writes
		lastFlushes = w.flushes
	}
	_ = r.Close()
	ttfbWall := summarizeDurations(ttfbSamples)
	totalWall := summarizeDurations(totalSamples)
	t.Logf("streaming    ttfb-p50=%.3fms ttfb-p95=%.3fms total-p50=%.3fms total-p95=%.3fms body=%dB writes=%d flushes=%d",
		ttfbWall.P50, ttfbWall.P95, totalWall.P50, totalWall.P95, lastBytes, lastWrites, lastFlushes)
	t.Logf("streaming ttfb wall (ms): %+v", ttfbWall)
	t.Logf("streaming total wall (ms): %+v", totalWall)
}
