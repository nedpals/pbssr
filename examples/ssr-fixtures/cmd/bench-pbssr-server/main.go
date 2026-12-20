package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/benchfixture"
	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

type rendererEntry struct {
	renderer *pbssr.Renderer
	cache    *pbssr.ResponseCache
}

func allowItemsRoute(req *http.Request) bool {
	return req.Method == http.MethodGet && req.URL.Path == "/api/items"
}

func newRenderer(bundlePath, mode string, api http.Handler) (*pbssr.Renderer, error) {
	cfg := pbssr.Config{
		Runtime: runtime.Config{
			Bundle:         runtime.BundleFile(bundlePath),
			RenderTimeout:  10 * time.Second,
			MaxConcurrent:  4,
			AcquireTimeout: 5 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowItemsRoute,
			Handler:    api,
		},
	}
	switch mode {
	case "fresh":
		cfg.Execution = pbssr.Fresh()
	case "pooled", "cache":
		cfg.Execution = pbssr.PoolConfig{MaxIdle: 4, Warmup: 2}
	default:
		return nil, fmt.Errorf("unknown mode %q", mode)
	}
	r := pbssr.New(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if mode == "fresh" {
		if err := r.Validate(ctx); err != nil {
			_ = r.Close()
			return nil, fmt.Errorf("validate %s: %w", bundlePath, err)
		}
	} else {
		if err := r.Warmup(ctx, 2); err != nil {
			_ = r.Close()
			return nil, fmt.Errorf("warmup %s: %w", bundlePath, err)
		}
	}
	return r, nil
}

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address")
	mode := flag.String("mode", "fresh", "execution mode: fresh, pooled, or cache")
	bundlesDir := flag.String("bundles", "dist", "directory containing built fixture bundles")
	variantList := flag.String("variants", "all", "comma-separated fixture variants to load")
	flag.Parse()

	variants, err := matched.ParseVariantList(*variantList, true)
	if err != nil {
		log.Fatalf("select variants: %v", err)
	}
	api := benchfixture.NewAPIHandler()
	entries := make(map[string]*rendererEntry, len(variants))
	defer func() {
		for _, entry := range entries {
			if entry.cache != nil {
				_ = entry.cache.Close()
			}
			_ = entry.renderer.Close()
		}
	}()
	for _, variant := range variants {
		bundlePath := filepath.Join(*bundlesDir, variant.Bundle)
		r, err := newRenderer(bundlePath, *mode, api)
		if err != nil {
			log.Fatalf("create %s renderer: %v", variant.Name, err)
		}
		entry := &rendererEntry{renderer: r}
		if *mode == "cache" && variant.Name != matched.StreamVariant.Name {
			entry.cache = pbssr.NewResponseCache(r, pbssr.CacheConfig{
				Allow: func(req *http.Request) bool {
					return req.Method == http.MethodGet && req.URL.Path == "/render"
				},
				TTL: time.Hour,
			})
		}
		entries[variant.Name] = entry
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/render", func(w http.ResponseWriter, req *http.Request) {
		name := req.URL.Query().Get("renderer")
		entry, ok := entries[name]
		if !ok {
			http.Error(w, "unknown renderer", http.StatusBadRequest)
			return
		}
		if name == "stream" {
			if err := entry.renderer.ServeFetch(w, req, pbssr.FetchOptions{}); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			return
		}
		var (
			res         *http.Response
			cacheStatus pbssr.CacheStatus
			fetchErr    error
		)
		if entry.cache != nil {
			res, cacheStatus, fetchErr = entry.cache.FetchWithStatus(req, pbssr.FetchOptions{})
		} else {
			res, fetchErr = entry.renderer.Fetch(req, pbssr.FetchOptions{})
		}
		if fetchErr != nil {
			http.Error(w, fetchErr.Error(), http.StatusInternalServerError)
			return
		}
		body, readErr := io.ReadAll(res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil {
			http.Error(w, "response read failed", http.StatusInternalServerError)
			return
		}
		if entry.cache != nil {
			w.Header().Set("X-Bench-Cache", string(cacheStatus))
		}
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		if serverTiming := res.Header.Get("Server-Timing"); serverTiming != "" {
			w.Header().Set("Server-Timing", serverTiming)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(body)
	})
	fmt.Fprintf(os.Stdout, "READY http://%s\n", ln.Addr().String())
	server := &http.Server{Handler: mux}
	if err := server.Serve(ln); err != nil {
		log.Fatalf("serve: %v", err)
	}
}
