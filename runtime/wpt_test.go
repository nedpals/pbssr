package runtime_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/runtime"
)

const wptStart = `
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

const wptFinish = `
done();
var __PB_SSR__ = { run: () => wptCompletion };
`

const wptURLCases = `
for (const row of urlCases) {
  test(() => {
    const makeURL = () => row.base === null ? new URL(row.input) : new URL(row.input, row.base);
    if (row.failure) {
      assert_throws_js(TypeError, makeURL);
      return;
    }
    const url = makeURL();
    for (const key of ['href', 'origin', 'protocol', 'username', 'password', 'host', 'hostname', 'port', 'pathname', 'search', 'hash']) {
      if (Object.prototype.hasOwnProperty.call(row, key)) assert_equals(url[key], row[key], key);
    }
  }, JSON.stringify([row.input, row.base]));
}
`

type wptFailure struct {
	Name    string
	Status  int
	Message string
}

type wptResult struct {
	Harness  int
	Message  string
	Count    int
	Failures []wptFailure
}

func readWPT(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("testdata", "wpt", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

func TestWebPlatform(t *testing.T) {
	harness := readWPT(t, "testharness.js")
	urlCases := "const urlCases = " + readWPT(t, "urltestdata.json") + ";"
	suites := []struct {
		name   string
		source string
		count  int
		fails  map[string]int
	}{
		// Pinned upstream WPT fixtures (wpt@5cd8e3fa).
		{name: "streams_constructor", source: readWPT(t, "constructor.any.js"), count: 1},
		{name: "streams_reader", source: readWPT(t, "rs-utils.js") + "\n" + readWPT(t, "default-reader.any.js"), count: 29},
		{name: "url_constructor", source: urlCases + wptURLCases, count: 20},
		{name: "url_searchparams", source: readWPT(t, "url-searchparams.any.js"), count: 4},
		{name: "url_searchparams_append", source: readWPT(t, "urlsearchparams-append.any.js"), count: 4},
		{name: "url_searchparams_delete", source: readWPT(t, "urlsearchparams-delete.any.js"), count: 8},
		{name: "url_searchparams_foreach", source: readWPT(t, "urlsearchparams-foreach.any.js"), count: 6},
		{name: "url_searchparams_has", source: readWPT(t, "urlsearchparams-has.any.js"), count: 4},
		{name: "url_searchparams_sort", source: readWPT(t, "urlsearchparams-sort.any.js"), count: 17},
		{name: "url_searchparams_stringifier", source: readWPT(t, "urlsearchparams-stringifier.any.js"), count: 14},
		// Locally authored contract suites for declared pbssr/runtime Web APIs.
		{name: "url_contract", source: readWPT(t, "url-contract.any.js"), count: 8},
		{name: "transform_streams_contract", source: readWPT(t, "transform-streams-contract.any.js"), count: 9},
		{name: "abort_contract", source: readWPT(t, "abort-contract.any.js"), count: 8},
	}

	const wantTotalExecuted = 132
	const wantTotalPassed = 132
	totalExecuted, totalPassed := 0, 0

	for _, suite := range suites {
		t.Run(suite.name, func(t *testing.T) {
			bundle := strings.Join([]string{harness, wptStart, suite.source, wptFinish}, "\n")
			r := newTestRuntime(t, bundle, func(cfg *runtime.Config) { cfg.BundleName = suite.name + ".js" })
			res, err := runtime.Call[wptResult](r, t.Context(), "run")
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
					t.Errorf("regression %q (status %d): %s", failure.Name, failure.Status, failure.Message)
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
		t.Fatalf("runtime WPT totals: executed=%d (want %d), passed=%d (want %d)", totalExecuted, wantTotalExecuted, totalPassed, wantTotalPassed)
	}
}
