// The docs-site command serves the built PBSSR documentation site over net/http
// or exports it as static directory pages via github.com/nedpals/pbssr/prerender.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
	"github.com/nedpals/pbssr/prerender"
)

//go:embed web/src/content/docs.json
var docsManifest []byte

func loadRoutes(raw []byte) ([]string, error) {
	var entries []struct {
		Route string `json:"route"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("parse docs manifest: %w", err)
	}
	routes := make([]string, len(entries))
	for i, entry := range entries {
		routes[i] = entry.Route
	}
	return routes, nil
}

func parseBaseURL(raw string) (canonical, origin, mount string, err error) {
	if raw == "" {
		return "", "", "", errors.New("base URL must not be empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", fmt.Errorf("parse base URL %q: %w", raw, err)
	}
	if u.Scheme == "" || u.Host == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", "", "", fmt.Errorf("base URL %q must be an absolute http(s) URL without userinfo, query, or fragment", raw)
	}
	originURL, err := fetch.ParseOrigin(u.Scheme + "://" + u.Host)
	if err != nil {
		return "", "", "", fmt.Errorf("base URL %q: %w", raw, err)
	}
	mount, err = pbssr.NormalizeMountPath(u.Path)
	if err != nil {
		return "", "", "", fmt.Errorf("base URL mount path: %w", err)
	}
	origin = originURL.Scheme + "://" + originURL.Host
	canonical = origin + mount + "/"
	return canonical, origin, mount, nil
}

func newSiteConfig(distDir, origin, mount string) pbssr.SiteConfig {
	return pbssr.SiteConfig{
		MountPath: mount,
		PublicDir: distDir,
		Origin:    origin,
		OnError: func(req *http.Request, err error) {
			log.Printf("SSR %s: %v", req.URL.Path, err)
		},
	}
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadTimeout:       10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       time.Minute,
	}
}

func shutdownSite(site *pbssr.Site) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := site.Shutdown(ctx); err != nil {
		log.Printf("site shutdown: %v", err)
	}
}

func runServe(ctx context.Context, addr string, site *pbssr.Site, mount string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	server := newHTTPServer(ln.Addr().String(), site)

	serveDone := make(chan struct{})
	shutdownDone := make(chan error, 1)
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			shutdownDone <- server.Shutdown(shutdownCtx)
		case <-serveDone:
			shutdownDone <- nil
		}
	}()

	log.Printf("docs-site listening on http://%s%s/", ln.Addr().String(), mount)
	err = server.Serve(ln)
	close(serveDone)
	if shutdownErr := <-shutdownDone; shutdownErr != nil {
		log.Printf("http shutdown: %v", shutdownErr)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runExport(ctx context.Context, site *pbssr.Site, canonical, outDir string) error {
	routes, err := loadRoutes(docsManifest)
	if err != nil {
		return err
	}
	exportCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := prerender.Export(exportCtx, site, prerender.Options{
		BaseURL:     canonical,
		Routes:      routes,
		Destination: outDir,
	}); err != nil {
		return fmt.Errorf("export static site: %w", err)
	}

	log.Printf("exported %d routes to %s for %s", len(routes), outDir, canonical)
	return nil
}

func run(ctx context.Context, args []string, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: docs-site <serve|export> [flags]")
		return errors.New("missing subcommand (expected serve or export)")
	}
	mode := args[0]
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	fs.SetOutput(stderr)
	distDir := fs.String("dist", "web/dist", "path to the PBSSR Vite build directory")
	defaultBaseURL := "https://example.com/pbssr/"
	var addr, outDir *string
	switch mode {
	case "serve":
		defaultBaseURL = "http://127.0.0.1:8080/pbssr/"
		addr = fs.String("addr", "127.0.0.1:8080", "HTTP listen address")
	case "export":
		outDir = fs.String("out", "out", "destination directory for the static export")
	default:
		fmt.Fprintln(stderr, "usage: docs-site <serve|export> [flags]")
		return fmt.Errorf("unknown subcommand %q (expected serve or export)", mode)
	}
	baseURL := fs.String("base-url", defaultBaseURL, "absolute HTTP(S) base URL including the site mount path")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	canonical, origin, mount, err := parseBaseURL(*baseURL)
	if err != nil {
		return err
	}
	site, err := pbssr.NewSite(newSiteConfig(*distDir, origin, mount))
	if err != nil {
		return fmt.Errorf("create site: %w", err)
	}
	defer shutdownSite(site)

	if mode == "serve" {
		return runServe(ctx, *addr, site, mount)
	}
	return runExport(ctx, site, canonical, *outDir)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		log.Fatal(err)
	}
}
