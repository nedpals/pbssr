package cachebench

import (
	"bytes"
	"strings"
	"testing"
)

func TestDocument(t *testing.T) {
	document := Document()
	if len(document) != 489913 {
		t.Fatalf("document bytes = %d, want 489913", len(document))
	}
	if got := bytes.Count(document, []byte("data-item-id=")); got != 1000 {
		t.Fatalf("document items = %d, want 1000", got)
	}
	if !strings.Contains(string(document), `id="__PB_SSR_DATA__"`) {
		t.Fatal("document missing bootstrap script")
	}
	source := BundleSource()
	if !strings.Contains(source, "new Response(body") || len(source) <= len(document) {
		t.Fatal("bundle source does not embed the document")
	}
}
