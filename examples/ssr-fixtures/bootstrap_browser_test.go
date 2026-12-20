package ssrfixtures_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr"
)

const bootstrapBrowserNonce = "pbssr-bootstrap-browser"

const bootstrapBrowserHydrateScript = `(async () => {
  const rawScript = document.getElementById('__PB_SSR_DATA__');
  try {
    const result = await window.__PBSSR_MOUNT_DOCUMENT__({
      mode: 'hydrate',
      parse(raw) {
        const parsed = JSON.parse(raw);
        if (!parsed || !Array.isArray(parsed.items)) throw new Error('missing items snapshot');
        return parsed;
      },
      prepare(parsed) {
        window.__PREPARED_ITEMS__ = parsed.items.length;
      },
      hydrate(root, parsed) {
        const main = root.querySelector('main');
        if (!main) throw new Error('missing server main');
        const rows = Array.from(main.querySelectorAll('li[data-item-id]'));
        const domIds = rows.map((row) => row.getAttribute('data-item-id'));
        const stateIds = parsed.items.map((item) => String(item.id));
        if (JSON.stringify(domIds) !== JSON.stringify(stateIds)) throw new Error('SSR ids mismatch');
        if (!rows.every((row, i) => row.querySelector('h2')?.textContent === parsed.items[i].title)) {
          throw new Error('SSR titles mismatch');
        }
        if (main.getAttribute('data-total') !== String(parsed.total)) throw new Error('SSR total mismatch');
        if (main.getAttribute('data-generated-at') !== parsed.generatedAt) throw new Error('SSR generatedAt mismatch');
        window.__PB_SSR_MAIN__ = main;
        window.__HYDRATED__ = {
          items: parsed.items.length,
          total: parsed.total,
          generatedAt: parsed.generatedAt,
          firstTitle: parsed.items[0]?.title ?? null,
          scriptId: rawScript?.id ?? null,
          scriptType: rawScript?.getAttribute('type') ?? null,
          bootstrapScriptCount: document.querySelectorAll('script[type="application/json"]').length,
          bodyImages: document.querySelectorAll('img').length,
          preparedItems: window.__PREPARED_ITEMS__ ?? null,
        };
        main.addEventListener('click', () => {
          main.setAttribute('data-clicks', String(Number(main.getAttribute('data-clicks') ?? '0') + 1));
        });
        return 'hydrated';
      },
      render() {
        throw new Error('unexpected client render');
      },
    });
    window.__MOUNT_RESULT__ = result;
  } catch (error) {
    window.__HYDRATION_ERROR__ = String((error && error.stack) || error);
  } finally {
    window.__HYDRATION_DONE__ = true;
  }
})();`

func TestBootstrapBrowserHydration(t *testing.T) {
	if os.Getenv("PBSSR_VERIFY_BROWSER") != "1" {
		t.Skip("set PBSSR_VERIFY_BROWSER=1 and install Playwright Chromium")
	}
	ensureBuilt(t)

	escaping20Raw := mustMarshalProfilePayloadNoEscapeHTML(t, buildEscapingProfilePayload(items1000SmallCount))
	escaping1000Raw := mustMarshalProfilePayloadNoEscapeHTML(t, buildEscapingProfilePayload(items1000Count))
	react := newItems1000RendererForBundle(escaping20Raw, items1000BundlePath)
	t.Cleanup(func() { _ = react.Close() })
	paginated := newItems1000RendererForBundle(escaping1000Raw, items1000PlainBundlePath)
	t.Cleanup(func() { _ = paginated.Close() })

	hydrateBundle, err := os.ReadFile("dist/bootstrap-hydrate.cjs")
	if err != nil {
		t.Fatalf("read bootstrap hydrate bundle: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/bootstrap-hydrate.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			_, _ = w.Write(hydrateBundle)
			return
		}
		var renderer *pbssr.Renderer
		switch req.URL.Path {
		case "/render/react":
			renderer = react
		case "/render-paginated/plain":
			renderer = paginated
		default:
			http.NotFound(w, req)
			return
		}
		res, err := renderer.Fetch(req, pbssr.FetchOptions{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		body, readErr := io.ReadAll(res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK {
			http.Error(w, fmt.Sprintf("render failed: status=%d readErr=%v closeErr=%v", res.StatusCode, readErr, closeErr), http.StatusInternalServerError)
			return
		}
		injection := fmt.Sprintf(
			`<script src="/bootstrap-hydrate.js" nonce="%s"></script><script nonce="%s">%s</script>`,
			bootstrapBrowserNonce, bootstrapBrowserNonce, bootstrapBrowserHydrateScript,
		)
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.Header().Set("Content-Security-Policy", fmt.Sprintf(
			"default-src 'self'; script-src 'self' 'nonce-%s'; base-uri 'none'; object-src 'none'",
			bootstrapBrowserNonce,
		))
		w.WriteHeader(res.StatusCode)
		_, _ = io.WriteString(w, strings.Replace(string(body), "</body>", injection+"\n</body>", 1))
	}))
	t.Cleanup(server.Close)

	cmd := exec.CommandContext(t.Context(), "node", "testdata/bootstrap-browser.mjs", server.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bootstrap browser checks: %v\n%s", err, out)
	}
	t.Log(string(out))
}
