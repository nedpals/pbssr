package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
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
	for _, tc := range []struct {
		raw    string
		origin string
		mount  string
	}{
		{"https://example.com/pbssr/", "https://example.com", "/pbssr"},
		{"https://example.com/pbssr", "https://example.com", "/pbssr"},
		{"HTTPS://EXAMPLE.COM:443/pbssr/", "https://example.com", "/pbssr"},
		{"https://example.com/", "https://example.com", ""},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", ""},
		{"http://[::1]:8080/docs/", "http://[::1]:8080", "/docs"},
	} {
		origin, mount, err := parseBaseURL(tc.raw)
		if err != nil {
			t.Fatalf("parseBaseURL(%q) error: %v", tc.raw, err)
		}
		if origin != tc.origin || mount != tc.mount {
			t.Fatalf("parseBaseURL(%q) = (%q, %q), want (%q, %q)", tc.raw, origin, mount, tc.origin, tc.mount)
		}
	}

	for _, bad := range []string{
		"",
		"/pbssr/",
		"ftp://example.com/pbssr/",
		"https://example.com/pbssr/?x=1",
		"https://example.com/pbssr/?",
		"https://example.com/pbssr/#top",
		"https://example.com/pbssr/#",
		"https://user:pass@example.com/pbssr/",
		"https://example.com/%61/",
		"https://example.com/a%2Fb/",
		"https://example.com/pbssr%2F",
		"https://example.com/a\\b/",
		"https://example.com/pbssr//",
		"https://example.com/pbssr/./",
		"https://example.com/a/../b/",
		"https://example.com/pbssr/ ",
		"https://example.com/pbssr/\x00",
	} {
		if _, _, err := parseBaseURL(bad); err == nil {
			t.Errorf("expected error for base URL %q", bad)
		}
	}
}

func TestRunRejectsUnexpectedArgs(t *testing.T) {
	var stderr bytes.Buffer
	for _, args := range [][]string{{}, {"unknown"}, {"serve", "extra"}, {"export", "extra"}} {
		if err := run(context.Background(), args, &stderr); err == nil {
			t.Errorf("accepted unexpected arguments %v", args)
		}
	}
}

func TestRunRejectsEmptyOutFlag(t *testing.T) {
	for _, args := range [][]string{{"export", "-out", ""}, {"export", "-out="}} {
		var stderr bytes.Buffer
		err := run(context.Background(), args, &stderr)
		if err == nil || !strings.Contains(err.Error(), "-out must not be empty") {
			t.Errorf("run(%v) = %v, want empty output error", args, err)
		}
	}
}
