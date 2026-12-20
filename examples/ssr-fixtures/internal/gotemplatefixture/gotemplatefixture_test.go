package gotemplatefixture

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
)

func TestRenderMatchesFixtureSemantics(t *testing.T) {
	renderer, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	for _, charset := range []string{"ascii", "escape"} {
		for _, page := range matched.PageCases {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/render?"+matched.Query("go-template", page, charset), nil)
			body, err := renderer.Render(req)
			if err != nil {
				t.Fatalf("%s/%s render: %v", page.Name, charset, err)
			}
			if _, err := matched.Verify(string(body), "go-template", page, charset); err != nil {
				t.Fatalf("%s/%s verify: %v", page.Name, charset, err)
			}
		}
	}
}
