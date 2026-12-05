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
	"strings"
	"sync"
	"time"

	"github.com/nedpals/playground/pbssr"
)

//go:embed web
var web embed.FS

func newApp(dev bool, origin string) (http.Handler, *pbssr.Renderer, error) {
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
	var source fs.FS = web
	if dev {
		source = os.DirFS(".")
	}
	assets, err := fs.Sub(source, "web/assets")
	if err != nil {
		return nil, nil, err
	}
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(assets))))
	renderer := pbssr.New(pbssr.Config{
		BundleFS: source, BundlePath: "web/entry-server.js", FixedBundle: !dev,
		Handler: mux, HostCredentialsOnly: true,
		AllowFetch: func(req *http.Request) bool {
			return req.URL.Path == "/api/messages" && (req.Method == "GET" || req.Method == "POST")
		},
		RenderTimeout: 3 * time.Second, MaxConcurrent: 4, PoolSize: 4, MaxRendersPerVM: 500,
		MaxRequestBodyBytes: 4096, MaxResponseBodyBytes: 1 << 20, MaxFetchCount: 4, MaxFetchResponseBytes: 1 << 20,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := renderer.Warmup(ctx, 1); err != nil {
		renderer.Close()
		return nil, nil, err
	}
	mux.Handle("/", pbssr.Handler(renderer, pbssr.HandlerOptions{
		Origin: origin,
		Options: func(req *http.Request) (pbssr.FetchOptions, error) {
			template, err := fs.ReadFile(source, "web/index.html")
			return pbssr.FetchOptions{
				Context:        map[string]string{"template": string(template)},
				RequestHeaders: http.Header{"Content-Type": req.Header.Values("Content-Type")},
			}, err
		},
		OnError: func(req *http.Request, err error) { log.Printf("SSR %s: %v", req.URL.Path, err) },
	}))
	return mux, renderer, nil
}

func main() {
	address := flag.String("http", "127.0.0.1:8080", "HTTP listen address")
	origin := flag.String("origin", "http://localhost:8080", "public origin used by the JavaScript Request")
	dev := flag.Bool("dev", false, "reload JavaScript, HTML, and assets from disk on each request")
	flag.Parse()
	handler, renderer, err := newApp(*dev, *origin)
	if err != nil {
		log.Fatal(err)
	}
	defer renderer.Close()
	server := &http.Server{Addr: *address, Handler: handler, ReadTimeout: 10 * time.Second, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-stopping.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	log.Printf("PBSSR listening on http://%s (dev=%v)", *address, *dev)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
