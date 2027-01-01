package main

import (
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

func TestLoadRoutesRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", `[]`},
		{"missing leading slash", `[{"route":"guide/","title":"G","file":"g.md"}]`},
		{"missing trailing slash", `[{"route":"/guide","title":"G","file":"g.md"}]`},
		{"non-canonical dot", `[{"route":"/a/../b/","title":"B","file":"b.md"}]`},
		{"double slash", `[{"route":"/a//b/","title":"B","file":"b.md"}]`},
		{"duplicate", `[{"route":"/","title":"A","file":"a.md"},{"route":"/","title":"B","file":"b.md"}]`},
		{"missing title", `[{"route":"/","title":" ","file":"a.md"}]`},
		{"missing file", `[{"route":"/","title":"A","file":""}]`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadRoutes([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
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

	for _, bad := range []string{"", "/pbssr/", "ftp://example.com/pbssr/", "https://example.com/pbssr/?x=1", "https://example.com/pbssr/#top", "https://user:pass@example.com/pbssr/"} {
		if _, _, _, err := parseBaseURL(bad); err == nil {
			t.Errorf("expected error for base URL %q", bad)
		}
	}
}

func TestNewSiteConfigDisablesCacheAndStreaming(t *testing.T) {
	_, origin, mount, err := parseBaseURL("https://example.com/pbssr/")
	if err != nil {
		t.Fatalf("parseBaseURL: %v", err)
	}
	cfg := newSiteConfig("web/dist", origin, mount)
	if cfg.Cache != nil {
		t.Fatal("expected Cache to be nil (disabled)")
	}
	if cfg.Stream {
		t.Fatal("expected Stream to be false (disabled)")
	}
	if cfg.Dev {
		t.Fatal("expected Dev to be false")
	}
	if cfg.MountPath != "/pbssr" || cfg.Origin != "https://example.com" {
		t.Fatalf("unexpected mount/origin: %q / %q", cfg.MountPath, cfg.Origin)
	}
}
