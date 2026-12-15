package pbssrtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

var (
	// ErrBootstrapNotFound is returned when an HTML document does not contain a
	// matching <script type="application/json" id="..."> bootstrap element.
	ErrBootstrapNotFound = errors.New("pbssrtest: bootstrap script not found")

	// ErrDuplicateBootstrap is returned when multiple <script type="application/json">
	// elements share the requested bootstrap id.
	ErrDuplicateBootstrap = errors.New("pbssrtest: duplicate bootstrap script")
)

// MetaTag describes a parsed HTML <meta> element.
type MetaTag struct {
	Name      string
	Property  string
	HTTPEquiv string
	Content   string
	Charset   string
}

// ReadBody reads and closes res.Body, failing tb if res is nil or reading fails.
func ReadBody(tb testing.TB, res *http.Response) string {
	tb.Helper()
	if res == nil {
		tb.Fatal("pbssrtest.ReadBody: nil *http.Response")
	}
	if res.Body == nil {
		return ""
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		tb.Fatalf("pbssrtest.ReadBody: %v", err)
	}
	return string(raw)
}

// RequireStatus fails tb when got != want. Pass rec.Code from
// *httptest.ResponseRecorder or res.StatusCode from *http.Response.
func RequireStatus(tb testing.TB, got, want int) {
	tb.Helper()
	if got != want {
		tb.Fatalf("status = %d (%s), want %d (%s)", got, http.StatusText(got), want, http.StatusText(want))
	}
}

// RequireHeader fails tb when h.Get(name) does not equal want.
func RequireHeader(tb testing.TB, h http.Header, name, want string) {
	tb.Helper()
	if got := h.Get(name); got != want {
		tb.Fatalf("header %q = %q, want %q", name, got, want)
	}
}

// RequireHeaderContains fails tb when none of the values for header name
// contain substr (matched case-insensitively).
func RequireHeaderContains(tb testing.TB, h http.Header, name, substr string) {
	tb.Helper()
	values := h.Values(name)
	needle := strings.ToLower(substr)
	for _, value := range values {
		if strings.Contains(strings.ToLower(value), needle) {
			return
		}
	}
	tb.Fatalf("header %q = %q, want value containing %q", name, values, substr)
}

// RequirePrivateHeaders fails tb unless Cache-Control contains both the
// "private" and "no-store" directives enforced by pbssr for private renders.
func RequirePrivateHeaders(tb testing.TB, h http.Header) {
	tb.Helper()
	var hasPrivate, hasNoStore bool
	for _, value := range h.Values("Cache-Control") {
		for part := range strings.SplitSeq(value, ",") {
			token, _, _ := strings.Cut(part, "=")
			switch strings.ToLower(strings.TrimSpace(token)) {
			case "private":
				hasPrivate = true
			case "no-store":
				hasNoStore = true
			}
		}
	}
	if !hasPrivate || !hasNoStore {
		tb.Fatalf("Cache-Control = %q, want both private and no-store directives", h.Values("Cache-Control"))
	}
}

// ExtractTitle parses htmlDoc using an HTML5 parser and returns the text
// content of the first <title> element and true, or ("", false) when absent.
func ExtractTitle(htmlDoc string) (string, bool) {
	doc, err := html.Parse(strings.NewReader(htmlDoc))
	if err != nil {
		return "", false
	}
	var found bool
	var title string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found {
			return
		}
		if n.Type == html.ElementNode && n.Data == "title" {
			found = true
			title = collectText(n)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return title, found
}

// RequireTitle fails tb unless htmlDoc contains a <title> element whose text
// equals want.
func RequireTitle(tb testing.TB, htmlDoc, want string) {
	tb.Helper()
	got, ok := ExtractTitle(htmlDoc)
	if !ok {
		tb.Fatalf("HTML document missing <title>, want %q", want)
	}
	if got != want {
		tb.Fatalf("<title> = %q, want %q", got, want)
	}
}

// ExtractMeta parses htmlDoc and returns all <meta> elements in document order.
func ExtractMeta(htmlDoc string) []MetaTag {
	doc, err := html.Parse(strings.NewReader(htmlDoc))
	if err != nil {
		return nil
	}
	var tags []MetaTag
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "meta" {
			var tag MetaTag
			for _, a := range n.Attr {
				switch strings.ToLower(a.Key) {
				case "name":
					tag.Name = a.Val
				case "property":
					tag.Property = a.Val
				case "http-equiv":
					tag.HTTPEquiv = a.Val
				case "content":
					tag.Content = a.Val
				case "charset":
					tag.Charset = a.Val
				}
			}
			tags = append(tags, tag)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return tags
}

// MetaContent returns the content attribute of the first <meta> element whose
// name or property attribute matches nameOrProperty case-insensitively.
func MetaContent(htmlDoc, nameOrProperty string) (string, bool) {
	if nameOrProperty == "" {
		return "", false
	}
	for _, tag := range ExtractMeta(htmlDoc) {
		if strings.EqualFold(tag.Name, nameOrProperty) || strings.EqualFold(tag.Property, nameOrProperty) {
			return tag.Content, true
		}
	}
	return "", false
}

// RequireMeta fails tb unless htmlDoc contains a <meta> element with matching
// name or property (case-insensitive) whose content equals want.
func RequireMeta(tb testing.TB, htmlDoc, nameOrProperty, want string) {
	tb.Helper()
	got, ok := MetaContent(htmlDoc, nameOrProperty)
	if !ok {
		tb.Fatalf("HTML document missing <meta name/property=%q>, want %q", nameOrProperty, want)
	}
	if got != want {
		tb.Fatalf("<meta name/property=%q> content = %q, want %q", nameOrProperty, got, want)
	}
}

// ExtractBootstrapRaw parses htmlDoc with an HTML5 parser and extracts the
// validated JSON payload from <script type="application/json" id="...">.
// An empty id defaults to DefaultBootstrapID ("__PB_SSR_DATA__").
//
// Because extraction uses a real HTML5 parser rather than a substring search,
// unescaped </script> sequences break parsing and fail JSON validation.
func ExtractBootstrapRaw(htmlDoc, id string) (json.RawMessage, error) {
	if id == "" {
		id = DefaultBootstrapID
	}
	doc, err := html.Parse(strings.NewReader(htmlDoc))
	if err != nil {
		return nil, fmt.Errorf("pbssrtest: parse HTML: %w", err)
	}

	var matches []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "script" {
			var attrID, attrType string
			for _, a := range n.Attr {
				switch strings.ToLower(a.Key) {
				case "id":
					attrID = a.Val
				case "type":
					attrType = a.Val
				}
			}
			if attrID == id && isJSONScriptType(attrType) {
				matches = append(matches, strings.TrimSpace(collectText(n)))
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("%w: %q", ErrBootstrapNotFound, id)
	case 1:
	default:
		return nil, fmt.Errorf("%w: %q (%d elements)", ErrDuplicateBootstrap, id, len(matches))
	}

	raw := []byte(matches[0])
	if !json.Valid(raw) {
		return nil, fmt.Errorf("pbssrtest: bootstrap script %q does not contain valid JSON", id)
	}
	return json.RawMessage(raw), nil
}

// UnmarshalBootstrap extracts and JSON-unmarshals the bootstrap script payload
// for id (defaulting to DefaultBootstrapID when empty) into T.
func UnmarshalBootstrap[T any](htmlDoc, id string) (T, error) {
	var zero T
	raw, err := ExtractBootstrapRaw(htmlDoc, id)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("pbssrtest: unmarshal bootstrap %q: %w", effectiveBootstrapID(id), err)
	}
	return out, nil
}

// Bootstrap extracts and JSON-unmarshals the bootstrap script payload for id
// (defaulting to DefaultBootstrapID when empty) into T, failing tb on error.
func Bootstrap[T any](tb testing.TB, htmlDoc, id string) T {
	tb.Helper()
	out, err := UnmarshalBootstrap[T](htmlDoc, id)
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

// RequireNoBootstrap fails tb if htmlDoc contains a <script type="application/json">
// element with id (defaulting to DefaultBootstrapID when empty).
func RequireNoBootstrap(tb testing.TB, htmlDoc, id string) {
	tb.Helper()
	raw, err := ExtractBootstrapRaw(htmlDoc, id)
	if errors.Is(err, ErrBootstrapNotFound) {
		return
	}
	if err != nil {
		tb.Fatalf("expected no bootstrap script %q, got unexpected script error: %v", effectiveBootstrapID(id), err)
	}
	tb.Fatalf("expected no bootstrap script %q, found %s", effectiveBootstrapID(id), string(raw))
}

func effectiveBootstrapID(id string) string {
	if id == "" {
		return DefaultBootstrapID
	}
	return id
}

func isJSONScriptType(attrType string) bool {
	if strings.TrimSpace(attrType) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(attrType)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/json")
}

func collectText(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}
