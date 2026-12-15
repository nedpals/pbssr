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
urlCases.forEach((row, index) => {
  if (typeof row !== 'object' || row === null) return;
  test(() => {
    const makeURL = () => row.base == null ? new URL(row.input) : new URL(row.input, row.base);
    if (row.failure) {
      assert_throws_js(TypeError, makeURL);
      return;
    }
    const url = makeURL();
    for (const key of ['href', 'origin', 'protocol', 'username', 'password', 'host', 'hostname', 'port', 'pathname', 'search', 'hash']) {
      if (Object.prototype.hasOwnProperty.call(row, key)) assert_equals(url[key], row[key], key);
    }
  }, index + ' ' + JSON.stringify([row.input, row.base]));
});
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
	withDeps := func(name string, deps ...string) string {
		src := readWPT(t, name)
		if len(deps) == 0 {
			return src
		}
		parts := make([]string, 0, len(deps)+1)
		for _, dep := range deps {
			parts = append(parts, readWPT(t, dep))
		}
		parts = append(parts, src)
		return strings.Join(parts, "\n")
	}
	suites := []struct {
		name   string
		source string
		count  int
		fails  map[string]int
	}{
		// Pinned upstream WPT fixtures (wpt@5cd8e3fa).
		{name: "streams_constructor", source: readWPT(t, "constructor.any.js"), count: 1},
		{name: "streams_reader", source: withDeps("default-reader.any.js", "rs-utils.js"), count: 29},
		{name: "streams_readable_reentrant_strategies", source: withDeps("streams-readable-reentrant-strategies.any.js", "streams-recording-streams.js", "rs-utils.js", "streams-test-utils.js"), count: 10},
		{name: "streams_readable_tee", source: withDeps("streams-readable-tee.any.js", "rs-utils.js", "streams-test-utils.js", "streams-recording-streams.js", "streams-rs-test-templates.js"), count: 26},
		{name: "streams_transform_backpressure", source: withDeps("streams-transform-backpressure.any.js", "streams-recording-streams.js", "streams-test-utils.js"), count: 14},
		{name: "streams_transform_errors", source: withDeps("streams-transform-errors.any.js", "streams-test-utils.js"), count: 21},
		{name: "streams_transform_flush", source: withDeps("streams-transform-flush.any.js", "streams-test-utils.js"), count: 6},
		{name: "streams_transform_general", source: withDeps("streams-transform-general.any.js", "streams-test-utils.js", "rs-utils.js"), count: 26},
		{name: "streams_transform_properties", source: readWPT(t, "streams-transform-properties.any.js"), count: 6},
		{name: "streams_writable_aborting", source: withDeps("streams-writable-aborting.any.js", "streams-test-utils.js", "streams-recording-streams.js"), count: 65},
		{name: "streams_writable_close", source: withDeps("streams-writable-close.any.js", "streams-test-utils.js", "streams-recording-streams.js"), count: 26},
		{name: "streams_writable_general", source: readWPT(t, "streams-writable-general.any.js"), count: 16, fails: map[string]int{
			"WritableStream's strategy.size should not be called as a method": 1,
		}},
		{name: "streams_writable_properties", source: readWPT(t, "streams-writable-properties.any.js"), count: 8},
		{name: "streams_writable_write", source: withDeps("streams-writable-write.any.js", "streams-test-utils.js", "streams-recording-streams.js"), count: 13},
		{name: "url_constructor", source: urlCases + wptURLCases, count: 896},
		{name: "url_searchparams", source: readWPT(t, "url-searchparams.any.js"), count: 4},
		{name: "url_searchparams_append", source: readWPT(t, "urlsearchparams-append.any.js"), count: 4},
		{name: "url_searchparams_delete", source: readWPT(t, "urlsearchparams-delete.any.js"), count: 8},
		{name: "url_searchparams_foreach", source: readWPT(t, "urlsearchparams-foreach.any.js"), count: 6},
		{name: "url_searchparams_has", source: readWPT(t, "urlsearchparams-has.any.js"), count: 4},
		{name: "url_searchparams_sort", source: readWPT(t, "urlsearchparams-sort.any.js"), count: 17},
		{name: "url_searchparams_stringifier", source: readWPT(t, "urlsearchparams-stringifier.any.js"), count: 14},
		{name: "url_searchparams_get", source: readWPT(t, "urlsearchparams-get.any.js"), count: 2},
		{name: "url_searchparams_getall", source: readWPT(t, "urlsearchparams-getall.any.js"), count: 2},
		{name: "url_searchparams_set", source: readWPT(t, "urlsearchparams-set.any.js"), count: 2},
		{name: "url_searchparams_size", source: readWPT(t, "urlsearchparams-size.any.js"), count: 4},
		{name: "url_statics_canparse", source: readWPT(t, "url-statics-canparse.any.js"), count: 8},
		{name: "url_statics_parse", source: readWPT(t, "url-statics-parse.any.js"), count: 8},
		{name: "url_tojson", source: readWPT(t, "url-tojson.any.js"), count: 1},
		{name: "url_setters_stripping", source: readWPT(t, "url-setters-stripping.any.js"), count: 260},
		{name: "abort_event", source: readWPT(t, "abort-event.any.js"), count: 16, fails: map[string]int{
			"the abort event should have the right properties": 1,
		}},
		// Locally authored contract suites for declared pbssr/runtime Web APIs.
		{name: "url_contract", source: readWPT(t, "url-contract.any.js"), count: 8},
		{name: "transform_streams_contract", source: readWPT(t, "transform-streams-contract.any.js"), count: 9},
		{name: "abort_contract", source: readWPT(t, "abort-contract.any.js"), count: 8},
	}

	const wantTotalExecuted = 1548
	const wantTotalPassed = 1546
	totalExecuted, totalPassed := 0, 0

	for _, suite := range suites {
		t.Run(suite.name, func(t *testing.T) {
			bundle := strings.Join([]string{harness, wptStart, suite.source, wptFinish}, "\n")
			r := newTestRuntime(t, bundle, func(cfg *runtime.Config) {
				cfg.Bundle = runtime.BundleBytes(suite.name+".js", []byte(bundle))
				// The 896-row URL matrix can exceed the 3s default under -race
				// scheduling contention; preserve the test's exact suite budget.
				cfg.RenderTimeout = -1
			})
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
