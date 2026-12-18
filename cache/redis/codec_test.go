package redis

import (
	"bytes"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
)

func TestCodecRoundTripAndDefensiveCopy(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	rec := pbssr.CacheRecord{
		StatusCode:    200,
		Status:        "200 OK",
		Header:        http.Header{"Content-Type": {"text/html; charset=utf-8"}, "X-Multi": {"a", "b"}},
		Body:          []byte("<html>hello</html>"),
		ContentLength: 18,
		FreshUntil:    now.Add(30 * time.Second),
		StaleUntil:    now.Add(60 * time.Second),
	}

	encoded, err := encodeRecord(rec, defaultMaxBytes)
	if err != nil {
		t.Fatalf("encodeRecord: %v", err)
	}
	decoded, err := decodeRecord(encoded, defaultMaxBytes)
	if err != nil {
		t.Fatalf("decodeRecord: %v", err)
	}

	if decoded.StatusCode != rec.StatusCode || decoded.Status != rec.Status || decoded.ContentLength != rec.ContentLength {
		t.Fatalf("decoded metadata mismatch: %+v vs %+v", decoded, rec)
	}
	if !bytes.Equal(decoded.Body, rec.Body) {
		t.Fatalf("decoded body = %q, want %q", decoded.Body, rec.Body)
	}
	if !decoded.FreshUntil.Equal(rec.FreshUntil) || !decoded.StaleUntil.Equal(rec.StaleUntil) {
		t.Fatalf("decoded timestamps mismatch")
	}
	if got := decoded.Header.Values("X-Multi"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("decoded header X-Multi = %v", got)
	}

	// Mutating encoded buffer must not mutate decoded.Body.
	encoded[len(encoded)-1] ^= 0xff
	if !bytes.Equal(decoded.Body, rec.Body) {
		t.Fatal("decoded.Body aliased encoded slice")
	}
}

func TestCodecRejectsCorruptAndOversizedPayloads(t *testing.T) {
	now := time.Now().UTC()
	valid := pbssr.CacheRecord{
		StatusCode: 200,
		Body:       []byte("hello"),
		FreshUntil: now.Add(time.Minute),
		StaleUntil: now.Add(time.Minute),
	}
	encoded, err := encodeRecord(valid, defaultMaxBytes)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		data    []byte
		maxSize int
		wantErr error
	}{
		{name: "empty", data: nil, maxSize: defaultMaxBytes, wantErr: ErrCorruptRecord},
		{name: "wrong_magic", data: []byte("XXXX\x01abc"), maxSize: defaultMaxBytes, wantErr: ErrCorruptRecord},
		{name: "wrong_version", data: []byte("PBSC\x02abc"), maxSize: defaultMaxBytes, wantErr: ErrCorruptRecord},
		{name: "truncated", data: encoded[:len(encoded)-3], maxSize: defaultMaxBytes, wantErr: ErrCorruptRecord},
		{name: "trailing_garbage", data: append(bytes.Clone(encoded), 0x00), maxSize: defaultMaxBytes, wantErr: ErrCorruptRecord},
		{name: "oversized", data: encoded, maxSize: len(encoded) - 1, wantErr: ErrRecordTooLarge},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeRecord(tc.data, tc.maxSize)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("decodeRecord(%s) = %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}
}
