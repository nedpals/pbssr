// pbssr-check smoke-tests a trusted SSR bundle in Goja before deployment.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

type checkOptions struct {
	dir         string
	bundle      string
	template    string
	fixture     string
	requestURL  string
	requestURLs []string
	compileOnly bool
	wantStatus  int
	output      io.Writer
	errOutput   io.Writer
}

type urlListFlag []string

func (u *urlListFlag) String() string {
	return strings.Join(*u, ",")
}

func (u *urlListFlag) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*u = append(*u, trimmed)
		}
	}
	return nil
}

func resolveRequestURLs(opts checkOptions) ([]*url.URL, error) {
	if opts.compileOnly {
		return nil, nil
	}
	var raw []string
	for _, entry := range opts.requestURLs {
		for _, part := range strings.Split(entry, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				raw = append(raw, trimmed)
			}
		}
	}
	if len(raw) == 0 && opts.requestURL != "" {
		for _, part := range strings.Split(opts.requestURL, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				raw = append(raw, trimmed)
			}
		}
	}
	if len(raw) == 0 {
		raw = []string{"http://127.0.0.1/"}
	}

	parsedURLs := make([]*url.URL, 0, len(raw))
	for _, r := range raw {
		parsed, err := url.Parse(r)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
			return nil, fmt.Errorf("url must be an absolute HTTP or HTTPS URL without credentials")
		}
		parsedURLs = append(parsedURLs, parsed)
	}
	return parsedURLs, nil
}

type fixtureEntry struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
}

func loadFixtureHandler(path string) (http.Handler, func(*http.Request) bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("fixture: read %q: %w", path, err)
	}
	var raw map[string]fixtureEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, nil, fmt.Errorf("fixture: decode %q: %w", path, err)
	}

	type compiledFixture struct {
		status  int
		headers http.Header
		body    []byte
	}
	compiled := make(map[string]compiledFixture, len(raw))
	for route, entry := range raw {
		status := entry.Status
		if status == 0 {
			status = http.StatusOK
		}
		hdr := make(http.Header, len(entry.Headers))
		for k, v := range entry.Headers {
			hdr.Set(k, v)
		}

		var bodyBytes []byte
		trimmed := bytes.TrimSpace(entry.Body)
		if len(trimmed) > 0 {
			if trimmed[0] == '"' {
				var str string
				if err := json.Unmarshal(trimmed, &str); err != nil {
					return nil, nil, fmt.Errorf("fixture: decode string body for %q: %w", route, err)
				}
				bodyBytes = []byte(str)
			} else {
				bodyBytes = trimmed
				if hdr.Get("Content-Type") == "" {
					hdr.Set("Content-Type", "application/json")
				}
			}
		}

		compiled[route] = compiledFixture{
			status:  status,
			headers: hdr,
			body:    bodyBytes,
		}
	}

	lookup := func(r *http.Request) (compiledFixture, bool) {
		f, ok := compiled[r.URL.RequestURI()]
		if !ok {
			f, ok = compiled[r.URL.Path]
		}
		return f, ok
	}
	allow := func(r *http.Request) bool {
		_, ok := lookup(r)
		return ok && (r.Method == http.MethodGet || r.Method == http.MethodHead)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := lookup(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		for k, vals := range f.headers {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(f.status)
		if r.Method != http.MethodHead && len(f.body) > 0 {
			_, _ = w.Write(f.body)
		}
	}), allow, nil
}

func resolveBundleAndContext(opts checkOptions) (bundlePath, globalName string, ctxData map[string]any, err error) {
	ctxData = map[string]any{}
	var templatePath string
	templateRequired := opts.template != ""

	if opts.dir != "" {
		fsys := os.DirFS(opts.dir)
		manifest, mErr := pbssr.LoadBuildManifest(fsys)
		if mErr != nil && !errors.Is(mErr, fs.ErrNotExist) {
			return "", "", nil, fmt.Errorf("manifest: %w", mErr)
		}
		if manifest != nil {
			if manifest.ClientDir != "" && manifest.ClientDir != "." {
				clientPath := filepath.Join(opts.dir, filepath.FromSlash(manifest.ClientDir))
				info, statErr := os.Stat(clientPath)
				if statErr != nil {
					return "", "", nil, fmt.Errorf("manifest: clientDir %q: %w", manifest.ClientDir, statErr)
				}
				if !info.IsDir() {
					return "", "", nil, fmt.Errorf("manifest: clientDir %q is not a directory", manifest.ClientDir)
				}
			}
			bundlePath = filepath.Join(opts.dir, filepath.FromSlash(manifest.Entry))
			globalName = manifest.GlobalName
			templatePath = filepath.Join(opts.dir, filepath.FromSlash(manifest.Template))
			templateRequired = true
		} else {
			bundlePath = filepath.Join(opts.dir, "server", "entry-server.cjs")
			if _, sErr := os.Stat(filepath.Join(opts.dir, "client", "index.html")); sErr == nil {
				templatePath = filepath.Join(opts.dir, "client", "index.html")
			} else {
				templatePath = filepath.Join(opts.dir, "index.html")
			}
		}
	} else {
		bundlePath = opts.bundle
		if bundlePath == "" {
			bundlePath = filepath.Join("dist", "server", "entry-server.cjs")
		}
		bundleDir := filepath.Dir(bundlePath)
		parentDir := filepath.Dir(bundleDir)
		if manifest, mErr := pbssr.LoadBuildManifest(os.DirFS(parentDir)); mErr == nil {
			globalName = manifest.GlobalName
			templatePath = filepath.Join(parentDir, filepath.FromSlash(manifest.Template))
		} else if !errors.Is(mErr, fs.ErrNotExist) {
			return "", "", nil, fmt.Errorf("manifest: %w", mErr)
		} else if _, sErr := os.Stat(filepath.Join(bundleDir, "index.html")); sErr == nil {
			templatePath = filepath.Join(bundleDir, "index.html")
		} else if _, sErr := os.Stat(filepath.Join(parentDir, "client", "index.html")); sErr == nil {
			templatePath = filepath.Join(parentDir, "client", "index.html")
		} else if _, sErr := os.Stat(filepath.Join(parentDir, "index.html")); sErr == nil {
			templatePath = filepath.Join(parentDir, "index.html")
		}
	}

	if opts.bundle != "" {
		bundlePath = opts.bundle
	}
	if opts.template != "" {
		templatePath = opts.template
	}

	if templatePath != "" {
		tplBytes, rErr := os.ReadFile(templatePath)
		if rErr != nil {
			if templateRequired || !errors.Is(rErr, fs.ErrNotExist) {
				return "", "", nil, fmt.Errorf("bundle: read template %q: %w", templatePath, rErr)
			}
		} else {
			ctxData["template"] = string(tplBytes)
		}
	}
	return bundlePath, globalName, ctxData, nil
}

func checkURL(ctx context.Context, renderer *pbssr.Renderer, parsed *url.URL, ctxData map[string]any, wantStatus int) (int, int64, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("render: %w", err)
	}

	start := time.Now()
	response, err := renderer.Fetch(req, pbssr.FetchOptions{
		Origin:  parsed.Scheme + "://" + parsed.Host,
		Context: ctxData,
	})
	elapsed := time.Since(start)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("render: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != wantStatus {
		return 0, 0, 0, fmt.Errorf("status: unexpected HTTP status %d (wanted %d)", response.StatusCode, wantStatus)
	}
	return response.StatusCode, response.ContentLength, elapsed, nil
}

func check(ctx context.Context, opts checkOptions) error {
	urls, err := resolveRequestURLs(opts)
	if err != nil {
		return err
	}
	bundlePath, globalName, ctxData, err := resolveBundleAndContext(opts)
	if err != nil {
		return err
	}

	var fixtureHandler http.Handler
	var allowFixture func(*http.Request) bool
	if opts.fixture != "" {
		fixtureHandler, allowFixture, err = loadFixtureHandler(opts.fixture)
		if err != nil {
			return err
		}
	}

	rcfg := pbssr.Config{
		Runtime: runtime.Config{
			Bundle:        runtime.BundleFile(bundlePath),
			GlobalName:    globalName,
			MaxConcurrent: 1,
			PoolSize:      1,
		},
		MaxResponseBodyBytes: 1 << 20,
		Fetch: fetch.Config{
			MaxFetchCount:        4,
			Handler:              fixtureHandler,
			AllowFetch:           allowFixture,
			DisableOutboundFetch: fixtureHandler != nil,
		},
		Logger: func(level string, args ...any) {
			if opts.errOutput == nil {
				return
			}
			if level != "error" && level != "warn" {
				return
			}
			parts := make([]string, 0, len(args))
			for _, arg := range args {
				parts = append(parts, fmt.Sprint(arg))
			}
			fmt.Fprintf(opts.errOutput, "[console.%s] %s\n", level, strings.Join(parts, " "))
		},
	}

	renderer := pbssr.New(rcfg)
	defer renderer.Close()

	validationStart := time.Now()
	if err := renderer.Validate(ctx); err != nil {
		return fmt.Errorf("bundle: %w", err)
	}
	validationElapsed := time.Since(validationStart)

	if opts.compileOnly {
		fmt.Fprintf(opts.output, "PASS: Goja compiled and initialized bundle (%.1fms)\n", float64(validationElapsed.Microseconds())/1000.0)
		return nil
	}

	multi := len(urls) > 1
	for _, parsed := range urls {
		statusCode, contentLen, elapsed, err := checkURL(ctx, renderer, parsed, ctxData, opts.wantStatus)
		if err != nil {
			if multi {
				return fmt.Errorf("%s: %w", parsed.RequestURI(), err)
			}
			return err
		}
		if multi {
			fmt.Fprintf(opts.output, "PASS: %s -> Goja rendered HTTP %d (%d bytes, %.1fms)\n", parsed.RequestURI(), statusCode, contentLen, float64(elapsed.Microseconds())/1000.0)
		} else {
			fmt.Fprintf(opts.output, "PASS: Goja rendered HTTP %d (%d bytes, %.1fms)\n", statusCode, contentLen, float64(elapsed.Microseconds())/1000.0)
		}
	}
	return nil
}

func main() {
	dir := flag.String("dir", "", "build directory containing server/pbssr-manifest.json")
	bundle := flag.String("bundle", "", "trusted bundle to execute (defaults to manifest entry or dist/server/entry-server.cjs)")
	template := flag.String("template", "", "HTML template file to pass as context.template")
	fixture := flag.String("fixture", "", "JSON file mapping URL paths to fixture responses for in-process fetch()")
	var requestURLs urlListFlag
	flag.Var(&requestURLs, "url", "GET URL for a route that does not need backend subrequests (repeatable or comma-separated; defaults to http://127.0.0.1/)")
	compileOnly := flag.Bool("compile-only", false, "validate manifest and callable SSR entry in Goja without rendering a URL")
	status := flag.Int("status", 200, "expected response status")
	timeout := flag.Duration("timeout", 3*time.Second, "maximum render duration")
	flag.Parse()
	if *timeout <= 0 {
		fmt.Fprintln(os.Stderr, "timeout must be positive")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	err := check(ctx, checkOptions{
		dir:         *dir,
		bundle:      *bundle,
		template:    *template,
		fixture:     *fixture,
		requestURLs: requestURLs,
		compileOnly: *compileOnly,
		wantStatus:  *status,
		output:      os.Stdout,
		errOutput:   os.Stderr,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}
