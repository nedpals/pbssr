package redis

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/nedpals/playground/pbssr"
)

const (
	codecMagic       = "PBSC"
	codecVersion     = byte(1)
	defaultMaxBytes  = 16 << 20 // 16 MiB
	maxHeaderCount   = 256
	maxHeaderNameLen = 8 << 10
	maxHeaderValLen  = 64 << 10
	maxStatusTextLen = 256
)

var (
	// ErrCorruptRecord indicates a CacheRecord failed structural or bounds
	// validation, or a Redis reply had an unexpected shape.
	ErrCorruptRecord = errors.New("pbssr/cache/redis: corrupt cache record")
	// ErrRecordTooLarge indicates an encoded or decoded record exceeds MaxEntryBytes.
	ErrRecordTooLarge = errors.New("pbssr/cache/redis: cache record exceeds MaxEntryBytes")
)

func encodeRecord(rec pbssr.CacheRecord, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	if rec.StatusCode < 100 || rec.StatusCode > 599 {
		return nil, fmt.Errorf("%w: status code %d", ErrCorruptRecord, rec.StatusCode)
	}
	if rec.ContentLength < -1 {
		return nil, fmt.Errorf("%w: content length %d", ErrCorruptRecord, rec.ContentLength)
	}
	if len(rec.Status) > maxStatusTextLen {
		return nil, fmt.Errorf("%w: status text length %d", ErrCorruptRecord, len(rec.Status))
	}
	if rec.FreshUntil.IsZero() || rec.FreshUntil.UnixNano() <= 0 || rec.StaleUntil.Before(rec.FreshUntil) {
		return nil, fmt.Errorf("%w: invalid timestamps", ErrCorruptRecord)
	}
	if len(rec.Body) > maxBytes {
		return nil, fmt.Errorf("%w: body %d > %d", ErrRecordTooLarge, len(rec.Body), maxBytes)
	}

	// Sort header keys for deterministic encoding.
	keys := make([]string, 0, len(rec.Header))
	for k := range rec.Header {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if len(keys) > maxHeaderCount {
		return nil, fmt.Errorf("%w: header count %d", ErrCorruptRecord, len(keys))
	}

	// Estimate size and enforce maxBytes.
	est := 4 + 1 + 4 + 4 + len(rec.Status) + 8 + 8 + 8 + 4 + 4 + len(rec.Body)
	for _, k := range keys {
		if len(k) > maxHeaderNameLen {
			return nil, fmt.Errorf("%w: header name too long", ErrCorruptRecord)
		}
		vals := rec.Header[k]
		if len(vals) > maxHeaderCount {
			return nil, fmt.Errorf("%w: header value count %d", ErrCorruptRecord, len(vals))
		}
		est += 4 + len(k) + 4
		for _, v := range vals {
			if len(v) > maxHeaderValLen {
				return nil, fmt.Errorf("%w: header value too long", ErrCorruptRecord)
			}
			est += 4 + len(v)
		}
	}
	if est > maxBytes {
		return nil, fmt.Errorf("%w: encoded size %d > %d", ErrRecordTooLarge, est, maxBytes)
	}

	buf := make([]byte, 0, est)
	buf = append(buf, codecMagic...)
	buf = append(buf, codecVersion)
	buf = binary.BigEndian.AppendUint32(buf, uint32(rec.StatusCode))
	buf = appendString(buf, rec.Status)
	buf = binary.BigEndian.AppendUint64(buf, uint64(rec.ContentLength))
	buf = binary.BigEndian.AppendUint64(buf, uint64(rec.FreshUntil.UnixNano()))
	buf = binary.BigEndian.AppendUint64(buf, uint64(rec.StaleUntil.UnixNano()))

	buf = binary.BigEndian.AppendUint32(buf, uint32(len(keys)))
	for _, k := range keys {
		buf = appendString(buf, k)
		vals := rec.Header[k]
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(vals)))
		for _, v := range vals {
			buf = appendString(buf, v)
		}
	}

	buf = binary.BigEndian.AppendUint32(buf, uint32(len(rec.Body)))
	buf = append(buf, rec.Body...)
	return buf, nil
}

func appendString(buf []byte, s string) []byte {
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(s)))
	return append(buf, s...)
}

func decodeRecord(data []byte, maxBytes int) (pbssr.CacheRecord, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	if len(data) > maxBytes {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: payload %d > %d", ErrRecordTooLarge, len(data), maxBytes)
	}
	if len(data) < 5 {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: truncated header", ErrCorruptRecord)
	}
	if string(data[:4]) != codecMagic || data[4] != codecVersion {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid magic/version", ErrCorruptRecord)
	}
	r := byteReader{b: data[5:]}

	statusCodeU, ok := r.readU32()
	if !ok {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: truncated status code", ErrCorruptRecord)
	}
	statusText, ok := r.readString(maxStatusTextLen)
	if !ok {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid status text", ErrCorruptRecord)
	}
	contentLenU, ok := r.readU64()
	if !ok {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: truncated content length", ErrCorruptRecord)
	}
	freshNanoU, ok := r.readU64()
	if !ok {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: truncated freshUntil", ErrCorruptRecord)
	}
	staleNanoU, ok := r.readU64()
	if !ok {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: truncated staleUntil", ErrCorruptRecord)
	}

	hdrCountU, ok := r.readU32()
	if !ok || hdrCountU > maxHeaderCount {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid header count", ErrCorruptRecord)
	}
	var hdr http.Header
	if hdrCountU > 0 {
		hdr = make(http.Header, int(hdrCountU))
		for range hdrCountU {
			k, ok := r.readString(maxHeaderNameLen)
			if !ok {
				return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid header name", ErrCorruptRecord)
			}
			valCountU, ok := r.readU32()
			if !ok || valCountU > maxHeaderCount {
				return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid header value count", ErrCorruptRecord)
			}
			vals := make([]string, int(valCountU))
			for j := range vals {
				v, ok := r.readString(maxHeaderValLen)
				if !ok {
					return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid header value", ErrCorruptRecord)
				}
				vals[j] = v
			}
			hdr[k] = vals
		}
	}

	bodyLenU, ok := r.readU32()
	if !ok || int(bodyLenU) > maxBytes || int(bodyLenU) != len(r.b) {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid body length or trailing bytes", ErrCorruptRecord)
	}
	body := bytes.Clone(r.b)

	statusCode := int(int32(statusCodeU))
	if statusCode < 100 || statusCode > 599 {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid status code %d", ErrCorruptRecord, statusCode)
	}
	contentLen := int64(contentLenU)
	if contentLen < -1 {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid content length %d", ErrCorruptRecord, contentLen)
	}
	if int64(freshNanoU) <= 0 || int64(staleNanoU) <= 0 {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid decoded timestamps", ErrCorruptRecord)
	}
	freshUntil := time.Unix(0, int64(freshNanoU)).UTC()
	staleUntil := time.Unix(0, int64(staleNanoU)).UTC()
	if freshUntil.IsZero() || staleUntil.Before(freshUntil) {
		return pbssr.CacheRecord{}, fmt.Errorf("%w: invalid decoded timestamps", ErrCorruptRecord)
	}

	return pbssr.CacheRecord{
		StatusCode:    statusCode,
		Status:        statusText,
		Header:        hdr,
		Body:          body,
		ContentLength: contentLen,
		FreshUntil:    freshUntil,
		StaleUntil:    staleUntil,
	}, nil
}

type byteReader struct {
	b []byte
}

func (r *byteReader) readU32() (uint32, bool) {
	if len(r.b) < 4 {
		return 0, false
	}
	v := binary.BigEndian.Uint32(r.b[:4])
	r.b = r.b[4:]
	return v, true
}

func (r *byteReader) readU64() (uint64, bool) {
	if len(r.b) < 8 {
		return 0, false
	}
	v := binary.BigEndian.Uint64(r.b[:8])
	r.b = r.b[8:]
	return v, true
}

func (r *byteReader) readString(maxLen int) (string, bool) {
	n, ok := r.readU32()
	if !ok || int(n) > maxLen || int(n) > len(r.b) {
		return "", false
	}
	s := string(r.b[:n])
	r.b = r.b[n:]
	return s, true
}
