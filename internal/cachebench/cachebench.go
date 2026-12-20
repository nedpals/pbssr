// Package cachebench provides the shared large HTML document used by the core
// and Redis cache hit benchmarks.
package cachebench

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"io"
	"sync"
)

// The document is a capture of the shared plain SSR fixture output for 1,000
// ASCII items (489,913 bytes), stored compressed to keep the repository small.
//
//go:embed testdata/large-page.html.gz
var compressedDocument []byte

var (
	documentOnce sync.Once
	document     []byte
)

// Document returns the immutable 1,000-item catalog HTML used for large-body
// cache measurements.
func Document() []byte {
	documentOnce.Do(func() {
		reader, err := gzip.NewReader(bytes.NewReader(compressedDocument))
		if err != nil {
			panic("cachebench: open embedded document: " + err.Error())
		}
		defer reader.Close()
		raw, err := io.ReadAll(reader)
		if err != nil {
			panic("cachebench: read embedded document: " + err.Error())
		}
		document = raw
	})
	return document
}

// BundleSource returns a PBSSR fixture bundle source that serves Document as
// the cached response body.
func BundleSource() string {
	documentJSON, err := json.Marshal(string(Document()))
	if err != nil {
		panic("cachebench: encode document: " + err.Error())
	}
	return "globalThis.__PB_SSR__ = { fetch() { const body = " + string(documentJSON) +
		"; return new Response(body, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } }); } };"
}
