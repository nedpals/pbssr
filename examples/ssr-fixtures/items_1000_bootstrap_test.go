package ssrfixtures_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
	xhtml "golang.org/x/net/html"
)

var items1000BootstrapModes = []string{"legacy", "escape", "raw", "combined"}

func fetchItems1000BootstrapModeBody(
	tb testing.TB,
	r *pbssr.Renderer,
	limit int,
	mode string,
) string {
	tb.Helper()
	target := "http://127.0.0.1/"
	query := url.Values{}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if mode != "" {
		query.Set("bootstrap", mode)
	}
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	res, err := r.Fetch(httptest.NewRequest(http.MethodGet, target, nil), pbssr.FetchOptions{})
	if err != nil {
		tb.Fatalf("fetch bootstrap=%s: %v", mode, err)
	}
	body := string(readBody(tb, res))
	if res.StatusCode != http.StatusOK {
		tb.Fatalf("bootstrap=%s status = %d, want 200", mode, res.StatusCode)
	}
	timings := parseServerTiming(res.Header.Get("Server-Timing"))
	for _, name := range []string{"fetch", "text", "parse", "render", "serialize", "total"} {
		if _, ok := timings[name]; !ok {
			tb.Fatalf("bootstrap=%s Server-Timing missing %q: %q", mode, name, res.Header.Get("Server-Timing"))
		}
	}
	return body
}

func checkItems1000BootstrapModes(
	t *testing.T,
	raw []byte,
	limit int,
	bundlePath string,
	check func(t *testing.T, mode, markup string),
) {
	t.Helper()
	r := newItems1000RendererForBundle(raw, bundlePath)
	t.Cleanup(func() { _ = r.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := r.Warmup(ctx, 1)
	cancel()
	if err != nil {
		t.Fatalf("warmup: %v", err)
	}

	var reference string
	for _, mode := range items1000BootstrapModes {
		markup := fetchItems1000BootstrapModeBody(t, r, limit, mode)
		if reference == "" {
			reference = markup
		} else if markup != reference {
			t.Fatalf("%s HTML differs from legacy mode", mode)
		}
		check(t, mode, markup)
	}
}

func TestItems1000BootstrapModes(t *testing.T) {
	ensureBuilt(t)
	standard := buildProfilePayload(items1000SmallCount)
	escaping := buildEscapingProfilePayload(items1000SmallCount)
	escapingRaw, err := marshalProfilePayloadNoEscapeHTML(escaping)
	if err != nil {
		t.Fatalf("marshal escaping payload: %v", err)
	}
	for _, tc := range []struct {
		name     string
		payload  profileItemsPayload
		raw      []byte
		escaping bool
	}{
		{name: "ascii", payload: standard, raw: mustMarshalProfilePayload(t, standard)},
		{name: "escaping", payload: escaping, raw: escapingRaw, escaping: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := items1000ExpectedProjection(tc.payload)
			for _, base := range items1000BaseVariants {
				t.Run(base.name, func(t *testing.T) {
					checkItems1000BootstrapModes(t, tc.raw, 0, base.bundlePath, func(t *testing.T, mode, markup string) {
						if projection := projectItems1000HTML(t, markup); !reflect.DeepEqual(projection, expected) {
							t.Fatalf("%s DOM mismatch", mode)
						}
						assertItems1000Bootstrap(t, markup, tc.payload)
						if tc.escaping {
							assertEscapingHTMLSafe(t, markup)
						}
					})
				})
			}
		})
	}
}

func TestItems1000BootstrapSnapshotFallbacks(t *testing.T) {
	ensureBuilt(t)
	payload := buildProfilePayload(items1000SmallCount)
	raw := mustMarshalProfilePayload(t, payload)

	t.Run("pagination", func(t *testing.T) {
		full := buildProfilePayload(items1000Count)
		checkItems1000BootstrapModes(t, mustMarshalProfilePayload(t, full), items1000SmallCount, items1000PlainBundlePath,
			func(t *testing.T, mode, markup string) {
				if got := strings.Count(markup, "data-item-id="); got != items1000SmallCount {
					t.Fatalf("%s paginated rendered items = %d, want %d", mode, got, items1000SmallCount)
				}
				assertItems1000Bootstrap(t, markup, items1000SlicedPayload(full, items1000SmallCount))
			})
	})

	t.Run("private-fields", func(t *testing.T) {
		privateRaw := bytes.Replace(raw, []byte(`{`), []byte(`{"private":"TOP_SECRET_ROOT",`), 1)
		privateRaw = bytes.Replace(privateRaw, []byte(`{"id":1,`), []byte(`{"private":"TOP_SECRET_ITEM","id":1,`), 1)
		checkItems1000BootstrapModes(t, privateRaw, 0, items1000PlainBundlePath,
			func(t *testing.T, mode, markup string) {
				if strings.Contains(markup, "TOP_SECRET") || strings.Contains(markup, `"private"`) {
					t.Fatalf("%s leaked non-public field", mode)
				}
				assertItems1000Bootstrap(t, markup, payload)
			})
	})

	t.Run("unsafe-integer", func(t *testing.T) {
		unsafePayload := buildProfilePayload(items1000SmallCount)
		unsafePayload.Items[0].ID = 9007199254740993
		expectedPayload := buildProfilePayload(items1000SmallCount)
		expectedPayload.Items[0].ID = 9007199254740992
		checkItems1000BootstrapModes(t, mustMarshalProfilePayload(t, unsafePayload), 0, items1000PlainBundlePath,
			func(t *testing.T, mode, markup string) {
				if strings.Contains(markup, "9007199254740993") {
					t.Fatalf("%s reused unsafe integer raw JSON", mode)
				}
				assertItems1000Bootstrap(t, markup, expectedPayload)
			})
	})

	t.Run("eligible-raw-reuse", func(t *testing.T) {
		spaced := append([]byte(" \t"), raw...)
		spaced = append(spaced, '\n')
		r := newItems1000RendererForBundle(spaced, items1000PlainBundlePath)
		t.Cleanup(func() { _ = r.Close() })
		escapeMarkup := fetchItems1000BootstrapModeBody(t, r, 0, "escape")
		for _, mode := range []string{"raw", "combined"} {
			markup := fetchItems1000BootstrapModeBody(t, r, 0, mode)
			if markup == escapeMarkup {
				t.Fatalf("%s reserialized eligible raw JSON", mode)
			}
			assertItems1000Bootstrap(t, markup, payload)
		}
	})

	t.Run("missing-items", func(t *testing.T) {
		r := newItems1000RendererForBundle([]byte(`{"generatedAt":"x","total":0}`), items1000PlainBundlePath)
		t.Cleanup(func() { _ = r.Close() })
		if _, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil), pbssr.FetchOptions{}); err == nil {
			t.Fatalf("expected missing items payload to fail")
		}
	})

	t.Run("null-fields", func(t *testing.T) {
		nullRaw := []byte(`{"generatedAt":null,"total":null,"items":[]}`)
		checkItems1000BootstrapModes(t, nullRaw, 0, items1000BundlePath, func(t *testing.T, mode, markup string) {
			var bootstrap map[string]any
			if err := json.Unmarshal([]byte(items1000BootstrapScript(t, markup)), &bootstrap); err != nil {
				t.Fatalf("%s null-field bootstrap invalid: %v", mode, err)
			}
			generatedAt, hasGeneratedAt := bootstrap["generatedAt"]
			total, hasTotal := bootstrap["total"]
			items, hasItems := bootstrap["items"].([]any)
			if !hasGeneratedAt || generatedAt != nil || !hasTotal || total != nil || !hasItems || len(items) != 0 {
				t.Fatalf("%s null fields changed semantics: %#v", mode, bootstrap)
			}
		})
	})
}

func TestBootstrapRawJsonScriptInGoja(t *testing.T) {
	ensureBuilt(t)
	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile("dist/react-document-modes.cjs").WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = r.Close() })

	res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/raw-bootstrap", nil), pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch(/raw-bootstrap): %v", err)
	}
	body := string(readBody(t, res))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("raw bootstrap status = %d, want 200", res.StatusCode)
	}
	if strings.Contains(body, `</script><img`) {
		t.Fatalf("raw bootstrap script broke out of script context:\n%s", body)
	}
	doc, err := xhtml.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("parse raw bootstrap HTML: %v", err)
	}
	var elements []*xhtml.Node
	collectHTMLElements(doc, &elements)
	var script *xhtml.Node
	for _, element := range elements {
		if element.Data == "script" {
			script = element
			break
		}
	}
	if script == nil {
		t.Fatalf("raw bootstrap output missing script:\n%s", body)
	}
	if got := items1000Attr(script, "id"); got != "raw\"data\r" {
		t.Fatalf("raw bootstrap id = %q", got)
	}
	if got := items1000Attr(script, "nonce"); got != "raw\"nonce><script>" {
		t.Fatalf("raw bootstrap nonce = %q", got)
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(items1000Text(script)), &parsed); err != nil {
		t.Fatalf("raw bootstrap script content invalid: %v", err)
	}
	if want := "</script><img src=x onerror=alert(1)> & \u2028 \u2029"; parsed["text"] != want {
		t.Fatalf("raw bootstrap text = %q, want %q", parsed["text"], want)
	}
}

func streamItems1000BootstrapScript(tb testing.TB, markup string) string {
	tb.Helper()
	doc, err := xhtml.Parse(strings.NewReader(markup))
	if err != nil {
		tb.Fatalf("parse streamed HTML: %v", err)
	}
	var elements []*xhtml.Node
	collectHTMLElements(doc, &elements)
	var script *xhtml.Node
	for _, element := range elements {
		if element.Data == "script" && items1000Attr(element, "id") == "__PB_SSR_DATA__" {
			if script != nil {
				tb.Fatalf("multiple __PB_SSR_DATA__ scripts")
			}
			script = element
		}
	}
	if script == nil {
		tb.Fatalf("missing __PB_SSR_DATA__ script")
	}
	var out strings.Builder
	for child := script.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == xhtml.TextNode {
			out.WriteString(child.Data)
		}
	}
	return out.String()
}

func TestItems1000StreamBootstrapModes(t *testing.T) {
	ensureBuilt(t)
	standard := buildProfilePayload(items1000SmallCount)
	escaping := buildEscapingProfilePayload(items1000SmallCount)
	escapingRaw, err := marshalProfilePayloadNoEscapeHTML(escaping)
	if err != nil {
		t.Fatalf("marshal escaping payload: %v", err)
	}
	for _, tc := range []struct {
		name     string
		payload  profileItemsPayload
		raw      []byte
		escaping bool
	}{
		{name: "ascii", payload: standard, raw: mustMarshalProfilePayload(t, standard)},
		{name: "escaping", payload: escaping, raw: escapingRaw, escaping: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newItems1000StreamRenderer(tc.raw)
			t.Cleanup(func() { _ = r.Close() })
			var reference string
			for _, mode := range items1000BootstrapModes {
				w := newItems1000TTFBWriter(true)
				target := "http://127.0.0.1/?bootstrap=" + url.QueryEscape(mode)
				if err := r.ServeFetch(w, httptest.NewRequest(http.MethodGet, target, nil), pbssr.FetchOptions{}); err != nil {
					t.Fatalf("stream bootstrap=%s: %v", mode, err)
				}
				markup := w.body.String()
				raw := streamItems1000BootstrapScript(t, markup)
				if strings.ContainsAny(raw, "<>&\u2028\u2029") {
					t.Fatalf("stream bootstrap=%s contains unescaped script-context character", mode)
				}
				var got profileItemsPayload
				if err := json.Unmarshal([]byte(raw), &got); err != nil || !reflect.DeepEqual(got, tc.payload) {
					t.Fatalf("stream bootstrap=%s payload mismatch: err=%v", mode, err)
				}
				if tc.escaping {
					doc, err := xhtml.Parse(strings.NewReader(markup))
					if err != nil {
						t.Fatalf("parse streamed escaping HTML: %v", err)
					}
					var elements []*xhtml.Node
					collectHTMLElements(doc, &elements)
					for _, element := range elements {
						if element.Data == "img" {
							t.Fatalf("stream escaping payload injected <img>")
						}
						for _, attr := range element.Attr {
							if strings.HasPrefix(strings.ToLower(attr.Key), "on") {
								t.Fatalf("stream escaping payload injected %q attribute", attr.Key)
							}
						}
					}
				}
				if reference == "" {
					reference = markup
				} else if markup != reference {
					t.Fatalf("stream %s HTML differs from legacy mode", mode)
				}
			}
		})
	}
}
