package main

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"testing"
)

func TestLoadRoutesEmbedded(t *testing.T) {
	routes, err := loadRoutes(docsManifest)
	if err != nil {
		t.Fatalf("loadRoutes(docsManifest) error: %v", err)
	}
	if len(routes) < 3 {
		t.Fatalf("expected at least 3 routes, got %d (%v)", len(routes), routes)
	}
	if routes[0] != "/" {
		t.Fatalf("expected root route first, got %q", routes[0])
	}
	if !slices.Contains(routes, "/guides/static-export/") {
		t.Fatalf("expected nested guide route in %v", routes)
	}
}

func TestLoadRoutesRejectsInvalidJSON(t *testing.T) {
	if _, err := loadRoutes([]byte(`{not json`)); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestParseBaseURL(t *testing.T) {
	canonical, origin, mount, err := parseBaseURL("https://example.com/pbssr/")
	if err != nil {
		t.Fatalf("parseBaseURL error: %v", err)
	}
	if canonical != "https://example.com/pbssr/" || origin != "https://example.com" || mount != "/pbssr" {
		t.Fatalf("unexpected result: canonical=%q origin=%q mount=%q", canonical, origin, mount)
	}

	canonical, origin, mount, err = parseBaseURL("http://127.0.0.1:8080")
	if err != nil {
		t.Fatalf("parseBaseURL root error: %v", err)
	}
	if canonical != "http://127.0.0.1:8080/" || origin != "http://127.0.0.1:8080" || mount != "" {
		t.Fatalf("unexpected root result: canonical=%q origin=%q mount=%q", canonical, origin, mount)
	}

	for _, bad := range []string{
		"",
		"/pbssr/",
		"ftp://example.com/pbssr/",
		"https://example.com/pbssr/?x=1",
		"https://example.com/pbssr/#top",
		"https://user:pass@example.com/pbssr/",
	} {
		if _, _, _, err := parseBaseURL(bad); err == nil {
			t.Errorf("expected error for base URL %q", bad)
		}
	}
}

func TestNewSiteConfigUsesSharedDefaults(t *testing.T) {
	_, origin, mount, err := parseBaseURL("https://example.com/pbssr/")
	if err != nil {
		t.Fatalf("parseBaseURL: %v", err)
	}
	cfg := newSiteConfig("web/dist", origin, mount)
	if cfg.Cache != nil {
		t.Fatal("expected Cache to be nil")
	}
	if cfg.Stream {
		t.Fatal("expected Stream to be false")
	}
	if cfg.Dev {
		t.Fatal("expected Dev to be false")
	}
	if cfg.MountPath != "/pbssr" || cfg.Origin != "https://example.com" {
		t.Fatalf("unexpected mount/origin: %q / %q", cfg.MountPath, cfg.Origin)
	}
}

func TestNewHTTPServerSetsTimeouts(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	srv := newHTTPServer("127.0.0.1:0", handler)
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Fatalf("expected positive server timeouts, got %+v", srv)
	}
}

func TestRunRejectsMissingOrUnknownSubcommand(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}} {
		var stderr bytes.Buffer
		if err := run(context.Background(), args, &stderr); err == nil {
			t.Errorf("expected error for args %v", args)
		}
	}
}
