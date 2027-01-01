// The docs-site command exports the built PBSSR documentation site as static
// directory pages using github.com/nedpals/pbssr/prerender.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/prerender"
)

//go:embed web/src/content/docs.json
var docsManifest []byte

type docEntry struct {
	Route string `json:"route"`
	Title string `json:"title"`
	File  string `json:"file"`
}

func loadRoutes(raw []byte) ([]string, error) {
	var entries []docEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("parse docs manifest: %w", err)
	}
	if len(entries) == 0 {
		return nil, errors.New("docs manifest must contain at least one document")
	}

	seen := make(map[string]struct{}, len(entries))
	routes := make([]string, 0, len(entries))
	for i, entry := range entries {
		route := entry.Route
		if !strings.HasPrefix(route, "/") || !strings.HasSuffix(route, "/") ||
			(route != "/" && (path.Clean(route)+"/" != route || strings.Contains(route, "//"))) {
			return nil, fmt.Errorf("docs manifest entry %d (%q): route must be canonical and slash-terminated", i, route)
		}
		if _, dup := seen[route]; dup {
			return nil, fmt.Errorf("docs manifest entry %d (%q): duplicate route", i, route)
		}
		if strings.TrimSpace(entry.Title) == "" || strings.TrimSpace(entry.File) == "" {
			return nil, fmt.Errorf("docs manifest entry %d (%q): title and file are required", i, route)
		}
		seen[route] = struct{}{}
		routes = append(routes, route)
	}
	return routes, nil
}

func parseBaseURL(raw string) (canonical, origin, mount string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", fmt.Errorf("parse base URL %q: %w", raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", fmt.Errorf("base URL %q must be an absolute http(s) URL without userinfo, query, or fragment", raw)
	}
	mount, err = pbssr.NormalizeMountPath(u.Path)
	if err != nil {
		return "", "", "", fmt.Errorf("base URL mount path: %w", err)
	}
	origin = u.Scheme + "://" + u.Host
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

func main() {
	distDir := flag.String("dist", "web/dist", "path to the PBSSR Vite build directory")
	outDir := flag.String("out", "out", "destination directory for the static export")
	baseURL := flag.String("base-url", "https://example.com/pbssr/", "absolute HTTP(S) base URL including the site mount path")
	flag.Parse()

	routes, err := loadRoutes(docsManifest)
	if err != nil {
		log.Fatal(err)
	}
	canonical, origin, mount, err := parseBaseURL(*baseURL)
	if err != nil {
		log.Fatal(err)
	}

	site, err := pbssr.NewSite(newSiteConfig(*distDir, origin, mount))
	if err != nil {
		log.Fatalf("create site: %v", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := site.Shutdown(shutdownCtx); err != nil {
			log.Printf("site shutdown: %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := prerender.Export(ctx, site, prerender.Options{
		BaseURL:     canonical,
		Routes:      routes,
		Destination: *outDir,
	}); err != nil {
		log.Fatalf("export static site: %v", err)
	}

	log.Printf("exported %d routes to %s for %s", len(routes), *outDir, canonical)
}
