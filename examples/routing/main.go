// The routing example serves a two-page Vite + React 19 app over net/http.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

type Todo struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	Completed bool   `json:"completed"`
}

var todos = []Todo{
	{ID: 1, Title: "Read the quickstart", Completed: true},
	{ID: 2, Title: "Add a second page", Completed: false},
	{ID: 3, Title: "Check client navigation", Completed: false},
}

func newApp(dev bool, origin string) (http.Handler, *pbssr.Site, error) {
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/todos", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(todos)
	})
	apiMux.HandleFunc("GET /api/todos/{id}", func(w http.ResponseWriter, req *http.Request) {
		id, err := strconv.Atoi(req.PathValue("id"))
		if err == nil {
			for _, todo := range todos {
				if todo.ID == id {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(todo)
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Todo not found"})
	})

	allow, err := fetch.AllowRoutes("GET /api/todos", "GET /api/todos/{id}")
	if err != nil {
		return nil, nil, err
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir:         "web/dist",
		Dev:               dev,
		AllowMissingBuild: dev,
		Origin:            origin,
		Handler:           apiMux,
		Warmup:            1,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow, MaxFetchCount: 4},
		},
		OnError: func(req *http.Request, err error) {
			log.Printf("SSR %s: %v", req.URL.Path, err)
		},
	})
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

	log.Printf("pbssr routing listening on http://%s (dev=%v)", *addr, *dev)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
