package matched

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/benchfixture"
	xhtml "golang.org/x/net/html"
)

// Variant describes one shared PBSSR/Node fixture bundle.
type Variant struct {
	Name   string `json:"name"`
	Bundle string `json:"bundle"`
}

// BufferedVariants are the buffered SSR bundle variants exercised by the
// matched Goja/Node comparisons.
var BufferedVariants = []Variant{
	{Name: "react", Bundle: "items-1000.cjs"},
	{Name: "preact", Bundle: "items-1000-preact.cjs"},
	{Name: "preact-precompiled", Bundle: "items-1000-preact-precompiled.cjs"},
	{Name: "vue-sfc", Bundle: "items-1000-vue.cjs"},
	{Name: "svelte", Bundle: "items-svelte/server/ssr/entry-server.cjs"},
	{Name: "solid", Bundle: "items-solid/server/ssr/entry-server.cjs"},
	{Name: "plain", Bundle: "items-1000-plain.cjs"},
	{Name: "plain-fast", Bundle: "items-1000-plain-fast.cjs"},
}

// BootstrapModeVariants are the seven buffered renderers compared for the
// shared bootstrap mode benchmark. plain-fast re-exports plain and is omitted.
var BootstrapModeVariants = []Variant{
	{Name: "react", Bundle: "items-1000.cjs"},
	{Name: "preact", Bundle: "items-1000-preact.cjs"},
	{Name: "preact-precompiled", Bundle: "items-1000-preact-precompiled.cjs"},
	{Name: "vue-sfc", Bundle: "items-1000-vue.cjs"},
	{Name: "svelte", Bundle: "items-svelte/server/ssr/entry-server.cjs"},
	{Name: "solid", Bundle: "items-solid/server/ssr/entry-server.cjs"},
	{Name: "plain", Bundle: "items-1000-plain.cjs"},
}

// BootstrapModes are the fixture bootstrap serialization controls.
var BootstrapModes = []string{"legacy", "escape", "raw", "combined"}

// StreamVariant is the streaming React fixture bundle.
var StreamVariant = Variant{Name: "stream", Bundle: "items-1000-stream.cjs"}

// AllVariants includes the buffered variants and the streaming variant.
func AllVariants() []Variant {
	out := slices.Clone(BufferedVariants)
	out = append(out, StreamVariant)
	return out
}

// PageCase describes one matched page shape. Items selects the genuine API
// payload size; Limit renders a slice of that payload without shrinking the API
// response or data-total.
type PageCase struct {
	Name          string `json:"name"`
	Items         int    `json:"items"`
	Limit         int    `json:"limit,omitempty"`
	RenderedItems int    `json:"rendered_items"`
	Total         int    `json:"total"`
}

// PageCases covers genuinely small inputs and limited rendering after loading
// all 1,000 items. Keep the names and query fields in sync with
// examples/ssr-fixtures/bench-shared.mjs.
var PageCases = []PageCase{
	{Name: "genuine-20", Items: 20, RenderedItems: 20, Total: 20},
	{Name: "genuine-100", Items: 100, RenderedItems: 100, Total: 100},
	{Name: "genuine-1000", Items: 1000, RenderedItems: 1000, Total: 1000},
	{Name: "limit-20", Items: 1000, Limit: 20, RenderedItems: 20, Total: 1000},
	{Name: "limit-100", Items: 1000, Limit: 100, RenderedItems: 100, Total: 1000},
}

// FindPageCase resolves a page-case name.
func FindPageCase(name string) (PageCase, bool) {
	for _, page := range PageCases {
		if page.Name == name {
			return page, true
		}
	}
	return PageCase{}, false
}

// ParseCaseList resolves a comma-separated list of page cases.
func ParseCaseList(raw string) ([]PageCase, error) {
	if strings.TrimSpace(raw) == "" || raw == "all" {
		return slices.Clone(PageCases), nil
	}
	out := make([]PageCase, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		page, ok := FindPageCase(name)
		if !ok {
			return nil, fmt.Errorf("unknown page case %q", name)
		}
		out = append(out, page)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no page cases selected")
	}
	return out, nil
}

// ParseVariantList resolves a comma-separated list of variant names.
func ParseVariantList(raw string, includeStream bool) ([]Variant, error) {
	available := slices.Clone(BufferedVariants)
	if includeStream {
		available = AllVariants()
	}
	if strings.TrimSpace(raw) == "" || raw == "all" {
		return available, nil
	}
	out := make([]Variant, 0, len(available))
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		found := false
		for _, variant := range available {
			if variant.Name == name {
				out = append(out, variant)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown or unavailable variant %q", name)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no variants selected")
	}
	return out, nil
}

// ParseCharset validates "ascii" (the default) or "escape".
func ParseCharset(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", "ascii":
		return "ascii", nil
	case "escape":
		return "escape", nil
	default:
		return "", fmt.Errorf("unknown charset %q", raw)
	}
}

// ParseBootstrapMode validates one fixture bootstrap mode.
func ParseBootstrapMode(raw string) (string, error) {
	mode := strings.TrimSpace(raw)
	for _, known := range BootstrapModes {
		if mode == known {
			return mode, nil
		}
	}
	return "", fmt.Errorf("unknown bootstrap mode %q", raw)
}

// ParseBootstrapModeList resolves a comma-separated bootstrap mode list or all.
func ParseBootstrapModeList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "all" {
		return slices.Clone(BootstrapModes), nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(BootstrapModes))
	for _, part := range strings.Split(raw, ",") {
		mode, err := ParseBootstrapMode(part)
		if err != nil {
			return nil, err
		}
		if !seen[mode] {
			seen[mode] = true
			out = append(out, mode)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no bootstrap modes selected")
	}
	return out, nil
}

// Query encodes the render route query for a variant, page case, and charset.
func Query(variant string, page PageCase, charset string) string {
	return QueryWithBootstrap(variant, page, charset, "")
}

// QueryWithBootstrap encodes the render route query with an optional fixture
// bootstrap mode. An empty mode leaves the fixture default in place.
func QueryWithBootstrap(variant string, page PageCase, charset, mode string) string {
	q := url.Values{}
	q.Set("renderer", variant)
	q.Set("items", strconv.Itoa(page.Items))
	if page.Limit > 0 {
		q.Set("limit", strconv.Itoa(page.Limit))
	}
	if charset == "escape" {
		q.Set("charset", "escape")
	}
	if mode != "" {
		q.Set("bootstrap", mode)
	}
	return q.Encode()
}

// APIPayload builds the full API payload for a page case's genuine item count.
func APIPayload(page PageCase, charset string) benchfixture.Payload {
	if charset == "escape" {
		return benchfixture.BuildEscapingPayload(page.Items)
	}
	return benchfixture.BuildPayload(page.Items)
}

// ExpectedPayload builds the exact API payload the fixture renders for a case,
// including pagination while retaining the full payload's Total.
func ExpectedPayload(page PageCase, charset string) benchfixture.Payload {
	payload := APIPayload(page, charset)
	if page.Limit > 0 && page.Limit < len(payload.Items) {
		payload.Items = append([]benchfixture.Item(nil), payload.Items[:page.Limit]...)
	}
	return payload
}

// DOMItem is the semantic catalog projection of one rendered item.
type DOMItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Category string `json:"category"`
	Price    string `json:"price"`
	Rating   string `json:"rating"`
	Stock    string `json:"stock"`
}

// Projection is the normalized DOM projection used for cross-runtime and
// cross-framework equivalence checks.
type Projection struct {
	Total       string    `json:"total"`
	GeneratedAt string    `json:"generated_at"`
	Heading     string    `json:"heading"`
	Items       []DOMItem `json:"items"`
}

// Check summarizes the output identity and normalized semantics of one body.
type Check struct {
	BodyBytes         int    `json:"body_bytes"`
	SHA256            string `json:"sha256"`
	DOMSHA256         string `json:"dom_sha256"`
	ExpectedDOMSHA256 string `json:"expected_dom_sha256"`
	BootstrapSHA256   string `json:"bootstrap_sha256"`
	BootstrapBytes    int    `json:"bootstrap_bytes"`
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func attr(node *xhtml.Node, key string) string {
	for _, a := range node.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func nodeText(node *xhtml.Node) string {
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

func findByTag(node *xhtml.Node, tag string, requireAttr string) *xhtml.Node {
	if node.Type == xhtml.ElementNode && node.Data == tag && (requireAttr == "" || attr(node, requireAttr) != "") {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findByTag(child, tag, requireAttr); found != nil {
			return found
		}
	}
	return nil
}

func collectElements(node *xhtml.Node, out *[]*xhtml.Node) {
	if node.Type == xhtml.ElementNode {
		*out = append(*out, node)
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		collectElements(child, out)
	}
}

func expectedProjection(payload benchfixture.Payload) Projection {
	projection := Projection{
		Total:       strconv.Itoa(payload.Total),
		GeneratedAt: payload.GeneratedAt,
		Heading:     fmt.Sprintf("Items (%d)", len(payload.Items)),
		Items:       make([]DOMItem, 0, len(payload.Items)),
	}
	for _, item := range payload.Items {
		projection.Items = append(projection.Items, DOMItem{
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

func projectMarkup(doc *xhtml.Node) (Projection, error) {
	mainNode := findByTag(doc, "main", "data-total")
	if mainNode == nil {
		return Projection{}, fmt.Errorf("rendered HTML missing <main data-total>")
	}
	heading := findByTag(mainNode, "h1", "")
	if heading == nil {
		return Projection{}, fmt.Errorf("rendered HTML missing <h1>")
	}
	list := findByTag(mainNode, "ul", "")
	if list == nil {
		return Projection{}, fmt.Errorf("rendered HTML missing <ul>")
	}
	projection := Projection{
		Total:       attr(mainNode, "data-total"),
		GeneratedAt: attr(mainNode, "data-generated-at"),
		Heading:     nodeText(heading),
	}
	for child := list.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != xhtml.ElementNode {
			continue
		}
		if child.Data != "li" {
			return Projection{}, fmt.Errorf("unexpected <%s> child in item list", child.Data)
		}
		article := findByTag(child, "article", "")
		if article == nil {
			return Projection{}, fmt.Errorf("item %q missing <article>", attr(child, "data-item-id"))
		}
		title := findByTag(article, "h2", "")
		summary := findByTag(article, "p", "")
		details := findByTag(article, "dl", "")
		if title == nil || summary == nil || details == nil {
			return Projection{}, fmt.Errorf("item %q missing h2/p/dl structure", attr(child, "data-item-id"))
		}
		var terms, values []string
		for field := details.FirstChild; field != nil; field = field.NextSibling {
			if field.Type != xhtml.ElementNode {
				continue
			}
			switch field.Data {
			case "dt":
				terms = append(terms, nodeText(field))
			case "dd":
				values = append(values, nodeText(field))
			default:
				return Projection{}, fmt.Errorf("unexpected <%s> in item <dl>", field.Data)
			}
		}
		if !slices.Equal(terms, []string{"Category", "Price", "Rating", "Stock"}) {
			return Projection{}, fmt.Errorf("item %q dt labels = %v", attr(child, "data-item-id"), terms)
		}
		if len(values) != 4 {
			return Projection{}, fmt.Errorf("item %q dd count = %d, want 4", attr(child, "data-item-id"), len(values))
		}
		projection.Items = append(projection.Items, DOMItem{
			ID:       attr(child, "data-item-id"),
			Title:    nodeText(title),
			Summary:  nodeText(summary),
			Category: values[0],
			Price:    values[1],
			Rating:   values[2],
			Stock:    values[3],
		})
	}
	return projection, nil
}

func bootstrapScript(doc *xhtml.Node) (*xhtml.Node, error) {
	var elements []*xhtml.Node
	collectElements(doc, &elements)
	var found *xhtml.Node
	for _, element := range elements {
		if element.Data != "script" || attr(element, "id") != "__PB_SSR_DATA__" {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("rendered HTML has multiple __PB_SSR_DATA__ scripts")
		}
		found = element
	}
	if found == nil {
		return nil, fmt.Errorf("rendered HTML missing __PB_SSR_DATA__ script")
	}
	if got := attr(found, "type"); got != "application/json" {
		return nil, fmt.Errorf("bootstrap script type = %q, want application/json", got)
	}
	return found, nil
}

func scriptText(script *xhtml.Node) string {
	var out strings.Builder
	for child := script.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == xhtml.TextNode {
			out.WriteString(child.Data)
		}
	}
	return out.String()
}

// Verify parses a rendered body and checks expected payload semantics, DOM
// projection, bootstrap JSON, and escaping safety. The variant name tunes the
// title expectation for the streaming fixture.
func Verify(markup, variant string, page PageCase, charset string) (Check, error) {
	doc, err := xhtml.Parse(strings.NewReader(markup))
	if err != nil {
		return Check{}, fmt.Errorf("parse HTML: %w", err)
	}
	titleNode := findByTag(doc, "title", "")
	if titleNode == nil {
		return Check{}, fmt.Errorf("rendered HTML missing <title>")
	}
	wantTitle := fmt.Sprintf("Items (%d)", page.RenderedItems)
	if variant == "stream" {
		wantTitle = "Items"
	}
	if got := nodeText(titleNode); got != wantTitle {
		return Check{}, fmt.Errorf("title = %q, want %q", got, wantTitle)
	}

	projection, err := projectMarkup(doc)
	if err != nil {
		return Check{}, err
	}
	expectedPayload := ExpectedPayload(page, charset)
	expected := expectedProjection(expectedPayload)
	if !reflect.DeepEqual(projection, expected) {
		return Check{}, fmt.Errorf("DOM projection mismatch: got %d items total=%q generatedAt=%q heading=%q, want %d items total=%q generatedAt=%q heading=%q",
			len(projection.Items), projection.Total, projection.GeneratedAt, projection.Heading,
			len(expected.Items), expected.Total, expected.GeneratedAt, expected.Heading)
	}

	script, err := bootstrapScript(doc)
	if err != nil {
		return Check{}, err
	}
	rawBootstrap := scriptText(script)
	if strings.ContainsAny(rawBootstrap, "<>&") {
		return Check{}, fmt.Errorf("bootstrap script contains unescaped HTML character")
	}
	var decoded benchfixture.Payload
	if err := json.Unmarshal([]byte(rawBootstrap), &decoded); err != nil {
		return Check{}, fmt.Errorf("invalid __PB_SSR_DATA__ JSON: %w", err)
	}
	if !reflect.DeepEqual(decoded, expectedPayload) {
		return Check{}, fmt.Errorf("bootstrap payload mismatch: got %d items total=%d generatedAt=%q, want %d items total=%d generatedAt=%q",
			len(decoded.Items), decoded.Total, decoded.GeneratedAt,
			len(expectedPayload.Items), expectedPayload.Total, expectedPayload.GeneratedAt)
	}

	if charset == "escape" {
		var elements []*xhtml.Node
		collectElements(doc, &elements)
		for _, element := range elements {
			if element.Data == "img" {
				return Check{}, fmt.Errorf("escaping payload produced a literal <img> element")
			}
			for _, a := range element.Attr {
				if strings.HasPrefix(strings.ToLower(a.Key), "on") {
					return Check{}, fmt.Errorf("escaping payload produced event handler attribute %q", a.Key)
				}
			}
		}
		if variant != "stream" {
			if got := strings.Count(markup, "<script"); got != 1 {
				return Check{}, fmt.Errorf("rendered HTML has %d literal <script occurrences, want 1", got)
			}
			if got := strings.Count(markup, "</script>"); got != 1 {
				return Check{}, fmt.Errorf("rendered HTML has %d literal </script> occurrences, want 1", got)
			}
		}
	}

	projectionJSON, err := json.Marshal(projection)
	if err != nil {
		return Check{}, fmt.Errorf("encode DOM projection: %w", err)
	}
	expectedJSON, err := json.Marshal(expected)
	if err != nil {
		return Check{}, fmt.Errorf("encode expected DOM projection: %w", err)
	}
	return Check{
		BodyBytes:         len(markup),
		SHA256:            sha256Hex([]byte(markup)),
		DOMSHA256:         sha256Hex(projectionJSON),
		ExpectedDOMSHA256: sha256Hex(expectedJSON),
		BootstrapSHA256:   sha256Hex([]byte(rawBootstrap)),
		BootstrapBytes:    len(rawBootstrap),
	}, nil
}
