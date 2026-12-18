// The react-vite starter hosts a Vite + React 19 SSR app over net/http with an in-process Go API.
// Production binaries embed web/dist; -dev reads the build from disk.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

//go:embed all:web/dist
var distFS embed.FS

type Post struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

func productionDist() (fs.FS, error) {
	const manifest = "web/dist/server/ssr/pbssr-manifest.json"
	if _, err := fs.Stat(distFS, manifest); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("embedded web/dist is missing server/ssr/pbssr-manifest.json: run `cd web && pnpm run build` (or `make build`) before building the Go binary, or pass -dev to use on-disk files")
		}
		return nil, fmt.Errorf("inspect embedded web/dist: %w", err)
	}
	sub, err := fs.Sub(distFS, "web/dist")
	if err != nil {
		return nil, fmt.Errorf("embedded web/dist: %w", err)
	}
	return sub, nil
}

func newApp(dev bool, origin string) (http.Handler, *pbssr.Site, error) {
	posts := []Post{
		{
			ID:      1,
			Title:   "Server-rendered in Goja",
			Summary: "Initial HTML and bootstrap JSON come from the in-process Go API.",
		},
		{
			ID:      2,
			Title:   "Hydrated in React 19",
			Summary: "Client state attaches cleanly without re-fetching initial posts.",
		},
		{
			ID:      3,
			Title:   "Built with Vite",
			Summary: "One Vite build emits isolated client assets and the Goja server bundle.",
		},
	}

	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/posts", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(posts)
	})

	siteCfg := pbssr.SiteConfig{
		Dev:               dev,
		AllowMissingBuild: dev,
		Origin:            origin,
		Handler:           apiMux,
		Renderer: pbssr.Config{
			// Site defaults AcquireTimeout to 2s so short bursts queue briefly;
			// set runtime.FailFast (-1) to fail fast with 503 + Retry-After.
			// Other negative limits fail ValidateConfig/NewSite.
			Fetch: fetch.Config{
				AllowFetch: func(req *http.Request) bool {
					return req.URL.Path == "/api/posts" && req.Method == http.MethodGet
				},
				MaxFetchCount: 4,
			},
		},
		OnError: func(req *http.Request, err error) {
			log.Printf("SSR %s: %v", req.URL.Path, err)
		},
	}
	if dev {
		siteCfg.PublicDir = "web/dist"
	} else {
		sub, err := productionDist()
		if err != nil {
			return nil, nil, err
		}
		siteCfg.PublicFS = sub
	}

	site, err := pbssr.NewSite(siteCfg)
	if err != nil {
		return nil, nil, err
	}

	rootMux := http.NewServeMux()
	rootMux.Handle("/api/", apiMux)
	rootMux.Handle("/", site)
	return rootMux, site, nil
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	origin := flag.String("origin", "http://localhost:8080", "public origin used by the JavaScript Request")
	dev := flag.Bool("dev", false, "enable development mode (skip warmup and reload builds from disk)")
	flag.Parse()

	handler, site, err := newApp(*dev, *origin)
	if err != nil {
		log.Fatal(err)
	}
	defer site.Close()

	server := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadTimeout:       10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       time.Minute,
	}

	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-stopping.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
		if err := site.Shutdown(ctx); err != nil {
			log.Printf("site shutdown: %v", err)
		}
	}()

	log.Printf("pbssr react-vite listening on http://%s (dev=%v)", *addr, *dev)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
