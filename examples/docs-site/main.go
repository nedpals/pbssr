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
	"strings"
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

func parseBaseURL(raw string) (origin, mount string, err error) {
	if strings.ContainsAny(raw, "#\\\x00") {
		return "", "", fmt.Errorf("base URL %q must be an absolute HTTP(S) URL without fragments, backslashes, or NUL bytes", raw)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.RawPath != "" {
		return "", "", fmt.Errorf("base URL %q must be an absolute HTTP(S) URL with an unescaped path", raw)
	}
	o := *u
	o.Path = ""
	originURL, err := fetch.ParseOrigin(o.String())
	if err != nil {
		return "", "", fmt.Errorf("base URL %q: %w", raw, err)
	}
	mount, err = pbssr.NormalizeMountPath(u.Path)
	if err != nil {
		return "", "", fmt.Errorf("base URL %q: %w", raw, err)
	}
	return originURL.Scheme + "://" + originURL.Host, mount, nil
}

func serve(ctx context.Context, addr string, site *pbssr.Site, mount string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	server := &http.Server{
		Handler:           site,
		ReadTimeout:       10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       time.Minute,
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(sctx); err != nil {
			log.Printf("http shutdown: %v", err)
		}
	})

	log.Printf("docs-site listening on http://%s%s/", ln.Addr(), mount)
	err = server.Serve(ln)
	if !stop() {
		<-done
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func run(ctx context.Context, args []string, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "serve" && args[0] != "export") {
		fmt.Fprintln(stderr, "Usage: docs-site <serve|export> [flags]")
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			return nil
		}
		return errors.New("expected serve or export")
	}
	serving := args[0] == "serve"
	fs := flag.NewFlagSet("docs-site "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	var addr, outDir string
	defaultBaseURL := "https://example.com/pbssr/"
	if serving {
		defaultBaseURL = "http://127.0.0.1:8080/pbssr/"
		fs.StringVar(&addr, "addr", "127.0.0.1:8080", "HTTP listen address")
	} else {
		fs.StringVar(&outDir, "out", "out", "destination for exported pages and assets")
	}
	distDir := fs.String("dist", "web/dist", "path to the PBSSR Vite build directory")
	baseURL := fs.String("base-url", defaultBaseURL, "absolute HTTP(S) base URL including the site mount path")
	if err := fs.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if !serving && outDir == "" {
		return errors.New("-out must not be empty")
	}

	origin, mount, err := parseBaseURL(*baseURL)
	if err != nil {
		return err
	}
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: mount,
		PublicDir: *distDir,
		Origin:    origin,
		OnError: func(req *http.Request, err error) {
			log.Printf("SSR %s: %v", req.URL.Path, err)
		},
	})
	if err != nil {
		return fmt.Errorf("create site: %w", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := site.Shutdown(sctx); err != nil {
			log.Printf("site shutdown: %v", err)
		}
	}()

	if serving {
		return serve(ctx, addr, site, mount)
	}
	routes, err := loadRoutes(docsManifest)
	if err != nil {
		return err
	}
	exportCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := prerender.Export(exportCtx, site, prerender.Options{
		BaseURL:     *baseURL,
		Routes:      routes,
		Destination: outDir,
	}); err != nil {
		return fmt.Errorf("export static site: %w", err)
	}
	log.Printf("exported %d routes to %s for %s%s/", len(routes), outDir, origin, mount)
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		log.Fatal(err)
	}
}
