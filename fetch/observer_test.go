package fetch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

type safeBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fetchEventCapture struct {
	mu     sync.Mutex
	events []runtime.DecisionEvent
}

func (c *fetchEventCapture) observe(_ context.Context, ev runtime.DecisionEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *fetchEventCapture) snapshot() []runtime.DecisionEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]runtime.DecisionEvent, len(c.events))
	copy(out, c.events)
	return out
}

func (c *fetchEventCapture) has(outcome, reason, targetKind string) bool {
	for _, ev := range c.snapshot() {
		if ev.Event == runtime.EventFetchDecision &&
			ev.Outcome == outcome &&
			ev.Reason == reason &&
			(targetKind == "" || ev.TargetKind == targetKind) {
			return true
		}
	}
	return false
}

func TestFetchObserverDecisions(t *testing.T) {
	var cap fetchEventCapture
	var logBuf safeBuf
	obs := runtime.CombineObservers(cap.observe, runtime.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	inProcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ok":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case "/api/big":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(strings.Repeat("x", 128)))
		case "/api/redir":
			w.Header().Set("Location", "/api/redir")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("fetch-obs.cjs", []byte(`globalThis.__PB_SSR__ = {
			async run(url, init) {
				try {
					const res = await fetch(url, init);
					return { ok: true, status: res.status };
				} catch (err) {
					return { ok: false, err: String(err) };
				}
			},
			async countLimit() {
				const out = [];
				for (let i = 0; i < 4; i++) {
					try {
						const r = await fetch("/api/ok");
						out.push(r.status);
					} catch (e) {
						out.push("err");
					}
				}
				return out;
			}
		};`)),
		Modules: []runtime.Module{
			fetch.New(fetch.Config{
				Handler: inProcHandler,
				AllowFetch: func(r *http.Request) bool {
					return r.URL.Path == "/api/ok" || r.URL.Path == "/api/big" || r.URL.Path == "/api/redir"
				},
				AllowOutboundFetch: func(r *http.Request) bool {
					return r.URL.Host == "allowed.example" || r.URL.Host == "err.example"
				},
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Host == "err.example" {
						return nil, errors.New("upstream connection failed")
					}
					return &http.Response{
						StatusCode: http.StatusCreated,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("created")),
					}, nil
				}),
				MaxFetchCount:         3,
				MaxRequestBodyBytes:   16,
				MaxFetchResponseBytes: 32,
				Observer:              obs,
			}),
		},
	})
	defer rt.Close()

	base, _ := url.Parse("https://app.example/")
	ctx := fetch.WithRequest(context.Background(), fetch.RequestScope{Location: base})

	// 1. In-process allowed
	if _, err := rt.Call(ctx, "run", "/api/ok", nil); err != nil {
		t.Fatal(err)
	}
	if !cap.has("allowed", "policy_allowed", "in_process") {
		t.Fatalf("missing in_process allowed event: %+v", cap.snapshot())
	}

	// 2. In-process denied by policy
	if _, err := rt.Call(ctx, "run", "/api/secret", nil); err != nil {
		t.Fatal(err)
	}
	if !cap.has("denied", "policy_denied", "in_process") {
		t.Fatalf("missing in_process policy_denied event: %+v", cap.snapshot())
	}

	// 3. In-process denied JS credentials
	if _, err := rt.Call(ctx, "run", "/api/ok", map[string]any{"headers": map[string]string{"Cookie": "a=b"}}); err != nil {
		t.Fatal(err)
	}
	if !cap.has("denied", "js_credentials_denied", "in_process") {
		t.Fatalf("missing js_credentials_denied event: %+v", cap.snapshot())
	}

	// 4. Outbound allowed
	if _, err := rt.Call(ctx, "run", "https://allowed.example/items", map[string]any{"method": "POST", "body": "hi"}); err != nil {
		t.Fatal(err)
	}
	if !cap.has("allowed", "policy_allowed", "outbound") {
		t.Fatalf("missing outbound allowed event: %+v", cap.snapshot())
	}

	// 5. Outbound denied by policy
	if _, err := rt.Call(ctx, "run", "https://blocked.example/items", nil); err != nil {
		t.Fatal(err)
	}
	if !cap.has("denied", "policy_denied", "outbound") {
		t.Fatalf("missing outbound policy_denied event: %+v", cap.snapshot())
	}

	// 6. Outbound transport error
	if _, err := rt.Call(ctx, "run", "https://err.example/items", nil); err != nil {
		t.Fatal(err)
	}
	if !cap.has("error", "transport_error", "outbound") {
		t.Fatalf("missing outbound transport_error event: %+v", cap.snapshot())
	}

	// 7. Request body too large
	if _, err := rt.Call(ctx, "run", "/api/ok", map[string]any{"method": "POST", "body": strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	if !cap.has("budget_exceeded", "request_body_too_large", "") {
		t.Fatalf("missing request_body_too_large event: %+v", cap.snapshot())
	}

	// 8. Response body too large
	if _, err := rt.Call(ctx, "run", "/api/big", nil); err != nil {
		t.Fatal(err)
	}
	if !cap.has("budget_exceeded", "response_body_too_large", "in_process") {
		t.Fatalf("missing response_body_too_large event: %+v", cap.snapshot())
	}

	// 9. Redirect error & redirect limit
	if _, err := rt.Call(ctx, "run", "/api/redir", map[string]any{"redirect": "error"}); err != nil {
		t.Fatal(err)
	}
	if !cap.has("denied", "redirect_error", "in_process") {
		t.Fatalf("missing redirect_error event: %+v", cap.snapshot())
	}
	if _, err := rt.Call(ctx, "run", "/api/redir", map[string]any{"redirect": "follow"}); err != nil {
		t.Fatal(err)
	}
	if !cap.has("denied", "redirect_limit", "in_process") {
		t.Fatalf("missing redirect_limit event: %+v", cap.snapshot())
	}

	// 10. MaxFetchCount exceeded
	if _, err := rt.Call(ctx, "countLimit"); err != nil {
		t.Fatal(err)
	}
	if !cap.has("budget_exceeded", "max_fetch_count", "") {
		t.Fatalf("missing max_fetch_count event: %+v", cap.snapshot())
	}

	// 11. Outbound SSRF blocked on default transport + outbound_disabled
	rtSSRF := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("ssrf.cjs", []byte(`globalThis.__PB_SSR__ = {
			async go(u) { try { await fetch(u); } catch (e) {} return true; }
		};`)),
		Modules: []runtime.Module{
			fetch.New(fetch.Config{
				AllowOutboundFetch: func(*http.Request) bool { return true },
				Observer:           obs,
			}),
		},
	})
	defer rtSSRF.Close()
	if _, err := rtSSRF.Call(ctx, "go", "http://169.254.169.254/latest/meta-data"); err != nil {
		t.Fatal(err)
	}
	if !cap.has("denied", "ssrf_blocked", "outbound") {
		t.Fatalf("missing ssrf_blocked event: %+v", cap.snapshot())
	}

	rtDisabled := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("disabled.cjs", []byte(`globalThis.__PB_SSR__ = {
			async go(u) { try { await fetch(u); } catch (e) {} return true; }
		};`)),
		Modules: []runtime.Module{
			fetch.New(fetch.Config{
				DisableOutboundFetch: true,
				AllowOutboundFetch:   func(*http.Request) bool { return true },
				Observer:             obs,
			}),
		},
	})
	defer rtDisabled.Close()
	if _, err := rtDisabled.Call(ctx, "go", "https://allowed.example/x"); err != nil {
		t.Fatal(err)
	}
	if !cap.has("denied", "outbound_disabled", "outbound") {
		t.Fatalf("missing outbound_disabled event: %+v", cap.snapshot())
	}

	// Verify slog JSON output recorded fetch decisions.
	logs := logBuf.String()
	for _, want := range []string{`"event":"fetch_decision"`, `"target_kind":"in_process"`, `"target_kind":"outbound"`, `"outcome":"allowed"`, `"outcome":"denied"`, `"outcome":"budget_exceeded"`, `"outcome":"error"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("slog output missing %s:\n%s", want, logs)
		}
	}
}

func TestFetchObserverRedaction(t *testing.T) {
	var cap fetchEventCapture
	var logBuf safeBuf
	obs := runtime.CombineObservers(cap.observe, runtime.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "sid=SENTINEL_SET_COOKIE")
		w.Header().Set("X-Secret", "SENTINEL_RESP_HEADER")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("SENTINEL_RESP_BODY"))
	})

	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("redact.cjs", []byte(`globalThis.__PB_SSR__ = {
			async run() {
				const calls = [
					["/api/invite/SENTINEL_PATH?invite_token=SENTINEL_INVITE", { method: "POST", headers: { "X-Custom": "SENTINEL_REQ_HDR" }, body: "SENTINEL_REQ_BODY" }],
					["/api/denied/SENTINEL_DENIED?token=SENTINEL_QUERY2", { headers: { "Cookie": "SENTINEL_JS_COOKIE", "Authorization": "Bearer SENTINEL_JS_AUTH" } }],
					["https://SENTINEL_USER:SENTINEL_PASS@evil.example/SENTINEL_OUT?k=SENTINEL_OUT_Q", { method: "SENTINEL_METHOD" }],
					["https://err.example/SENTINEL_ERR_PATH?t=SENTINEL_ERR_Q", { method: "GET" }],
				];
				for (const [u, init] of calls) {
					try { await fetch(u, init); } catch (_) {}
				}
				return true;
			}
		};`)),
		Modules: []runtime.Module{
			fetch.New(fetch.Config{
				Handler: handler,
				AllowFetch: func(r *http.Request) bool {
					return strings.HasPrefix(r.URL.Path, "/api/invite/")
				},
				AllowOutboundFetch: func(r *http.Request) bool {
					return r.URL.Host == "err.example"
				},
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return nil, errors.New("dial failed: SENTINEL_TRANSPORT_ERR")
				}),
				Observer: obs,
			}),
		},
	})
	defer rt.Close()

	base, _ := url.Parse("https://app.example/")
	ctx := fetch.WithRequest(context.Background(), fetch.RequestScope{
		Location: base,
		SubrequestHeaders: http.Header{
			"Cookie":        {"session=SENTINEL_HOST_COOKIE"},
			"Authorization": {"Bearer SENTINEL_HOST_AUTH"},
		},
	})
	if _, err := rt.Call(ctx, "run"); err != nil {
		t.Fatal(err)
	}

	if len(cap.snapshot()) < 4 {
		t.Fatalf("expected at least 4 fetch decision events, got %+v", cap.snapshot())
	}

	eventsJSON, err := json.Marshal(cap.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	combined := string(eventsJSON) + "\n" + logBuf.String()
	for _, sentinel := range []string{
		"SENTINEL_PATH",
		"SENTINEL_INVITE",
		"SENTINEL_REQ_HDR",
		"SENTINEL_REQ_BODY",
		"SENTINEL_RESP_HEADER",
		"SENTINEL_RESP_BODY",
		"SENTINEL_SET_COOKIE",
		"SENTINEL_DENIED",
		"SENTINEL_QUERY2",
		"SENTINEL_JS_COOKIE",
		"SENTINEL_JS_AUTH",
		"SENTINEL_HOST_COOKIE",
		"SENTINEL_HOST_AUTH",
		"SENTINEL_USER",
		"SENTINEL_PASS",
		"SENTINEL_OUT",
		"SENTINEL_OUT_Q",
		"SENTINEL_METHOD",
		"SENTINEL_ERR_PATH",
		"SENTINEL_ERR_Q",
		"SENTINEL_TRANSPORT_ERR",
	} {
		if strings.Contains(combined, sentinel) {
			t.Fatalf("fetch observer or slog leaked %q:\n%s", sentinel, combined)
		}
	}
}
