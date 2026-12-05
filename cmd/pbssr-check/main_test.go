package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckExercisesBundleContract(t *testing.T) {
	for _, test := range []struct{ name, source, want string }{
		{"response", `globalThis.__PB_SSR__={fetch(){return new Response('ok')}};`, ""},
		{"invalid-response", `globalThis.__PB_SSR__={fetch(){return {status:200}}};`, "must return a Response"},
		{"wrong-status", `globalThis.__PB_SSR__={fetch(){return new Response('missing',{status:404})}};`, "unexpected HTTP status 404"},
		{"runaway", `globalThis.__PB_SSR__={fetch(){while(true){}}};`, "deadline exceeded"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bundle := filepath.Join(t.TempDir(), "entry.js")
			if err := os.WriteFile(bundle, []byte(test.source), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			var output bytes.Buffer
			err := check(ctx, bundle, "http://example.test/health", 200, &output)
			if test.want == "" {
				if err != nil || !strings.Contains(output.String(), "PASS:") {
					t.Fatalf("%v %s", err, &output)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error=%v want=%s", err, test.want)
			}
		})
	}
}
