// pbssr-check smoke-tests a trusted SSR bundle in Goja before deployment.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/nedpals/playground/pbssr"
)

type checkOptions struct {
	dir        string
	bundle     string
	template   string
	requestURL string
	wantStatus int
	output     io.Writer
}

func resolveBundleAndContext(opts checkOptions) (bundlePath, globalName string, ctxData map[string]any, err error) {
	ctxData = map[string]any{}
	var templatePath string
	templateRequired := opts.template != ""

	if opts.dir != "" {
		fsys := os.DirFS(opts.dir)
		manifest, mErr := pbssr.LoadBuildManifest(fsys)
		if mErr != nil && !errors.Is(mErr, fs.ErrNotExist) {
			return "", "", nil, mErr
		}
		if manifest != nil {
			bundlePath = filepath.Join(opts.dir, filepath.FromSlash(manifest.Entry))
			globalName = manifest.GlobalName
			templatePath = filepath.Join(opts.dir, filepath.FromSlash(manifest.Template))
			templateRequired = true
		} else {
			bundlePath = filepath.Join(opts.dir, "server", "entry-server.cjs")
			if _, sErr := os.Stat(filepath.Join(opts.dir, "client", "index.html")); sErr == nil {
				templatePath = filepath.Join(opts.dir, "client", "index.html")
			} else {
				templatePath = filepath.Join(opts.dir, "index.html")
			}
		}
	} else {
		bundlePath = opts.bundle
		if bundlePath == "" {
			bundlePath = filepath.Join("dist", "server", "entry-server.cjs")
		}
		bundleDir := filepath.Dir(bundlePath)
		parentDir := filepath.Dir(bundleDir)
		if manifest, mErr := pbssr.LoadBuildManifest(os.DirFS(parentDir)); mErr == nil {
			globalName = manifest.GlobalName
			templatePath = filepath.Join(parentDir, filepath.FromSlash(manifest.Template))
		} else if _, sErr := os.Stat(filepath.Join(bundleDir, "index.html")); sErr == nil {
			templatePath = filepath.Join(bundleDir, "index.html")
		} else if _, sErr := os.Stat(filepath.Join(parentDir, "client", "index.html")); sErr == nil {
			templatePath = filepath.Join(parentDir, "client", "index.html")
		} else if _, sErr := os.Stat(filepath.Join(parentDir, "index.html")); sErr == nil {
			templatePath = filepath.Join(parentDir, "index.html")
		}
	}

	if opts.bundle != "" {
		bundlePath = opts.bundle
	}
	if opts.template != "" {
		templatePath = opts.template
	}

	if templatePath != "" {
		tplBytes, rErr := os.ReadFile(templatePath)
		if rErr != nil {
			if templateRequired || !errors.Is(rErr, fs.ErrNotExist) {
				return "", "", nil, fmt.Errorf("read template %q: %w", templatePath, rErr)
			}
		} else {
			ctxData["template"] = string(tplBytes)
		}
	}
	return bundlePath, globalName, ctxData, nil
}

func check(ctx context.Context, opts checkOptions) error {
	parsed, err := url.Parse(opts.requestURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return fmt.Errorf("url must be an absolute HTTP or HTTPS URL without credentials")
	}
	bundlePath, globalName, ctxData, err := resolveBundleAndContext(opts)
	if err != nil {
		return err
	}
	renderer := pbssr.New(pbssr.Config{
		BundlePath:           bundlePath,
		GlobalName:           globalName,
		FixedBundle:          true,
		MaxConcurrent:        1,
		PoolSize:             1,
		MaxResponseBodyBytes: 1 << 20,
		MaxFetchCount:        4,
	})
	defer renderer.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.requestURL, nil)
	if err != nil {
		return err
	}
	response, err := renderer.Fetch(req, pbssr.FetchOptions{
		Origin:  parsed.Scheme + "://" + parsed.Host,
		Context: ctxData,
	})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != opts.wantStatus {
		return fmt.Errorf("unexpected HTTP status %d (wanted %d)", response.StatusCode, opts.wantStatus)
	}
	fmt.Fprintf(opts.output, "PASS: Goja rendered HTTP %d (%d bytes)\n", response.StatusCode, response.ContentLength)
	return nil
}

func main() {
	dir := flag.String("dir", "", "build directory containing server/pbssr-manifest.json")
	bundle := flag.String("bundle", "", "trusted bundle to execute (defaults to manifest entry or dist/server/entry-server.cjs)")
	template := flag.String("template", "", "HTML template file to pass as context.template")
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
	err := check(ctx, checkOptions{
		dir:        *dir,
		bundle:     *bundle,
		template:   *template,
		requestURL: *requestURL,
		wantStatus: *status,
		output:     os.Stdout,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}
