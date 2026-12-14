package pbssr

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/dop251/goja"
)

// byteLimit counts down to avoid overflow. Negative means unlimited.
type byteLimit int64

func (left *byteLimit) take(n int) bool {
	if *left < 0 {
		return true
	}
	if int64(n) > int64(*left) {
		return false
	}
	*left -= byteLimit(n)
	return true
}

const headerFieldOverhead = 4 // ": " and CRLF per field

func (left *byteLimit) takeHeader(name, value string) bool {
	return left.take(headerFieldOverhead) && left.take(len(name)) && left.take(len(value))
}

func (left *byteLimit) takeHeaders(headers http.Header, replaced string) bool {
	if *left < 0 {
		return true
	}
	for name, values := range headers {
		if replaced != "" && name == replaced {
			continue
		}
		if len(values) == 0 && !left.takeHeader(name, "") {
			return false
		}
		for _, value := range values {
			if !left.takeHeader(name, value) {
				return false
			}
		}
	}
	return true
}

func (r *Renderer) checkFetchHeaders(req *http.Request, opts FetchOptions) error {
	var incoming http.Header
	if req != nil {
		incoming = req.Header
	}
	for _, headers := range []http.Header{incoming, opts.RequestHeaders, opts.SubrequestHeaders} {
		left := byteLimit(r.cfg.MaxRequestHeaderBytes)
		if !left.takeHeaders(headers, "") {
			return ErrRequestHeadersTooLarge
		}
	}
	return nil
}

func rejectRequestBody(req *http.Request, err error) error {
	if req != nil && req.Body != nil {
		_ = req.Body.Close()
	}
	return err
}

func readBoundedRequestBody(req *http.Request, maxBytes int64) ([]byte, error) {
	if req.Method == http.MethodGet || req.Method == http.MethodHead || req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	var body io.Reader = req.Body
	if maxBytes >= 0 {
		if req.ContentLength > maxBytes {
			return nil, rejectRequestBody(req, ErrRequestBodyTooLarge)
		}
		body = http.MaxBytesReader(nil, req.Body, maxBytes)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			err = ErrRequestBodyTooLarge
		} else {
			err = fmt.Errorf("pbssr: read request body: %w", err)
		}
		return nil, rejectRequestBody(req, err)
	}
	return data, nil
}

// takeString checks the UTF-8 size before exporting a JS string. Most small
// strings fit even at three UTF-8 bytes per UTF-16 code unit.
func (left *byteLimit) takeString(value goja.Value) (string, bool) {
	js := value.ToString().(goja.String)
	if *left >= 0 {
		units := byteLimit(js.Length())
		if units > *left {
			return "", false
		}
		if units > *left/3 {
			remaining := *left
			reader := js.Reader()
			for {
				r, _, err := reader.ReadRune()
				if err != nil {
					break
				}
				if !remaining.take(utf8.RuneLen(r)) {
					return "", false
				}
			}
		}
	}
	s := js.String()
	return s, left.take(len(s))
}
