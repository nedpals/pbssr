// pbssr-check smoke-tests a trusted SSR bundle in Goja before deployment.
package main

import (
	"context"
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

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/email"
	"github.com/nedpals/pbssr/fetch"
	httpfixture "github.com/nedpals/pbssr/internal/fixture"
	"github.com/nedpals/pbssr/runtime"
)

type checkOptions struct {
	dir         string
	target      string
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

func loadFixtureHandler(path string) (http.Handler, func(*http.Request) bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("fixture: read %q: %w", path, err)
	}
	entries, err := httpfixture.DecodeJSON(data)
	if err != nil {
		return nil, nil, fmt.Errorf("fixture: %q: %w", path, err)
	}
	compiled := make(map[string]httpfixture.Response, len(entries))
	for _, entry := range entries {
		compiled[entry.Route] = entry.Response
	}

	lookup := func(r *http.Request) (httpfixture.Response, bool) {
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
		f.Write(w, r)
	}), allow, nil
}

type resolvedCheckTarget struct {
	bundlePath string
	globalName string
	ctxData    map[string]any
	manifest   *pbssr.BuildManifest
}

func parseTargetKind(raw string) (pbssr.ManifestKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case string(pbssr.ManifestKindSSR):
		return pbssr.ManifestKindSSR, nil
	case string(pbssr.ManifestKindEmail):
		return pbssr.ManifestKindEmail, nil
	case string(pbssr.ManifestKindLibrary):
		return pbssr.ManifestKindLibrary, nil
	default:
		return "", fmt.Errorf("manifest: invalid target %q (expected %q, %q, or %q)", raw, pbssr.ManifestKindSSR, pbssr.ManifestKindEmail, pbssr.ManifestKindLibrary)
	}
}

func detectTargetKind(dir string) (pbssr.ManifestKind, error) {
	files := os.DirFS(dir)
	for _, kind := range []pbssr.ManifestKind{pbssr.ManifestKindSSR, pbssr.ManifestKindEmail, pbssr.ManifestKindLibrary} {
		manifestPath, err := pbssr.ManifestPath(kind)
		if err != nil {
			return "", err
		}
		if _, err := fs.Stat(files, manifestPath); err == nil {
			return kind, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("manifest: %w", err)
		}
	}
	return "", fmt.Errorf("manifest: no target manifest found (checked %q, %q, and %q)", pbssr.SSRManifestPath, pbssr.EmailManifestPath, pbssr.LibraryManifestPath)
}

func inferBundleManifestRoot(bundlePath string) (root string, kind pbssr.ManifestKind, ok bool) {
	dir := filepath.Dir(bundlePath)
	base := filepath.Base(dir)
	switch base {
	case string(pbssr.ManifestKindSSR):
		kind = pbssr.ManifestKindSSR
	case string(pbssr.ManifestKindEmail):
		kind = pbssr.ManifestKindEmail
	case string(pbssr.ManifestKindLibrary):
		kind = pbssr.ManifestKindLibrary
	default:
		return "", "", false
	}
	serverDir := filepath.Dir(dir)
	if filepath.Base(serverDir) != "server" {
		return "", "", false
	}
	root = filepath.Dir(serverDir)
	if info, err := os.Stat(filepath.Join(dir, "pbssr-manifest.json")); err != nil || !info.Mode().IsRegular() {
		return "", "", false
	}
	return root, kind, true
}

func resolveBundleAndContext(opts checkOptions) (resolvedCheckTarget, error) {
	res := resolvedCheckTarget{
		ctxData: map[string]any{},
	}
	var templatePath string
	templateRequired := opts.template != ""
	requestedKind, err := parseTargetKind(opts.target)
	if err != nil {
		return resolvedCheckTarget{}, err
	}

	if opts.dir != "" {
		kind := requestedKind
		if kind == "" {
			detected, detectErr := detectTargetKind(opts.dir)
			if detectErr != nil {
				return resolvedCheckTarget{}, detectErr
			}
			kind = detected
		}
		manifest, mErr := pbssr.LoadTargetManifest(os.DirFS(opts.dir), kind)
		if mErr != nil {
			return resolvedCheckTarget{}, fmt.Errorf("manifest: %w", mErr)
		}
		if manifest.ClientDir != "" {
			clientPath := filepath.Join(opts.dir, filepath.FromSlash(manifest.ClientDir))
			info, statErr := os.Stat(clientPath)
			if statErr != nil {
				return resolvedCheckTarget{}, fmt.Errorf("manifest: clientDir %q: %w", manifest.ClientDir, statErr)
			}
			if !info.IsDir() {
				return resolvedCheckTarget{}, fmt.Errorf("manifest: clientDir %q is not a directory", manifest.ClientDir)
			}
		}
		res.manifest = manifest
		res.bundlePath = filepath.Join(opts.dir, filepath.FromSlash(manifest.EffectiveEntry()))
		res.globalName = manifest.EffectiveGlobal()
		if manifest.EffectiveKind() == pbssr.ManifestKindSSR {
			templatePath = filepath.Join(opts.dir, filepath.FromSlash(manifest.EffectiveTemplate()))
			templateRequired = true
		}
	} else {
		res.bundlePath = opts.bundle
		if res.bundlePath == "" {
			res.bundlePath = filepath.Join("dist", "server", "ssr", "entry-server.cjs")
		}
		if root, inferredKind, ok := inferBundleManifestRoot(res.bundlePath); ok && (requestedKind == "" || requestedKind == inferredKind) {
			if manifest, mErr := pbssr.LoadTargetManifest(os.DirFS(root), inferredKind); mErr == nil {
				res.manifest = manifest
				res.globalName = manifest.EffectiveGlobal()
				if manifest.EffectiveKind() == pbssr.ManifestKindSSR {
					templatePath = filepath.Join(root, filepath.FromSlash(manifest.EffectiveTemplate()))
				}
			} else if !errors.Is(mErr, fs.ErrNotExist) {
				return resolvedCheckTarget{}, fmt.Errorf("manifest: %w", mErr)
			}
		} else if requestedKind != "" {
			root := filepath.Dir(filepath.Dir(filepath.Dir(res.bundlePath)))
			if manifest, mErr := pbssr.LoadTargetManifest(os.DirFS(root), requestedKind); mErr == nil {
				res.manifest = manifest
				res.globalName = manifest.EffectiveGlobal()
				if manifest.EffectiveKind() == pbssr.ManifestKindSSR {
					templatePath = filepath.Join(root, filepath.FromSlash(manifest.EffectiveTemplate()))
				}
			} else if !errors.Is(mErr, fs.ErrNotExist) {
				return resolvedCheckTarget{}, fmt.Errorf("manifest: %w", mErr)
			}
		}
	}

	if opts.bundle != "" {
		res.bundlePath = opts.bundle
	}
	if opts.template != "" {
		templatePath = opts.template
	}

	if templatePath != "" {
		tplBytes, rErr := os.ReadFile(templatePath)
		if rErr != nil {
			if templateRequired || !errors.Is(rErr, fs.ErrNotExist) {
				return resolvedCheckTarget{}, fmt.Errorf("bundle: read template %q: %w", templatePath, rErr)
			}
		} else {
			res.ctxData["template"] = string(tplBytes)
		}
	}
	return res, nil
}

func offlineCapabilities(report pbssr.CapabilityReport) pbssr.CapabilityReport {
	caps := make([]pbssr.Capability, len(report.Capabilities))
	for i, c := range report.Capabilities {
		if c.ID == "web.fetch" || strings.HasPrefix(c.ID, "web.fetch.") {
			c.Status = pbssr.CapabilityUnsupported
			c.Notes = "Web Fetch API is not installed in offline email/library runtimes"
		}
		caps[i] = c
	}
	return pbssr.CapabilityReport{Capabilities: caps}
}

func formatJSStackFrames(stack string) string {
	const maxFrames = 16
	lines := strings.Split(strings.ReplaceAll(stack, "\r\n", "\n"), "\n")
	var frames []string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(frames) == 0 && !strings.HasPrefix(line, "at ") {
			continue
		}
		if len(frames) == maxFrames {
			frames = append(frames, "  ...")
			break
		}
		frames = append(frames, "  "+line)
	}
	return strings.Join(frames, "\n")
}

func mentionsUndefinedGlobal(message, name string) bool {
	needle := name + " is not defined"
	searchFrom := 0
	for {
		index := strings.Index(message[searchFrom:], needle)
		if index == -1 {
			return false
		}
		absolute := searchFrom + index
		if absolute == 0 {
			return true
		}
		switch message[absolute-1] {
		case ' ', ':', '(', '"', '\'', '[', '\n':
			return true
		}
		searchFrom = absolute + len(needle)
	}
}

func runtimeHint(err error) string {
	if err == nil {
		return ""
	}
	const clientStubHint = "PBSSR_CLIENT_STUB_CALLED: a client-only stubbed dependency executed during SSR; gate it behind a client lifecycle (useEffect/onMount) or replace the stub with a server-compatible implementation"
	const nodeStreamHint = "PBSSR_NODE_STREAM_UNSUPPORTED: a stubbed node:stream API executed during SSR; gate it behind a client lifecycle, replace it with Web Streams, or alias node:stream to readable-stream via ssr.polyfills"

	var jsErr *runtime.JSError
	if errors.As(err, &jsErr) {
		switch jsErr.Code {
		case "PBSSR_CLIENT_STUB_CALLED":
			return clientStubHint
		case "PBSSR_NODE_STREAM_UNSUPPORTED":
			return nodeStreamHint
		}
	}

	message := err.Error()
	if strings.Contains(message, "PBSSR_CLIENT_STUB_CALLED") || strings.Contains(message, "client-only stub") {
		return clientStubHint
	}
	if strings.Contains(message, "PBSSR_NODE_STREAM_UNSUPPORTED") {
		return nodeStreamHint
	}
	for _, name := range []string{"window", "document", "localStorage", "navigator", "HTMLElement", "Element", "MutationObserver"} {
		if mentionsUndefinedGlobal(message, name) {
			return fmt.Sprintf("browser-only global %q is unavailable in Goja; move browser-only code into useEffect or a client mount, or stub the dependency with clientOnlyPackages/clientStubs", name)
		}
	}
	for _, name := range []string{"Buffer", "process", "__dirname", "__filename", "require"} {
		if mentionsUndefinedGlobal(message, name) {
			if name == "Buffer" || name == "process" {
				return fmt.Sprintf("Node-only global %q is unavailable in Goja; use pbssr/nodejs for Buffer/process support or move Node/OS work to your Go host", name)
			}
			return fmt.Sprintf("Node-only global %q is unavailable in Goja; move Node/OS work to your Go host (pbssr/nodejs covers Buffer/process)", name)
		}
	}
	if strings.Contains(message, "not allowed during SSR") ||
		strings.Contains(message, "network requests are disabled") ||
		strings.Contains(message, "outbound request is not allowed") {
		return "fetch() was denied by the Go host policy; configure fetch.AllowRoutes / fetch.Config.AllowFetch (or pass -fixture to pbssr-check for in-process subrequests)"
	}
	return ""
}

func formatStageError(stage string, err error) error {
	var jsErr *runtime.JSError
	frames := ""
	if errors.As(err, &jsErr) {
		frames = formatJSStackFrames(jsErr.Stack)
	}
	hint := runtimeHint(err)
	switch {
	case frames != "" && hint != "":
		return fmt.Errorf("%s: %w\n%s\nhint: %s", stage, err, frames, hint)
	case frames != "":
		return fmt.Errorf("%s: %w\n%s", stage, err, frames)
	case hint != "":
		return fmt.Errorf("%s: %w\nhint: %s", stage, err, hint)
	default:
		return fmt.Errorf("%s: %w", stage, err)
	}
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
		return 0, 0, 0, formatStageError("render", err)
	}
	defer response.Body.Close()
	if response.StatusCode != wantStatus {
		return 0, 0, 0, fmt.Errorf("status: unexpected HTTP status %d (wanted %d)", response.StatusCode, wantStatus)
	}
	return response.StatusCode, response.ContentLength, elapsed, nil
}

func check(ctx context.Context, opts checkOptions) error {
	target, err := resolveBundleAndContext(opts)
	if err != nil {
		return err
	}

	var targetKind pbssr.ManifestKind
	if target.manifest != nil {
		targetKind = target.manifest.EffectiveKind()
	}
	isLibrary := targetKind == pbssr.ManifestKindLibrary
	isEmail := targetKind == pbssr.ManifestKindEmail
	isRenderableSSR := !isLibrary && !isEmail
	if !isRenderableSSR && (len(opts.requestURLs) > 0 || opts.requestURL != "") {
		manifestPath, _ := pbssr.ManifestPath(targetKind)
		return fmt.Errorf("manifest: build manifest %q has kind %q (HTTP URL rendering is only supported for %q bundles; omit -url or pass -compile-only)", manifestPath, targetKind, pbssr.ManifestKindSSR)
	}

	var urls []*url.URL
	if isRenderableSSR {
		urls, err = resolveRequestURLs(opts)
		if err != nil {
			return err
		}
	}

	var fixtureHandler http.Handler
	var allowFixture func(*http.Request) bool
	if opts.fixture != "" {
		fixtureHandler, allowFixture, err = loadFixtureHandler(opts.fixture)
		if err != nil {
			return err
		}
	}

	logger := func(level string, args ...any) {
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
	}
	rcfg := pbssr.Config{
		Runtime: runtime.Config{
			Bundle:        runtime.BundleFile(target.bundlePath),
			GlobalName:    target.globalName,
			MaxConcurrent: 1,
			Execution:     runtime.Fresh(),
			Logger:        logger,
		},
		Fetch: fetch.Config{
			Handler:              fixtureHandler,
			AllowFetch:           allowFixture,
			DisableOutboundFetch: true,
		},
	}

	renderer := pbssr.New(rcfg)
	defer renderer.Close()

	if target.manifest != nil && len(target.manifest.Requires) > 0 {
		caps := renderer.Capabilities()
		if isEmail || isLibrary {
			caps = offlineCapabilities(caps)
		}
		capResult := caps.CheckRequires(target.manifest.Requires)
		if opts.errOutput != nil {
			for _, partial := range capResult.Partial {
				fmt.Fprintf(opts.errOutput, "[capability.partial] %s: %s\n", partial.ID, partial.Notes)
			}
		}
		if err := capResult.Err(); err != nil {
			return fmt.Errorf("manifest: %w", err)
		}
	}

	missingDefaultHint := func(err error) error {
		if opts.dir == "" && opts.bundle == "" && (errors.Is(err, runtime.ErrBundleNotFound) || errors.Is(err, fs.ErrNotExist)) {
			return fmt.Errorf("%w\nhint: pass -dir ./web/dist (build directory containing server/<target>/pbssr-manifest.json) or -bundle <file>; run with -h for examples", formatStageError("bundle", err))
		}
		return formatStageError("bundle", err)
	}

	if isEmail {
		emailRenderer := email.New(email.Config{Runtime: rcfg.Runtime})
		defer emailRenderer.Close()

		validationStart := time.Now()
		if err := emailRenderer.Validate(ctx); err != nil {
			return missingDefaultHint(err)
		}
		validationElapsed := time.Since(validationStart)
		fmt.Fprintf(opts.output, "PASS: Goja compiled and initialized email bundle (%.1fms)\n", float64(validationElapsed.Microseconds())/1000.0)
		return nil
	}

	if isLibrary {
		libRT := runtime.New(rcfg.Runtime)
		defer libRT.Close()

		validationStart := time.Now()
		if err := libRT.Validate(ctx); err != nil {
			return missingDefaultHint(err)
		}
		validationElapsed := time.Since(validationStart)
		fmt.Fprintf(opts.output, "PASS: Goja compiled and initialized library bundle (%.1fms)\n", float64(validationElapsed.Microseconds())/1000.0)
		return nil
	}

	validationStart := time.Now()
	if err := renderer.Validate(ctx); err != nil {
		return missingDefaultHint(err)
	}
	validationElapsed := time.Since(validationStart)

	if opts.compileOnly {
		fmt.Fprintf(opts.output, "PASS: Goja compiled and initialized bundle (%.1fms)\n", float64(validationElapsed.Microseconds())/1000.0)
		return nil
	}

	multi := len(urls) > 1
	for _, parsed := range urls {
		statusCode, contentLen, elapsed, err := checkURL(ctx, renderer, parsed, target.ctxData, opts.wantStatus)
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

func writeUsage(w io.Writer, printDefaults func()) {
	fmt.Fprintln(w, "pbssr-check smoke-tests compiled SSR, email, or library bundles in real Goja.")
	fmt.Fprintln(w, "It runs with core PBSSR Web APIs and denies outbound fetch(); use go test with")
	fmt.Fprintln(w, "pbssrtest/fetchtest when testing pbssr/nodejs, pbssr/asynccontext, or custom Go modules.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Examples:")
	fmt.Fprintln(w, "  pbssr-check -dir ./web/dist -compile-only")
	fmt.Fprintln(w, "  pbssr-check -dir ./web/dist -url https://example.com/ -fixture ./fixtures.json")
	fmt.Fprintln(w, "  pbssr-check -dir ./web/dist -target email")
	fmt.Fprintln(w, "  pbssr-check -dir ./dist -target library")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Flags:")
	printDefaults()
}

func main() {
	dir := flag.String("dir", "", "build directory containing server/<target>/pbssr-manifest.json")
	target := flag.String("target", "", "target manifest to inspect: ssr, email, or library (defaults to auto-detect; prefers ssr)")
	bundle := flag.String("bundle", "", "trusted bundle to execute (defaults to manifest entry or dist/server/ssr/entry-server.cjs)")
	template := flag.String("template", "", "HTML template file to pass as context.template")
	fixture := flag.String("fixture", "", "JSON file mapping URL paths to fixture responses for in-process GET/HEAD fetch()")
	var requestURLs urlListFlag
	flag.Var(&requestURLs, "url", "GET URL to render in Goja (repeatable or comma-separated; defaults to http://127.0.0.1/; pair with -fixture when the route calls fetch())")
	compileOnly := flag.Bool("compile-only", false, "validate manifest and callable SSR entry in Goja without rendering a URL")
	status := flag.Int("status", 200, "expected HTTP status code for all -url checks")
	timeout := flag.Duration("timeout", 3*time.Second, "maximum total check duration")
	flag.Usage = func() {
		writeUsage(flag.CommandLine.Output(), flag.PrintDefaults)
	}
	flag.Parse()
	if *timeout <= 0 {
		fmt.Fprintln(os.Stderr, "timeout must be positive")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	err := check(ctx, checkOptions{
		dir:         *dir,
		target:      *target,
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
