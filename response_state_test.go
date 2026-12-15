package pbssr

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type minimalResponseWriter struct {
	header http.Header
	status []int
	body   []byte
}

func (w *minimalResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *minimalResponseWriter) WriteHeader(status int) {
	w.status = append(w.status, status)
}

func (w *minimalResponseWriter) Write(body []byte) (int, error) {
	w.body = append(w.body, body...)
	return len(body), nil
}

type unwrapResponseWriter struct {
	http.ResponseWriter
}

func (w unwrapResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func TestResponseTrackerCommitmentTransitions(t *testing.T) {
	t.Run("new tracker is open", func(t *testing.T) {
		tracker := &responseTracker{ResponseWriter: &minimalResponseWriter{}}
		if tracker.Written() || responseCommitted(tracker) {
			t.Fatal("new response tracker must be open")
		}
	})

	t.Run("informational status stays open until final status", func(t *testing.T) {
		raw := &minimalResponseWriter{}
		tracker := &responseTracker{ResponseWriter: raw}
		tracker.WriteHeader(http.StatusEarlyHints)
		tracker.WriteHeader(http.StatusContinue)
		if tracker.Written() {
			t.Fatal("informational statuses must not commit the response")
		}
		tracker.WriteHeader(http.StatusOK)
		if !tracker.Written() {
			t.Fatal("final status must commit the response")
		}
		if len(raw.status) != 3 {
			t.Fatalf("statuses = %v, want 3 writes", raw.status)
		}
	})

	t.Run("switching protocols and body writes commit", func(t *testing.T) {
		switching := &responseTracker{ResponseWriter: &minimalResponseWriter{}}
		switching.WriteHeader(http.StatusSwitchingProtocols)
		if !switching.Written() {
			t.Fatal("101 Switching Protocols must commit")
		}

		body := &responseTracker{ResponseWriter: &minimalResponseWriter{}}
		if _, err := body.Write([]byte("chunk")); err != nil {
			t.Fatal(err)
		}
		if !body.Written() {
			t.Fatal("Write must commit")
		}
	})

	t.Run("flush commits only when supported", func(t *testing.T) {
		unsupported := &responseTracker{ResponseWriter: &minimalResponseWriter{}}
		if err := unsupported.FlushError(); !errors.Is(err, http.ErrNotSupported) || unsupported.Written() {
			t.Fatalf("unsupported flush: err=%v committed=%v", err, unsupported.Written())
		}

		supported := &responseTracker{ResponseWriter: httptest.NewRecorder()}
		if err := supported.FlushError(); err != nil || !supported.Written() {
			t.Fatalf("supported flush: err=%v committed=%v", err, supported.Written())
		}
	})

	t.Run("responseCommitted unwraps wrappers", func(t *testing.T) {
		tracker := &responseTracker{ResponseWriter: &minimalResponseWriter{}}
		wrapped := unwrapResponseWriter{ResponseWriter: tracker}
		if responseCommitted(wrapped) {
			t.Fatal("open wrapped tracker reported committed")
		}
		tracker.WriteHeader(http.StatusNoContent)
		if !responseCommitted(wrapped) {
			t.Fatal("committed wrapped tracker not detected")
		}
	})
}
