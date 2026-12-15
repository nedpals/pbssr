package emaildelivery_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
	emaildelivery "github.com/nedpals/playground/pbssr/examples/email-delivery"
	"github.com/resend/resend-go/v3"
)

type recordedResendCall struct {
	Method        string
	URL           string
	Authorization string
	ContentType   string
	Body          map[string]any
}

type fakeResendTransport struct {
	mu     sync.Mutex
	calls  []recordedResendCall
	status int
	body   string
	err    error
}

func (f *fakeResendTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body == nil {
		return nil, errors.New("resend test transport: nil request body")
	}
	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}

	f.mu.Lock()
	f.calls = append(f.calls, recordedResendCall{
		Method:        req.Method,
		URL:           req.URL.String(),
		Authorization: req.Header.Get("Authorization"),
		ContentType:   req.Header.Get("Content-Type"),
		Body:          decoded,
	})
	status := f.status
	if status == 0 {
		status = http.StatusOK
	}
	body := f.body
	if body == "" {
		body = `{"id":"email_123"}`
	}
	transportErr := f.err
	f.mu.Unlock()

	if transportErr != nil {
		return nil, transportErr
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func (f *fakeResendTransport) Calls() []recordedResendCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedResendCall(nil), f.calls...)
}

func newFakeResendClient(t *testing.T, transport *fakeResendTransport) *resend.Client {
	t.Helper()
	client := resend.NewCustomClient(&http.Client{Transport: transport}, "re_test_key")
	base, err := url.Parse("https://resend.test/")
	if err != nil {
		t.Fatal(err)
	}
	client.BaseURL = base
	return client
}

func renderAndSendResend(ctx context.Context, r *email.Renderer, client *resend.Client, templateName string, props any) error {
	msg, err := r.Render(ctx, templateName, props)
	if err != nil {
		return err
	}
	_, err = emaildelivery.SendResend(ctx, client, fixtureFrom, "member@example.test", "Your Davao Café verification code", msg)
	return err
}

func TestResendFakeTransportFieldMappingAndErrors(t *testing.T) {
	r := newFixtureRenderer(t)
	ctx := emailtest.Context(t)
	transport := &fakeResendTransport{}
	client := newFakeResendClient(t, transport)

	rendered := renderWelcome(t, r)
	response, err := emaildelivery.SendResend(ctx, client, fixtureFrom, "member@example.test", "Fallback subject", rendered)
	if err != nil {
		t.Fatalf("SendResend: %v", err)
	}
	if response.Id != "email_123" {
		t.Fatalf("response Id = %q, want email_123", response.Id)
	}
	calls := transport.Calls()
	if len(calls) != 1 {
		t.Fatalf("Resend calls = %d, want 1", len(calls))
	}
	call := calls[0]
	if call.Method != http.MethodPost || call.URL != "https://resend.test/emails" {
		t.Fatalf("request = %s %s", call.Method, call.URL)
	}
	if call.Authorization != "Bearer re_test_key" || call.ContentType != "application/json" {
		t.Fatalf("headers = auth %q content-type %q", call.Authorization, call.ContentType)
	}
	if call.Body["from"] != fixtureFrom {
		t.Fatalf("from = %v", call.Body["from"])
	}
	recipients, ok := call.Body["to"].([]any)
	if !ok || len(recipients) != 1 || recipients[0] != "member@example.test" {
		t.Fatalf("to = %#v", call.Body["to"])
	}
	mapped := email.Message{
		Subject: call.Body["subject"].(string),
		HTML:    call.Body["html"].(string),
		Text:    call.Body["text"].(string),
	}
	if mapped.Subject != rendered.Subject || mapped.HTML != rendered.HTML || mapped.Text != rendered.Text {
		t.Fatalf("Resend mapping changed rendered message:\n%+v", mapped)
	}
	requireRoundTrippedMessage(t, mapped)

	// Application-owned subject fallback when a template omits Subject.
	beforeRenders := r.Stats().TotalRenders
	if err := renderAndSendResend(ctx, r, client, "no-subject", map[string]any{"code": "424242"}); err != nil {
		t.Fatalf("renderAndSendResend(no-subject): %v", err)
	}
	calls = transport.Calls()
	if len(calls) != 2 || calls[1].Body["subject"] != "Your Davao Café verification code" {
		t.Fatalf("fallback call = %+v", calls)
	}
	if delta := r.Stats().TotalRenders - beforeRenders; delta != 1 {
		t.Fatalf("renders = %d, want 1", delta)
	}

	// Renderer errors prevent delivery.
	beforeCalls := len(transport.Calls())
	err = renderAndSendResend(ctx, r, client, "missing-template", nil)
	if !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("missing template err = %v, want email.ErrTemplateNotFound", err)
	}
	if len(transport.Calls()) != beforeCalls {
		t.Fatal("renderer error reached Resend transport")
	}

	// API delivery errors propagate without rerendering.
	transport.mu.Lock()
	transport.status = http.StatusInternalServerError
	transport.body = `{"message":"upstream unavailable"}`
	transport.mu.Unlock()
	beforeCalls = len(transport.Calls())
	beforeRenders = r.Stats().TotalRenders
	err = renderAndSendResend(ctx, r, client, "no-subject", map[string]any{"code": "555555"})
	if err == nil || !strings.Contains(err.Error(), "upstream unavailable") {
		t.Fatalf("API error = %v, want upstream unavailable", err)
	}
	if len(transport.Calls()) != beforeCalls+1 {
		t.Fatalf("transport calls after API error = %d, want %d", len(transport.Calls()), beforeCalls+1)
	}
	if delta := r.Stats().TotalRenders - beforeRenders; delta != 1 {
		t.Fatalf("renders during API error = %d, want 1 (no rerender)", delta)
	}

	// Network transport errors propagate without rerendering.
	transportErr := errors.New("network disabled in test")
	transport.mu.Lock()
	transport.status = 0
	transport.body = ""
	transport.err = transportErr
	transport.mu.Unlock()
	beforeCalls = len(transport.Calls())
	beforeRenders = r.Stats().TotalRenders
	err = renderAndSendResend(ctx, r, client, "no-subject", map[string]any{"code": "666666"})
	if !errors.Is(err, transportErr) {
		t.Fatalf("transport error = %v, want %v", err, transportErr)
	}
	if len(transport.Calls()) != beforeCalls+1 {
		t.Fatalf("transport calls after network error = %d, want %d", len(transport.Calls()), beforeCalls+1)
	}
	if delta := r.Stats().TotalRenders - beforeRenders; delta != 1 {
		t.Fatalf("renders during network error = %d, want 1 (no rerender)", delta)
	}
}
