package prerender

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
)

const (
	ownershipMarker        = ".pbssr-prerender"
	ownershipMarkerContent = "pbssr-prerender-v1\n"
	copyBufferSize         = 32 << 10
)

// GenerateOptions configures streaming static site generation via [Generate].
type GenerateOptions struct {
	// BaseURL is an absolute HTTP or HTTPS URL including the site's mount path
	// (for example, "https://example.com/" or "https://example.com/pbssr/").
	// Query strings, fragments, userinfo, and opaque URLs are rejected.
	BaseURL string
	// Routes lists canonical site-relative, slash-terminated directory routes
	// to render (for example, "/" or "/about/"). Duplicates, private paths, and
	// collisions with static files are rejected.
	Routes []string
	// Options optionally builds per-request FetchOptions, matching
	// pbssr.SiteConfig.Options. Returned options and the passed request clone
	// must not introduce credentials, change the request method or URL, set a
	// different origin, or attach unsafe response headers.
	Options func(*http.Request) (pbssr.FetchOptions, error)
}

// Options configures a static prerender export via [Export].
type Options struct {
	// BaseURL is an absolute HTTP or HTTPS URL including the site's mount path
	// (for example, "https://example.com/" or "https://example.com/pbssr/").
	// Query strings, fragments, userinfo, and opaque URLs are rejected.
	BaseURL string
	// Routes lists canonical site-relative, slash-terminated directory routes
	// to render (for example, "/" or "/about/"). Duplicates, private paths, and
	// collisions with static files are rejected.
	Routes []string
	// Destination is the output directory path to publish into. Its parent
	// directory must already exist so staging happens on the same filesystem.
	Destination string
	// Options optionally builds per-request FetchOptions, matching
	// pbssr.SiteConfig.Options. Returned options and the passed request clone
	// must not introduce credentials, change the request method or URL, set a
	// different origin, or attach unsafe response headers.
	Options func(*http.Request) (pbssr.FetchOptions, error)
}

type parsedBaseURL struct {
	origin string // normalized scheme://host without trailing slash
	mount  string // "" for root, otherwise "/prefix" without trailing slash
}

type routeSpec struct {
	route     string // canonical slash-terminated site-relative path, e.g. "/about/"
	fullURL   string // absolute URL including mount path
	outputRel string // slash-separated relative output path, e.g. "about/index.html"
}

type generationPlan struct {
	base       parsedBaseURL
	routes     []routeSpec
	staticRels []string
	staticDirs []string
}

type ctxReader struct {
	ctx context.Context
	src io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

// Generate validates opts against site, renders opts.Routes, and streams each
// generated HTML page and safe public regular file from site.StaticFS() to emit
// without creating or modifying output filesystem paths.
//
// Generate preflights inputs, mount matching, route rules, and path collisions
// before invoking emit. It calls emit synchronously one file at a time with a
// canonical slash-separated relative name (for example, "index.html",
// "about/index.html", or "assets/app.js"), first in opts.Routes order and then
// in lexical static-asset order. It adds no publication metadata (such as
// ".pbssr-prerender") and treats any such name present in the caller's source
// as ordinary input.
//
// The body reader passed to emit is borrowed and must be consumed before emit
// returns. Generate buffers one rendered page at a time and streams public
// assets. The reader checks ctx before each read. Generate invokes no further
// callbacks after cancellation or a callback error. Errors include the
// affected route or entry and preserve [errors.Is]. The caller owns any
// partial result after an error.
func Generate(ctx context.Context, site *pbssr.Site, opts GenerateOptions, emit func(name string, body io.Reader) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if emit == nil {
		return errors.New("prerender: emit callback must not be nil")
	}
	plan, err := prepareGeneration(ctx, site, opts)
	if err != nil {
		return err
	}
	return emitEntries(ctx, site, plan, opts.Options, emit)
}

// Export renders opts.Routes from site into a staging directory on the same
// filesystem as opts.Destination, copies safe public regular files from
// site.StaticFS(), and publishes the completed export. See the package
// documentation for site requirements, destination ownership, and concurrency
// semantics.
func Export(ctx context.Context, site *pbssr.Site, opts Options) (retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	plan, err := prepareGeneration(ctx, site, GenerateOptions{
		BaseURL: opts.BaseURL,
		Routes:  opts.Routes,
		Options: opts.Options,
	})
	if err != nil {
		return err
	}

	dest, err := preflightDirectory(site, opts.Destination, plan)
	if err != nil {
		return err
	}

	stageDir, err := os.MkdirTemp(dest.parent, ".pbssr-prerender-stage-*")
	if err != nil {
		return fmt.Errorf("prerender: create staging directory: %w", err)
	}
	removeStage := true
	defer func() {
		if removeStage {
			if rmErr := os.RemoveAll(stageDir); rmErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("prerender: remove staging directory %q: %w", stageDir, rmErr))
			}
		}
	}()

	err = emitEntries(ctx, site, plan, opts.Options, func(name string, body io.Reader) error {
		local, err := localizePath(name)
		if err != nil {
			return err
		}
		return writeStreamToStage(ctx, filepath.Join(stageDir, local), body, 0o644)
	})
	if err != nil {
		return err
	}

	if err := writeMarkerFile(stageDir); err != nil {
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	// MkdirTemp creates directories with 0o700; make the published root readable
	// and traversable by other users serving the static output.
	if err := os.Chmod(stageDir, 0o755); err != nil {
		return fmt.Errorf("prerender: chmod staging directory: %w", err)
	}

	swapped, err := publishStage(ctx, dest, stageDir)
	if swapped {
		removeStage = false
	}
	return err
}

func prepareGeneration(ctx context.Context, site *pbssr.Site, opts GenerateOptions) (generationPlan, error) {
	if site == nil {
		return generationPlan{}, errors.New("prerender: site must not be nil")
	}
	if site.Cache() != nil {
		return generationPlan{}, errors.New("prerender: site must be configured with caching disabled")
	}

	base, err := parseBaseURL(opts.BaseURL)
	if err != nil {
		return generationPlan{}, err
	}
	if err := verifySiteMount(site, base); err != nil {
		return generationPlan{}, err
	}

	routes, plannedFiles, plannedDirs, err := validateRoutes(site, base, opts.Routes)
	if err != nil {
		return generationPlan{}, err
	}

	staticRels, staticDirs, err := collectStaticEntries(ctx, site, plannedFiles, plannedDirs)
	if err != nil {
		return generationPlan{}, err
	}

	return generationPlan{
		base:       base,
		routes:     routes,
		staticRels: staticRels,
		staticDirs: staticDirs,
	}, nil
}

func preflightDirectory(site *pbssr.Site, destination string, plan generationPlan) (destPaths, error) {
	dest, err := validateDestination(destination, site.StaticFS())
	if err != nil {
		return destPaths{}, err
	}
	for _, r := range plan.routes {
		if r.outputRel != "index.html" && isReservedRootPath(r.outputRel) {
			return destPaths{}, fmt.Errorf("prerender: route %q collides with reserved ownership marker %q", r.route, ownershipMarker)
		}
		if _, err := localizePath(r.outputRel); err != nil {
			return destPaths{}, fmt.Errorf("prerender: route %q produces invalid output path %q: %w", r.route, r.outputRel, err)
		}
	}
	for _, dir := range plan.staticDirs {
		if isReservedRootPath(dir) {
			return destPaths{}, fmt.Errorf("prerender: static directory %q collides with reserved ownership marker %q", dir, ownershipMarker)
		}
	}
	for _, rel := range plan.staticRels {
		if isReservedRootPath(rel) {
			return destPaths{}, fmt.Errorf("prerender: static asset %q collides with reserved ownership marker %q", rel, ownershipMarker)
		}
		if _, err := localizePath(rel); err != nil {
			return destPaths{}, fmt.Errorf("prerender: invalid static asset path %q: %w", rel, err)
		}
	}
	return dest, nil
}

func emitEntries(
	ctx context.Context,
	site *pbssr.Site,
	plan generationPlan,
	optionsFn func(*http.Request) (pbssr.FetchOptions, error),
	emit func(name string, body io.Reader) error,
) error {
	for _, r := range plan.routes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := renderRoute(ctx, site, plan.base, optionsFn, r, emit); err != nil {
			return err
		}
	}
	return emitStaticEntries(ctx, site.StaticFS(), plan.staticRels, emit)
}

func emitEntry(ctx context.Context, name string, src io.Reader, emit func(string, io.Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := emit(name, ctxReader{ctx: ctx, src: src}); err != nil {
		return err
	}
	return ctx.Err()
}

func parseBaseURL(raw string) (parsedBaseURL, error) {
	if raw == "" {
		return parsedBaseURL{}, errors.New("prerender: BaseURL must not be empty")
	}
	if strings.ContainsAny(raw, "\\\x00") {
		return parsedBaseURL{}, fmt.Errorf("prerender: invalid BaseURL %q", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return parsedBaseURL{}, fmt.Errorf("prerender: invalid BaseURL %q: %w", raw, err)
	}
	if u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.Contains(raw, "#") {
		return parsedBaseURL{}, fmt.Errorf("prerender: BaseURL %q must be an absolute HTTP(S) URL without userinfo, query, or fragment", raw)
	}
	if u.Scheme == "" || u.Host == "" {
		return parsedBaseURL{}, fmt.Errorf("prerender: BaseURL %q must be an absolute HTTP(S) URL", raw)
	}
	originURL, err := fetch.ParseOrigin(u.Scheme + "://" + u.Host)
	if err != nil {
		return parsedBaseURL{}, fmt.Errorf("prerender: BaseURL %q: %w", raw, err)
	}
	if u.RawPath != "" && u.RawPath != u.Path {
		return parsedBaseURL{}, fmt.Errorf("prerender: BaseURL %q must not contain escaped path segments", raw)
	}
	mountPath := u.Path
	if mountPath == "" {
		mountPath = "/"
	}
	if strings.Contains(mountPath, "//") || strings.Contains(mountPath, "%") || hasControlOrSpace(mountPath) {
		return parsedBaseURL{}, fmt.Errorf("prerender: invalid mount path in BaseURL %q", raw)
	}
	mount, err := pbssr.NormalizeMountPath(mountPath)
	if err != nil {
		return parsedBaseURL{}, fmt.Errorf("prerender: BaseURL %q: %w", raw, err)
	}
	return parsedBaseURL{
		origin: originURL.Scheme + "://" + originURL.Host,
		mount:  mount,
	}, nil
}

func verifySiteMount(site *pbssr.Site, base parsedBaseURL) error {
	probeURL := base.origin + base.mount + "/"
	req, err := http.NewRequest(http.MethodGet, probeURL, nil)
	if err != nil {
		return fmt.Errorf("prerender: invalid mount probe URL %q: %w", probeURL, err)
	}
	clean, ok := site.SitePath(req)
	if !ok || clean != "/" {
		return fmt.Errorf("prerender: BaseURL %q does not match site mount path", probeURL)
	}
	return nil
}

func validateRoutes(site *pbssr.Site, base parsedBaseURL, routes []string) ([]routeSpec, map[string]string, map[string]string, error) {
	if len(routes) == 0 {
		return nil, nil, nil, errors.New("prerender: at least one route is required")
	}
	specs := make([]routeSpec, 0, len(routes))
	plannedFiles := make(map[string]string, len(routes))
	plannedDirs := make(map[string]string, len(routes))

	for _, route := range routes {
		cleanPath, outputRel, err := validateRoutePath(route)
		if err != nil {
			return nil, nil, nil, err
		}
		if site.IsPrivatePath(cleanPath) {
			return nil, nil, nil, fmt.Errorf("prerender: route %q targets a private path", route)
		}
		fullURL := base.origin + base.mount + route
		probe, err := http.NewRequest(http.MethodGet, fullURL, nil)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("prerender: route %q: %w", route, err)
		}
		if gotClean, ok := site.SitePath(probe); !ok || gotClean != cleanPath {
			return nil, nil, nil, fmt.Errorf("prerender: route %q is rejected by site path policy", route)
		}
		key := collisionKey(outputRel)
		if prev, exists := plannedFiles[key]; exists {
			return nil, nil, nil, fmt.Errorf("prerender: duplicate or conflicting route %q (conflicts with %s)", route, prev)
		}
		if prev, exists := plannedDirs[key]; exists {
			return nil, nil, nil, fmt.Errorf("prerender: route %q conflicts with directory required by %s", route, prev)
		}
		plannedFiles[key] = "route " + route
		for dir := path.Dir(outputRel); dir != "."; dir = path.Dir(dir) {
			dirKey := collisionKey(dir)
			if prev, exists := plannedFiles[dirKey]; exists {
				return nil, nil, nil, fmt.Errorf("prerender: route %q conflicts with %s", route, prev)
			}
			plannedDirs[dirKey] = "route " + route
		}
		specs = append(specs, routeSpec{
			route:     route,
			fullURL:   fullURL,
			outputRel: outputRel,
		})
	}
	return specs, plannedFiles, plannedDirs, nil
}

func validateRoutePath(route string) (cleanPath, outputRel string, err error) {
	if route == "" {
		return "", "", errors.New("prerender: route must not be empty")
	}
	if !strings.HasPrefix(route, "/") || !strings.HasSuffix(route, "/") {
		return "", "", fmt.Errorf("prerender: route %q must start and end with '/'", route)
	}
	if strings.ContainsAny(route, "?#\\%\x00") || hasControlOrSpace(route) {
		return "", "", fmt.Errorf("prerender: route %q must be a canonical site-relative directory path", route)
	}
	if route == "/" {
		return "/", "index.html", nil
	}
	trimmed := strings.TrimSuffix(route, "/")
	if path.Clean(trimmed) != trimmed {
		return "", "", fmt.Errorf("prerender: route %q is not canonical", route)
	}
	rel := strings.TrimPrefix(trimmed, "/") + "/index.html"
	if !fs.ValidPath(rel) {
		return "", "", fmt.Errorf("prerender: route %q produces invalid output path %q", route, rel)
	}
	return trimmed, rel, nil
}

func collectStaticEntries(ctx context.Context, site *pbssr.Site, plannedFiles, plannedDirs map[string]string) ([]string, []string, error) {
	staticFS := site.StaticFS()
	if staticFS == nil {
		return nil, nil, nil
	}
	seenFiles := make(map[string]string)
	seenDirs := make(map[string]string)
	var rels []string
	var dirs []string

	err := fs.WalkDir(staticFS, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return fmt.Errorf("prerender: walk static asset %q: %w", rel, walkErr)
		}
		if rel == "." {
			return nil
		}
		if !fs.ValidPath(rel) || path.Clean("/"+rel) != "/"+rel || strings.ContainsAny(rel, "\\\x00") {
			return fmt.Errorf("prerender: invalid static asset path %q", rel)
		}
		clean := "/" + rel
		key := collisionKey(rel)
		if d.IsDir() {
			if site.IsPrivatePath(clean) {
				return fs.SkipDir
			}
			if prev, exists := seenFiles[key]; exists {
				return fmt.Errorf("prerender: collision between static directory %q and static asset %q", rel, prev)
			}
			if conflict, exists := plannedFiles[key]; exists {
				return fmt.Errorf("prerender: collision between static directory %q and %s", rel, conflict)
			}
			seenDirs[key] = rel
			dirs = append(dirs, rel)
			return nil
		}
		if site.IsPrivatePath(clean) || rel == "index.html" {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if conflict, exists := plannedFiles[key]; exists {
			return fmt.Errorf("prerender: collision between static asset %q and %s", rel, conflict)
		}
		if conflict, exists := plannedDirs[key]; exists {
			return fmt.Errorf("prerender: collision between static asset %q and directory required by %s", rel, conflict)
		}
		if prev, exists := seenFiles[key]; exists {
			return fmt.Errorf("prerender: collision between static assets %q and %q", rel, prev)
		}
		if prev, exists := seenDirs[key]; exists {
			return fmt.Errorf("prerender: collision between static asset %q and static directory %q", rel, prev)
		}
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			dirKey := collisionKey(dir)
			if conflict, exists := plannedFiles[dirKey]; exists {
				return fmt.Errorf("prerender: collision between static asset %q and %s", rel, conflict)
			}
			if prev, exists := seenFiles[dirKey]; exists {
				return fmt.Errorf("prerender: collision between static asset %q and static file %q", rel, prev)
			}
		}
		seenFiles[key] = rel
		rels = append(rels, rel)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return rels, dirs, nil
}

func renderRoute(
	ctx context.Context,
	site *pbssr.Site,
	base parsedBaseURL,
	optionsFn func(*http.Request) (pbssr.FetchOptions, error),
	r routeSpec,
	emit func(name string, body io.Reader) error,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.fullURL, nil)
	if err != nil {
		return fmt.Errorf("prerender: route %q: %w", r.route, err)
	}
	req.Header.Set("Accept", "text/html")

	fetchOpts := pbssr.FetchOptions{Origin: base.origin}
	if optionsFn != nil {
		cbReq := req.Clone(ctx)
		userOpts, err := optionsFn(cbReq)
		if err != nil {
			return fmt.Errorf("prerender: route %q options callback: %w", r.route, err)
		}
		if err := validateCallbackRequest(r.route, r.fullURL, cbReq); err != nil {
			return err
		}
		if err := validateCallbackOptions(r.route, base.origin, &userOpts); err != nil {
			return err
		}
		fetchOpts = userOpts
	}

	res, _, err := site.RenderPageResponse(nil, req, fetchOpts)
	if err != nil {
		return fmt.Errorf("prerender: route %q: %w", r.route, err)
	}
	if res == nil {
		return fmt.Errorf("prerender: route %q: renderer returned nil response", r.route)
	}
	if res.Body == nil {
		return fmt.Errorf("prerender: route %q: renderer returned nil response body", r.route)
	}
	defer res.Body.Close()

	if err := validatePublicResponse(r.route, res); err != nil {
		return err
	}

	if err := emitEntry(ctx, r.outputRel, res.Body, emit); err != nil {
		return fmt.Errorf("prerender: route %q emit %q: %w", r.route, r.outputRel, err)
	}
	return nil
}

func validateCallbackRequest(route, fullURL string, req *http.Request) error {
	if req == nil || req.URL == nil {
		return fmt.Errorf("prerender: route %q options callback invalidated request", route)
	}
	if pbssr.IsSubrequest(req) {
		return fmt.Errorf("prerender: route %q options callback marked request as subrequest", route)
	}
	if req.Method != http.MethodGet {
		return fmt.Errorf("prerender: route %q options callback changed method to %q", route, req.Method)
	}
	if req.URL.User != nil {
		return fmt.Errorf("prerender: route %q options callback injected URL userinfo", route)
	}
	if req.URL.String() != fullURL {
		return fmt.Errorf("prerender: route %q options callback modified request URL to %q", route, req.URL.String())
	}
	if req.TLS != nil && len(req.TLS.PeerCertificates) > 0 {
		return fmt.Errorf("prerender: route %q options callback injected TLS client certificates", route)
	}
	if name := findCredentialHeader(req.Header); name != "" {
		return fmt.Errorf("prerender: route %q options callback injected credential header %q on request", route, name)
	}
	if len(headerValues(req.Header, "Pragma")) > 0 || hasCacheDirective(req.Header, "no-cache", "no-store") {
		return fmt.Errorf("prerender: route %q options callback injected private cache directive on request", route)
	}
	return nil
}

func validateCallbackOptions(route, expectedOrigin string, opts *pbssr.FetchOptions) error {
	if name := findCredentialHeader(opts.RequestHeaders); name != "" {
		return fmt.Errorf("prerender: route %q options callback injected credential header %q in RequestHeaders", route, name)
	}
	if name := findCredentialHeader(opts.SubrequestHeaders); name != "" {
		return fmt.Errorf("prerender: route %q options callback injected credential header %q in SubrequestHeaders", route, name)
	}
	if len(opts.HostResponseHeaders) > 0 {
		if err := validateResponseHeaders(route, opts.HostResponseHeaders, false); err != nil {
			return fmt.Errorf("prerender: route %q unsafe HostResponseHeaders: %w", route, err)
		}
	}
	if opts.Origin == "" {
		opts.Origin = expectedOrigin
		return nil
	}
	originURL, err := fetch.ParseOrigin(opts.Origin)
	if err != nil {
		return fmt.Errorf("prerender: route %q invalid options origin %q: %w", route, opts.Origin, err)
	}
	got := originURL.Scheme + "://" + originURL.Host
	if got != expectedOrigin {
		return fmt.Errorf("prerender: route %q options origin %q does not match BaseURL origin %q", route, got, expectedOrigin)
	}
	opts.Origin = got
	return nil
}

func validatePublicResponse(route string, res *http.Response) error {
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		if loc := res.Header.Get("Location"); loc != "" {
			return fmt.Errorf("prerender: route %q returned redirect status %d to %q", route, res.StatusCode, loc)
		}
		return fmt.Errorf("prerender: route %q returned redirect status %d", route, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("prerender: route %q returned status %d (want 200)", route, res.StatusCode)
	}
	ctValues := headerValues(res.Header, "Content-Type")
	if len(ctValues) != 1 {
		return fmt.Errorf("prerender: route %q must return a single Content-Type: text/html header", route)
	}
	mediaType, _, err := mime.ParseMediaType(ctValues[0])
	if err != nil || !strings.EqualFold(mediaType, "text/html") {
		return fmt.Errorf("prerender: route %q returned Content-Type %q (want text/html)", route, ctValues[0])
	}
	return validateResponseHeaders(route, res.Header, true)
}

func validateResponseHeaders(route string, headers http.Header, requirePublicCC bool) error {
	for name, values := range headers {
		switch strings.ToLower(name) {
		case "set-cookie", "set-cookie2", "pragma", "www-authenticate", "proxy-authenticate", "location":
			return fmt.Errorf("prerender: route %q returned forbidden header %q", route, name)
		case "content-encoding":
			for _, value := range values {
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("prerender: route %q returned empty Content-Encoding header", route)
				}
				for part := range strings.SplitSeq(value, ",") {
					enc := strings.TrimSpace(part)
					if !strings.EqualFold(enc, "identity") {
						return fmt.Errorf("prerender: route %q returned unsupported Content-Encoding %q (want uncompressed HTML)", route, enc)
					}
				}
			}
		case "vary":
			for _, value := range values {
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("prerender: route %q returned empty Vary header", route)
				}
				for part := range strings.SplitSeq(value, ",") {
					field := strings.TrimSpace(part)
					if !strings.EqualFold(field, "Accept-Encoding") {
						return fmt.Errorf("prerender: route %q returned request-dependent Vary value %q", route, field)
					}
				}
			}
		}
	}
	return validatePublicCacheControl(route, headers, requirePublicCC)
}

func validatePublicCacheControl(route string, headers http.Header, required bool) error {
	values := headerValues(headers, "Cache-Control")
	if len(values) == 0 {
		if required {
			return fmt.Errorf("prerender: route %q missing explicit Cache-Control: public header", route)
		}
		return nil
	}

	sawPublic := false
	seenNumeric := make(map[string]string)
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("prerender: route %q returned empty Cache-Control header", route)
		}
		for part := range strings.SplitSeq(value, ",") {
			token := strings.TrimSpace(part)
			if token == "" {
				return fmt.Errorf("prerender: route %q returned empty Cache-Control directive", route)
			}
			rawName, rawVal, hasVal := strings.Cut(token, "=")
			if rawName == "" || rawName != strings.TrimSpace(rawName) || rawVal != strings.TrimSpace(rawVal) {
				return fmt.Errorf("prerender: route %q returned malformed Cache-Control directive %q", route, token)
			}
			name := strings.ToLower(rawName)
			switch name {
			case "public", "immutable":
				if hasVal {
					return fmt.Errorf("prerender: route %q returned malformed Cache-Control directive %q", route, token)
				}
				if name == "public" {
					sawPublic = true
				}
			case "max-age", "s-maxage", "stale-while-revalidate", "stale-if-error":
				if !hasVal || !isPositiveSeconds(rawVal) {
					return fmt.Errorf("prerender: route %q returned invalid or non-cacheable Cache-Control directive %q", route, token)
				}
				if prev, exists := seenNumeric[name]; exists && prev != rawVal {
					return fmt.Errorf("prerender: route %q returned conflicting Cache-Control directive %q (previous %s=%s)", route, token, name, prev)
				}
				seenNumeric[name] = rawVal
			default:
				return fmt.Errorf("prerender: route %q returned disallowed Cache-Control directive %q", route, token)
			}
		}
	}
	if !sawPublic {
		return fmt.Errorf("prerender: route %q Cache-Control must include explicit public directive", route)
	}
	return nil
}

func isPositiveSeconds(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	return err == nil && n > 0
}

func findCredentialHeader(headers http.Header) string {
	for name := range headers {
		switch strings.ToLower(name) {
		case "cookie", "cookie2", "authorization", "proxy-authorization":
			return name
		}
	}
	return ""
}

func headerValues(headers http.Header, target string) []string {
	var out []string
	for name, values := range headers {
		if strings.EqualFold(name, target) {
			out = append(out, values...)
		}
	}
	return out
}

func hasCacheDirective(headers http.Header, names ...string) bool {
	for _, value := range headerValues(headers, "Cache-Control") {
		for part := range strings.SplitSeq(value, ",") {
			token, _, _ := strings.Cut(part, "=")
			token = strings.TrimSpace(token)
			for _, name := range names {
				if strings.EqualFold(token, name) {
					return true
				}
			}
		}
	}
	return false
}

func hasControlOrSpace(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func isReservedRootPath(rel string) bool {
	first, _, _ := strings.Cut(rel, "/")
	return strings.EqualFold(first, ownershipMarker)
}

func collisionKey(rel string) string {
	return strings.ToLower(rel)
}

func localizePath(rel string) (string, error) {
	if !fs.ValidPath(rel) {
		return "", fmt.Errorf("invalid fs path %q", rel)
	}
	return filepath.Localize(rel)
}

func emitStaticEntries(ctx context.Context, staticFS fs.FS, rels []string, emit func(name string, body io.Reader) error) error {
	for _, rel := range rels {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := staticFS.Open(rel)
		if err != nil {
			return fmt.Errorf("prerender: open static asset %q: %w", rel, err)
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return fmt.Errorf("prerender: stat static asset %q: %w", rel, err)
		}
		if !info.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		emitErr := emitEntry(ctx, rel, f, emit)
		closeErr := f.Close()
		if emitErr != nil {
			return fmt.Errorf("prerender: static asset %q: %w", rel, emitErr)
		}
		if closeErr != nil {
			return fmt.Errorf("prerender: close static asset %q: %w", rel, closeErr)
		}
	}
	return nil
}

func writeStreamToStage(ctx context.Context, dst string, src io.Reader, perm os.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	buf := make([]byte, copyBufferSize)
	for {
		if err := ctx.Err(); err != nil {
			_ = out.Close()
			return err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if err := ctx.Err(); err != nil {
				_ = out.Close()
				return err
			}
			if _, writeErr := out.Write(buf[:n]); writeErr != nil {
				_ = out.Close()
				return writeErr
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = out.Close()
			return readErr
		}
	}
	return out.Close()
}
