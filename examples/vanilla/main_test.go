package main

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestVanillaApp(t *testing.T) {
	app, renderer, err := newApp(false, "http://example.test")
	if err != nil {
		t.Fatal(err)
	}
	defer renderer.Close()
	server := httptest.NewServer(app)
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	payload := `<script>alert('xss')</script> $&`
	response, err := client.PostForm(server.URL+"/messages", url.Values{"message": {payload}})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 303 || response.Header.Get("Location") != "http://example.test/" {
		t.Fatalf("action: %d %v", response.StatusCode, response.Header)
	}
	response, err = client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(body), "&lt;script&gt;") || strings.Contains(string(body), payload) || !strings.Contains(string(body), "$&") {
		t.Fatalf("HTML escaping failed: %s", body)
	}
	for path, want := range map[string]int{"/assets/style.css": 200, "/server/ssr/entry-server.js": 404, "/missing": 404} {
		response, err := client.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("%s: %d", path, response.StatusCode)
		}
	}
}

func TestDevelopmentReloadsServerEntry(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := fs.WalkDir(web, "web", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(path, 0755)
		}
		data, err := web.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(path, data, 0600)
	}); err != nil {
		t.Fatal(err)
	}
	app, renderer, err := newApp(true, "http://example.test")
	if err != nil {
		t.Fatal(err)
	}
	defer renderer.Close()
	fetch := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		return w
	}
	if !strings.Contains(fetch().Body.String(), "without a framework") {
		t.Fatal("initial render missing")
	}
	entry, err := os.ReadFile("web/server/ssr/entry-server.js")
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.ReplaceAll(string(entry), "without a framework", "with live Goja reload")
	if err := os.WriteFile("web/server/ssr/entry-server.js", []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fetch().Body.String(), "with live Goja reload") {
		t.Fatal("server bundle was not reloaded")
	}
	if err := os.WriteFile("web/server/ssr/entry-server.js", []byte("invalid javascript {"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := fetch().Code; got != 500 {
		t.Fatalf("invalid bundle status=%d", got)
	}
	if err := os.WriteFile("web/server/ssr/entry-server.js", entry, 0600); err != nil {
		t.Fatal(err)
	}
	if got := fetch(); got.Code != 200 || !strings.Contains(got.Body.String(), "without a framework") {
		t.Fatal("reload did not recover")
	}
}
