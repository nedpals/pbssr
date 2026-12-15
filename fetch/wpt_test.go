package fetch_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

const fetchWPTStart = `
var __PB_SSR__ = {
  run() {
    setup({ explicit_done: true });
    var wptCompletion = new Promise(resolve => {
      add_completion_callback((tests, harness) => resolve({
        harness: harness.status,
        message: harness.message,
        count: tests.length,
        failures: tests.filter(test => test.status !== test.PASS)
          .map(test => ({ name: test.name, status: test.status, message: test.message })),
      }));
    });
`

const fetchWPTFinish = `
    done();
    return wptCompletion;
  },
};
`

type fetchWPTFailure struct {
	Name    string
	Status  int
	Message string
}

type fetchWPTResult struct {
	Harness  int
	Message  string
	Count    int
	Failures []fetchWPTFailure
}

func readFetchWPT(t *testing.T, relPath string) string {
	t.Helper()
	src, err := os.ReadFile(relPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

func newWPTFetchHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Server", "pbssr-wpt")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"method":      r.Method,
			"query":       r.URL.RawQuery,
			"custom":      r.Header.Get("X-Custom"),
			"contentType": r.Header.Get("Content-Type"),
			"body":        string(body),
		})
	})
	mux.HandleFunc("/api/cookies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "session=abc; Path=/")
		w.Header().Add("Set-Cookie", "theme=dark; Path=/")
		w.Header().Add("X-Multi", "one")
		w.Header().Add("X-Multi", "two")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		code, err := strconv.Atoi(r.URL.Query().Get("code"))
		if err != nil || code < 100 || code > 599 {
			code = http.StatusBadRequest
		}
		w.WriteHeader(code)
	})
	mux.HandleFunc("/api/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/target", http.StatusFound)
	})
	mux.HandleFunc("/api/target", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "landed")
	})
	mux.HandleFunc("/api/slow", func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	mux.HandleFunc("/api/binary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte{0, 1, 2, 127, 128, 255})
	})
	return mux
}

func TestFetchWebAPIContracts(t *testing.T) {
	harness := readFetchWPT(t, filepath.Join("..", "runtime", "testdata", "wpt", "testharness.js"))
	handler := newWPTFetchHandler()
	origin, err := url.Parse("https://wpt.example.test/page")
	if err != nil {
		t.Fatal(err)
	}

	readUpstream := func(name string) string {
		return readFetchWPT(t, filepath.Join("testdata", "wpt", "upstream", name))
	}
	withFetchUtils := func(name string) string {
		return readUpstream("resources/utils.js") + "\n" + readUpstream(name)
	}
	fail := func(names ...string) map[string]int {
		out := make(map[string]int, len(names))
		for _, name := range names {
			out[name] = 1
		}
		return out
	}

	suites := []struct {
		name   string
		source string
		count  int
		fails  map[string]int
	}{
		// Locally authored contract suites.
		{name: "headers_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "headers-contract.any.js")), count: 6},
		{name: "request_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "request-contract.any.js")), count: 6},
		{name: "response_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "response-contract.any.js")), count: 6},
		{name: "fetch_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "fetch-contract.any.js")), count: 10},
		// Pinned upstream WPT fixtures (wpt@5cd8e3fa).
		{name: "headers_casing", source: readUpstream("headers/headers-casing.any.js"), count: 4},
		{name: "headers_combine", source: readUpstream("headers/headers-combine.any.js"), count: 6},
		{name: "headers_normalize", source: readUpstream("headers/headers-normalize.any.js"), count: 3},
		{name: "headers_structure", source: readUpstream("headers/headers-structure.any.js"), count: 8},
		{name: "headers_errors", source: readUpstream("headers/headers-errors.any.js"), count: 18, fails: fail(
			"Create headers giving bad header value as init argument",
			"Check headers set with an invalid value invalidĀ",
			"Check headers append with an invalid value invalidĀ",
		)},
		{name: "headers_basic", source: readUpstream("headers/headers-basic.any.js"), count: 23, fails: fail(
			"Create headers with null should throw",
			"Create headers with 1 should throw",
			"Create headers with existing headers with custom iterator",
			"Check keys method",
			"Check values method",
			"Check entries method",
			"Iteration skips elements removed while iterating",
			"Removing elements already iterated over causes an element to be skipped during iteration",
			"Appending a value pair during iteration causes it to be reached during iteration",
			"Prepending a value pair before the current element position causes it to be skipped during iteration and adds the current element a second time",
		)},
		{name: "request_constructor_init_body_override", source: readUpstream("request/request-constructor-init-body-override.any.js"), count: 2},
		{name: "request_consume_empty", source: readUpstream("request/request-consume-empty.any.js"), count: 14},
		{name: "request_consume", source: withFetchUtils("request/request-consume.any.js"), count: 45},
		{name: "request_init_002", source: readUpstream("request/request-init-002.any.js"), count: 8, fails: fail(
			"Initialize Request's body with \"[object Object]\", multipart/form-data",
		)},
		{name: "request_init_contenttype", source: readUpstream("request/request-init-contenttype.any.js"), count: 18, fails: fail(
			"Default Content-Type for Request with FormData body",
		)},
		{name: "request_disturbed", source: withFetchUtils("request/request-disturbed.any.js"), count: 9, fails: fail(
			"Input request used for creating new request became disturbed",
			"Input request used for creating new request became disturbed even if body is not used",
			"Request construction failure should not set \"bodyUsed\"",
		)},
		{name: "response_consume_empty", source: readUpstream("response/response-consume-empty.any.js"), count: 14},
		{name: "response_error_from_stream", source: readUpstream("response/response-error-from-stream.any.js"), count: 14},
		{name: "response_init_001", source: readUpstream("response/response-init-001.any.js"), count: 9},
		{name: "response_init_002", source: withFetchUtils("response/response-init-002.any.js"), count: 8, fails: fail(
			"Initialize Response's body with multipart/form-data",
		)},
		{name: "response_init_contenttype", source: readUpstream("response/response-init-contenttype.any.js"), count: 18, fails: fail(
			"Default Content-Type for Response with FormData body",
		)},
		{name: "response_static_error", source: readUpstream("response/response-static-error.any.js"), count: 2, fails: fail(
			"the 'guard' of the Headers instance should be immutable",
		)},
		{name: "response_static_json", source: readUpstream("response/response-static-json.any.js"), count: 16, fails: fail(
			"Throws TypeError when calling static json() with a status of 204",
			"Throws TypeError when calling static json() with a status of 205",
			"Throws TypeError when calling static json() with a status of 304",
			"Check static json() throws when data is not encodable",
		)},
		{name: "response_static_redirect", source: readUpstream("response/response-static-redirect.any.js"), count: 11, fails: fail(
			"Check error returned when giving invalid url to redirect()",
			"Check error returned when giving invalid status to redirect(), status = 200",
			"Check error returned when giving invalid status to redirect(), status = 309",
			"Check error returned when giving invalid status to redirect(), status = 400",
			"Check error returned when giving invalid status to redirect(), status = 500",
		)},
		{name: "response_consume_stream", source: withFetchUtils("response/response-consume-stream.any.js"), count: 15, fails: fail(
			"Read form data response's body as readableStream with mode=undefined",
			"Read blob response's body as readableStream with mode=byob",
			"Read text response's body as readableStream with mode=byob",
			"Read URLSearchParams response's body as readableStream with mode=byob",
			"Read array buffer response's body as readableStream with mode=byob",
			"Read form data response's body as readableStream with mode=byob",
			"Reading with offset from Response stream",
		)},
		{name: "fetch_request_head", source: readUpstream("basic/request-head.any.js"), count: 1},
		{name: "fetch_abort_request", source: readUpstream("abort/request.any.js"), count: 18},
		{name: "fetch_body_mime_type", source: readUpstream("body/mime-type.any.js"), count: 20},
		{name: "fetch_body_formdata", source: readUpstream("body/formdata.any.js"), count: 3, fails: fail(
			"Consume multipart/form-data headers case-insensitively",
		)},
	}

	const wantTotalExecuted = 335
	const wantTotalPassed = 297
	totalExecuted, totalPassed := 0, 0

	allow, err := fetch.AllowRoutes(
		"GET /api/echo",
		"POST /api/echo",
		"GET /api/cookies",
		"GET /api/status",
		"GET /api/redirect",
		"GET /api/target",
		"GET /api/slow",
		"GET /api/binary",
	)
	if err != nil {
		t.Fatal(err)
	}

	for _, suite := range suites {
		t.Run(suite.name, func(t *testing.T) {
			bundle := strings.Join([]string{harness, fetchWPTStart, suite.source, fetchWPTFinish}, "\n")
			rt := runtime.New(runtime.Config{
				RenderTimeout: -1,
				Modules: []runtime.Module{
					fetch.New(fetch.Config{
						Handler:              handler,
						AllowFetch:           allow,
						DisableOutboundFetch: true,
					}),
				},
				Bundle: runtime.BundleBytes(suite.name+".js", []byte(bundle)).WithDevReload(),
			})
			t.Cleanup(func() { _ = rt.Close() })

			ctx := fetch.WithRequest(t.Context(), fetch.RequestScope{Location: origin})
			res, err := runtime.Call[fetchWPTResult](rt, ctx, "run")
			if err != nil {
				t.Fatal(err)
			}
			if res.Harness != 0 {
				t.Fatalf("harness status %d: %s", res.Harness, res.Message)
			}
			if res.Count != suite.count {
				t.Errorf("ran %d tests, want %d", res.Count, suite.count)
			}
			passed := res.Count - len(res.Failures)
			wantPassed := suite.count - len(suite.fails)
			if passed != wantPassed {
				t.Errorf("passed %d tests, want %d", passed, wantPassed)
			}
			actual := make(map[string]int, len(res.Failures))
			for _, failure := range res.Failures {
				actual[failure.Name] = failure.Status
				if suite.fails[failure.Name] != failure.Status {
					t.Errorf("%q (status %d): %s", failure.Name, failure.Status, failure.Message)
				}
			}
			for name, status := range suite.fails {
				if actual[name] != status {
					t.Errorf("expected failure %q changed status; update the baseline", name)
				}
			}
			totalExecuted += res.Count
			totalPassed += passed
			t.Logf("%d/%d passed, %d expected failures", passed, res.Count, len(suite.fails))
		})
	}
	if totalExecuted != wantTotalExecuted || totalPassed != wantTotalPassed {
		t.Fatalf("Fetch contract totals: executed=%d (want %d), passed=%d (want %d)", totalExecuted, wantTotalExecuted, totalPassed, wantTotalPassed)
	}
}
