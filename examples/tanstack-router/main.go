// The tanstack-router example hosts full-document SSR with an in-process Go API.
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
	"strings"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

type Note struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

var notes = []Note{
	{ID: "1", Title: "Walk to the river", Body: "Take the footbridge beside the market."},
	{ID: "2", Title: "Market shortcut", Body: "Turn left after the bakery."},
}

func newApp(dev bool, origin string) (http.Handler, *pbssr.Site, error) {
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/notes", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(notes)
	})
	apiMux.HandleFunc("GET /api/notes/{id}", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for _, note := range notes {
			if note.ID == req.PathValue("id") {
				_ = json.NewEncoder(w).Encode(note)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Note not found"})
	})

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir:         "web/dist",
		Dev:               dev,
		AllowMissingBuild: dev,
		Origin:            origin,
		Handler:           apiMux,
		Warmup:            1,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch: func(req *http.Request) bool {
					return req.Method == http.MethodGet && (req.URL.Path == "/api/notes" || strings.HasPrefix(req.URL.Path, "/api/notes/"))
				},
				MaxFetchCount: 4,
			},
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

	log.Printf("pbssr tanstack-router listening on http://%s (dev=%v)", *addr, *dev)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
