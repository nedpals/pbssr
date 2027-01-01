package prerender_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"testing/fstest"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/prerender"
)

func ExampleGenerate() {
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: "/pbssr",
		PublicFS: fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
			"server/ssr/entry.cjs": {Data: []byte(`globalThis.__SSR__ = {
  fetch(req, ctx) {
    const html = ctx.template.replace('<!--ssr-->', new URL(req.url).pathname);
    return new Response(html, {
      status: 200,
      headers: { 'content-type': 'text/html', 'cache-control': 'public, max-age=60' },
    });
  }
};`)},
			"client/index.html":    {Data: []byte(`<html><body><!--ssr--></body></html>`)},
			"client/assets/app.js": {Data: []byte(`console.log("ok")`)},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer site.Close()

	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	err = prerender.Generate(context.Background(), site, prerender.GenerateOptions{
		BaseURL: "https://example.com/pbssr/",
		Routes:  []string{"/", "/about/"},
	}, func(name string, body io.Reader) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, body)
		return err
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		log.Fatal(err)
	}

	zr, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		log.Fatal(err)
	}
	for _, f := range zr.File {
		fmt.Println(f.Name)
	}
	// Output:
	// index.html
	// about/index.html
	// assets/app.js
}
