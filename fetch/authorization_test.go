package fetch_test

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

const authorizationBundle = `
	globalThis.__PB_SSR__ = {
		async request(url, init) {
			try {
				const res = await fetch(url, init);
				return String(res.status) + ":" + await res.text();
			} catch (e) {
				if (e instanceof TypeError) return "denied";
				throw e;
			}
		}
	};
`

func TestFetchRequiresSpecificPermission(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		method   string
		config   fetch.Config
		want     string
		dispatch int
	}{
		{name: "handler alone", target: "/items", method: "GET", want: "denied"},
		{name: "route permission alone", target: "/items", method: "GET",
			config: fetch.Config{AllowFetch: allowFixtureRoutes("GET /items")}, want: "denied"},
		{name: "allowed handler", target: "/items", method: "GET",
			config: fetch.Config{AllowFetch: allowFixtureRoutes("GET /items")}, want: "204:", dispatch: 1},
		{name: "method must match", target: "/items", method: "POST",
			config: fetch.Config{AllowFetch: allowFixtureRoutes("GET /items")}, want: "denied"},
		{name: "transport alone", target: "https://api.example/items", method: "GET", want: "denied"},
		{name: "allowed transport", target: "https://api.example/items", method: "GET",
			config: fetch.Config{AllowOutboundFetch: allowFixtureRoutes("GET /items")}, want: "204:", dispatch: 1},
		{name: "disable takes precedence", target: "https://api.example/items", method: "GET",
			config: fetch.Config{DisableOutboundFetch: true}, want: "denied"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var dispatched int
			cfg := test.config
			if test.name != "route permission alone" {
				cfg.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					dispatched++
					if !fetch.IsSubrequest(r) {
						t.Error("missing internal context marker")
					}
					w.WriteHeader(http.StatusNoContent)
				})
			}
			if cfg.DisableOutboundFetch {
				cfg.AllowOutboundFetch = func(*http.Request) bool {
					t.Error("disable should take precedence over the outbound policy")
					return true
				}
			}
			cfg.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				dispatched++
				if fetch.IsSubrequest(r) {
					t.Error("outbound request carried the internal marker")
				}
				return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
			})
			rt := newTestRuntime(t, authorizationBundle, cfg)
			got, err := runtime.Call[string](rt, t.Context(), "request", test.target, map[string]string{"method": test.method})
			if err != nil || got != test.want || dispatched != test.dispatch {
				t.Fatalf("request got %q, dispatched %d, err=%v. Want %q, dispatched %d", got, dispatched, err, test.want, test.dispatch)
			}
		})
	}
}

func TestFetchNormalizesTargetsBeforePolicy(t *testing.T) {
	origin, err := fetch.ParseOrigin("HTTPS://APP.Example:0443")
	if err != nil {
		t.Fatal(err)
	}
	ctx := fetch.WithRequest(t.Context(), fetch.RequestScope{Location: origin})
	var policyTargets []string
	rt := newTestRuntime(t, authorizationBundle, fetch.Config{
		AllowFetch: func(r *http.Request) bool {
			policyTargets = append(policyTargets, r.Method+" "+r.URL.String())
			return r.Host == "app.example" && r.URL.Path == "/items"
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, r.RequestURI)
		}),
		AllowOutboundFetch: func(r *http.Request) bool {
			policyTargets = append(policyTargets, r.Method+" "+r.URL.String())
			return r.URL.Host == "api.example:8443" && r.URL.Path == "/items"
		},
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(r.URL.String()))}, nil
		}),
	})
	for _, test := range []struct{ target, want string }{
		{"HTTPS://APP.EXAMPLE:443/catalog/../items?q=tea#preview", "200:/items?q=tea"},
		{"https://API.example:08443/items#preview", "200:https://api.example:8443/items"},
		{"https://app.example", "denied"},
		{"https://app.example./items", "denied"},
		{"https://app.example:8443/items", "denied"},
		{"https://user@app.example/items", "denied"},
		{"https://app.example:/items", "denied"},
		{"https://app.example:65536/items", "denied"},
		{"https://app.example/items?q=iced tea", "denied"},
		{"/catalog%2Fitem", "denied"},
		{"/catalog/%2E/items", "denied"},
		{"/catalog//items", "denied"},
		{"mailto:team@example.test", "denied"},
	} {
		got, err := runtime.Call[string](rt, ctx, "request", test.target)
		if err != nil || got != test.want {
			t.Errorf("request %q got %q, err=%v. Want %q", test.target, got, err, test.want)
		}
	}
	want := []string{
		"GET https://app.example/items?q=tea",
		"GET https://api.example:8443/items",
		"GET https://app.example/",
		"GET https://app.example./items",
		"GET https://app.example:8443/items",
	}
	if !reflect.DeepEqual(policyTargets, want) {
		t.Fatalf("policy saw %v, want %v", policyTargets, want)
	}
}

func TestFetchRedirectPermissionsAndCredentialScope(t *testing.T) {
	type identityKey struct{}
	origin, err := fetch.ParseOrigin("https://app.example")
	if err != nil {
		t.Fatal(err)
	}
	ctx := fetch.WithRequest(context.WithValue(t.Context(), identityKey{}, "host identity"), fetch.RequestScope{
		Location: origin,
		SubrequestHeaders: http.Header{
			"Cookie":    {"session=fixture"},
			"X-Account": {"host account"},
		},
	})

	const start = "https://app.example/start"
	const same = "https://app.example/next"
	const external = "https://api.example/return"
	const denied = "https://denied.example/items"
	const final = "https://app.example/account"

	var policies, dispatched []string
	rt := newTestRuntime(t, authorizationBundle, fetch.Config{
		AllowJSCredentials: true,
		AllowFetch: func(r *http.Request) bool {
			policies = append(policies, r.Method+" "+r.URL.String())
			return r.Method == http.MethodPost && r.URL.String() == start ||
				r.Method == http.MethodGet && (r.URL.String() == same || r.URL.String() == final)
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dispatched = append(dispatched, r.URL.String())
			switch r.URL.String() {
			case start, same:
				if r.Header.Get("Cookie") != "session=fixture" || r.Header.Get("X-Account") != "host account" ||
					r.Header.Get("Authorization") != "Bearer fixture" || r.Context().Value(identityKey{}) != "host identity" {
					t.Errorf("wrong credentials on same-origin request: %v", r.Header)
				}
				if r.URL.String() == start {
					http.Redirect(w, r, "https://APP.EXAMPLE:443/next", http.StatusSeeOther)
					return
				}
				http.Redirect(w, r, external, http.StatusFound)
			case final:
				if len(r.Header) != 0 || r.Context().Value(identityKey{}) != nil || !fetch.IsSubrequest(r) {
					t.Errorf("unexpected credentials or marker on reentry: %v", r.Header)
				}
				// The normal host middleware still decides if this request is authenticated.
				http.Error(w, "sign in", http.StatusUnauthorized)
			}
		}),
		AllowOutboundFetch: func(r *http.Request) bool {
			policies = append(policies, r.Method+" "+r.URL.String())
			return r.Method == http.MethodGet && r.URL.String() == external
		},
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			dispatched = append(dispatched, r.URL.String())
			if len(r.Header) != 0 || r.Context().Value(identityKey{}) != nil || fetch.IsSubrequest(r) {
				t.Errorf("unexpected credentials or marker on outbound hop: %v", r.Header)
			}
			return &http.Response{StatusCode: http.StatusFound, Body: http.NoBody, Header: http.Header{"Location": {final}}}, nil
		}),
	})
	got, err := runtime.Call[string](rt, ctx, "request", start, map[string]any{
		"method": "POST",
		"body":   "fixture body",
		"headers": map[string]string{
			"Authorization": "Bearer fixture",
			"Cookie":        "session=from-js",
			"X-Account":     "js account",
			"X-API-Key":     "fixture key",
		},
	})
	if err != nil || got != "401:sign in\n" {
		t.Fatalf("redirect returned %q, err=%v", got, err)
	}
	got, err = runtime.Call[string](rt, ctx, "request", denied)
	if err != nil || got != "denied" {
		t.Fatalf("unpermitted outbound request returned %q, err=%v", got, err)
	}

	wantDispatch := []string{start, same, external, final}
	wantPolicy := []string{"POST " + start, "GET " + same, "GET " + external, "GET " + final, "GET " + denied}
	if !reflect.DeepEqual(dispatched, wantDispatch) || !reflect.DeepEqual(policies, wantPolicy) {
		t.Fatalf("dispatched %v, policies %v", dispatched, policies)
	}
}
