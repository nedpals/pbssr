package pbssr

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func responseStream(vm *goja.Runtime, response *goja.Object) *goja.Object {
	if stream := response.Get("_stream"); presentJSValue(stream) {
		return stream.ToObject(vm)
	}
	return nil
}

// Cleanup is best effort. A producer can return an unsettled cancel promise,
// so do not wait for it or let cleanup replace the original error.
func tryStreamMethod(vm *goja.Runtime, obj *goja.Object, name string, args ...goja.Value) {
	_ = vm.Try(func() {
		if fn, ok := goja.AssertFunction(obj.Get(name)); ok {
			_, _ = fn(obj, args...)
		}
	})
}

// readResponseStream checks each chunk before copying it into a buffer or
// handing it to an HTTP writer. The reader stays owned by the current VM run.
func readResponseStream(v *runtime.VM, response, stream *goja.Object, getReader goja.Callable, maxBytes int64, dst io.Writer) (err error) {
	vm := v.Goja()
	cancelTarget := stream
	finished := false
	defer func() {
		if !finished {
			reason := "response stream failed"
			if err != nil {
				reason = err.Error()
			}
			tryStreamMethod(vm, cancelTarget, "cancel", vm.ToValue(reason))
		}
		if cancelTarget != stream {
			tryStreamMethod(vm, cancelTarget, "releaseLock")
		}
	}()

	if used := response.Get("bodyUsed"); used != nil && used.ToBoolean() {
		return errors.New("pbssr: response body has already been read")
	}
	readerVal, err := getReader(stream)
	if err != nil {
		return fmt.Errorf("pbssr: get stream reader: %w", err)
	}
	reader, ok := readerVal.(*goja.Object)
	if !ok {
		return errors.New("pbssr: invalid stream reader")
	}
	cancelTarget = reader
	read, ok := goja.AssertFunction(reader.Get("read"))
	if !ok {
		return errors.New("pbssr: stream reader has no read method")
	}
	_ = response.Set("bodyUsed", true)

	left := byteLimit(maxBytes)
	for {
		step, err := read(reader)
		if err != nil {
			return fmt.Errorf("pbssr: read stream chunk: %w", err)
		}
		step, err = v.Await(step)
		if err != nil {
			return fmt.Errorf("pbssr: await stream chunk: %w", err)
		}
		result, ok := step.(*goja.Object)
		if !ok {
			return errors.New("pbssr: invalid stream read result")
		}
		if done := result.Get("done"); done != nil && done.ToBoolean() {
			finished = true
			return nil
		}
		if chunk := result.Get("value"); presentJSValue(chunk) {
			if err := writeResponseChunk(vm, dst, &left, chunk); err != nil {
				return err
			}
		}
	}
}

func writeResponseChunk(vm *goja.Runtime, dst io.Writer, left *byteLimit, chunk goja.Value) error {
	if _, ok := chunk.(*goja.Object); ok {
		if raw, err := runtime.ExtractBytes(vm, chunk); err == nil {
			if !left.take(len(raw)) {
				return ErrResponseBodyTooLarge
			}
			if len(raw) == 0 {
				return nil
			}
			n, err := dst.Write(raw)
			return checkChunkWrite(n, len(raw), err)
		}
	}
	s, ok := left.takeString(chunk)
	if !ok {
		return ErrResponseBodyTooLarge
	}
	if s == "" {
		return nil
	}
	n, err := io.WriteString(dst, s)
	return checkChunkWrite(n, len(s), err)
}

func checkChunkWrite(n, size int, err error) error {
	if err == nil && n != size {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("pbssr: send stream chunk: %w", err)
	}
	return nil
}

type streamPageWriter struct {
	w          http.ResponseWriter
	wroteChunk bool
}

func (dst *streamPageWriter) Write(p []byte) (int, error) {
	n, err := dst.w.Write(p)
	if err == nil && n == len(p) {
		dst.wroteChunk = true
		err = flushPage(dst.w)
	}
	return n, err
}
