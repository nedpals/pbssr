// The vanilla starter serves JavaScript-rendered HTML and native forms with Go only.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

//go:embed web
var web embed.FS

func newApp(dev bool, origin string) (http.Handler, *pbssr.Site, error) {
	mux := http.NewServeMux()
	var mu sync.Mutex
	messages := []string{"HTML rendered by JavaScript, served by Go."}
	mux.HandleFunc("GET /api/messages", func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(messages)
	})
	mux.HandleFunc("POST /api/messages", func(w http.ResponseWriter, req *http.Request) {
		var input struct {
			Message string `json:"message"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4096)).Decode(&input); err != nil || strings.TrimSpace(input.Message) == "" {
			http.Error(w, "A message is required (maximum 4 KiB).", 400)
			return
		}
		mu.Lock()
		messages = append(messages, input.Message)
		if len(messages) > 20 {
			messages = messages[len(messages)-20:]
		}
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	})

	siteCfg := pbssr.SiteConfig{
		Dev:          dev,
		Origin:       origin,
		AllowMethods: []string{http.MethodGet, http.MethodHead, http.MethodPost},
		Renderer: pbssr.Config{
			// Site defaults AcquireTimeout to 2s so short bursts queue briefly;
			// set runtime.FailFast (-1) to fail fast with 503 + Retry-After.
			// Other negative limits fail ValidateConfig/NewSite.
			MaxRequestBodyBytes: 4096,
			Fetch: fetch.Config{
				Handler: mux,
				AllowFetch: func(req *http.Request) bool {
					return req.URL.Path == "/api/messages" && (req.Method == "GET" || req.Method == "POST")
				},
				MaxFetchCount: 4,
			},
		},
		OnError: func(req *http.Request, err error) { log.Printf("SSR %s: %v", req.URL.Path, err) },
		Fallback: func(w http.ResponseWriter, req *http.Request, err error) {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		},
	}
	if dev {
		siteCfg.PublicDir = "web"
		siteCfg.Renderer.Runtime.Bundle = runtime.BundleFile(filepath.Join("web", "server", "ssr", "entry-server.js")).WithDevReload()
	} else {
		sub, err := fs.Sub(web, "web")
		if err != nil {
			return nil, nil, err
		}
		siteCfg.PublicFS = sub
		siteCfg.Renderer.Runtime.Bundle = runtime.BundleFS(sub, "server/ssr/entry-server.js")
	}

	site, err := pbssr.NewSite(siteCfg)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := site.Validate(ctx); err != nil {
		site.Close()
		return nil, nil, err
	}
	mux.Handle("/", site)
	return mux, site, nil
}

func main() {
	address := flag.String("http", "127.0.0.1:8080", "HTTP listen address")
	origin := flag.String("origin", "http://localhost:8080", "public origin used by the JavaScript Request")
	dev := flag.Bool("dev", false, "reload JavaScript, HTML, and assets from disk on each request")
	flag.Parse()
	handler, site, err := newApp(*dev, *origin)
	if err != nil {
		log.Fatal(err)
	}
	defer site.Close()
	server := &http.Server{Addr: *address, Handler: handler, ReadTimeout: 10 * time.Second, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute}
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
	log.Printf("PBSSR listening on http://%s (dev=%v)", *address, *dev)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
