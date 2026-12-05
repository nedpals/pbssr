// pbssr-check smoke-tests a trusted SSR bundle in Goja before deployment.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/nedpals/playground/pbssr"
)

func check(ctx context.Context, bundle, requestURL string, wantStatus int, output io.Writer) error {
	parsed, err := url.Parse(requestURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return fmt.Errorf("url must be an absolute HTTP or HTTPS URL without credentials")
	}
	renderer := pbssr.New(pbssr.Config{BundlePath: bundle, FixedBundle: true, MaxConcurrent: 1, PoolSize: 1, MaxResponseBodyBytes: 1 << 20, MaxFetchCount: 4})
	defer renderer.Close()
	req, err := http.NewRequestWithContext(ctx, "GET", requestURL, nil)
	if err != nil {
		return err
	}
	response, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: parsed.Scheme + "://" + parsed.Host, Context: map[string]any{}})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != wantStatus {
		return fmt.Errorf("unexpected HTTP status %d (wanted %d)", response.StatusCode, wantStatus)
	}
	fmt.Fprintf(output, "PASS: Goja rendered HTTP %d (%d bytes)\n", response.StatusCode, response.ContentLength)
	return nil
}

func main() {
	bundle := flag.String("bundle", "dist/server/entry-server.cjs", "trusted bundle to execute")
	requestURL := flag.String("url", "http://127.0.0.1/", "GET URL for a route that does not need backend subrequests")
	status := flag.Int("status", 200, "expected response status")
	timeout := flag.Duration("timeout", 3*time.Second, "maximum render duration")
	flag.Parse()
	if *timeout <= 0 {
		fmt.Fprintln(os.Stderr, "timeout must be positive")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if err := check(ctx, *bundle, *requestURL, *status, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}
