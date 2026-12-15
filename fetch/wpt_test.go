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

	suites := []struct {
		name   string
		source string
		count  int
	}{
		{name: "headers_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "headers-contract.any.js")), count: 6},
		{name: "request_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "request-contract.any.js")), count: 6},
		{name: "response_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "response-contract.any.js")), count: 6},
		{name: "fetch_contract", source: readFetchWPT(t, filepath.Join("testdata", "wpt", "fetch-contract.any.js")), count: 10},
	}

	const wantTotalExecuted = 28
	const wantTotalPassed = 28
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
				BundleBytes: []byte(bundle),
				BundleName:  suite.name + ".js",
				Modules: []runtime.Module{
					fetch.New(fetch.Config{
						Handler:              handler,
						AllowFetch:           allow,
						DisableOutboundFetch: true,
					}),
				},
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
			for _, failure := range res.Failures {
				t.Errorf("%q (status %d): %s", failure.Name, failure.Status, failure.Message)
			}
			totalExecuted += res.Count
			totalPassed += passed
			t.Logf("%d/%d passed", passed, res.Count)
		})
	}
	if totalExecuted != wantTotalExecuted || totalPassed != wantTotalPassed {
		t.Fatalf("Fetch contract totals: executed=%d (want %d), passed=%d (want %d)", totalExecuted, wantTotalExecuted, totalPassed, wantTotalPassed)
	}
}
