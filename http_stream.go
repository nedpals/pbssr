package pbssr

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

// streamChunkFlushThreshold is the buffered byte threshold for coalescing
// stream chunks after the first shell chunk flushes immediately.
const streamChunkFlushThreshold = 16 * 1024

// bufferedStreamFlusher is implemented by stream destinations that buffer
// chunks and need explicit flushes at async boundaries and stream end.
type bufferedStreamFlusher interface {
	flushBuffered() error
}

func flushBufferedStream(dst io.Writer) error {
	if flusher, ok := dst.(bufferedStreamFlusher); ok {
		return flusher.flushBuffered()
	}
	return nil
}

var gojaPromiseType = reflect.TypeFor[*goja.Promise]()

// pendingPromise reports whether val is a goja Promise that will suspend the
// VM until it settles. Buffered response bytes must flush before awaiting it.
func pendingPromise(val goja.Value) bool {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) || val.ExportType() != gojaPromiseType {
		return false
	}
	promise, ok := val.Export().(*goja.Promise)
	return ok && promise != nil && promise.State() == goja.PromiseStatePending
}

func responseStream(vm *goja.Runtime, response *goja.Object) *goja.Object {
	if stream := response.Get("_stream"); presentJSValue(stream) {
		return stream.ToObject(vm)
	}
	return nil
}

// streamLifecycleState is the explicit lifecycle of a response stream read.
// A stream starts open, becomes reading once a reader exists, and ends in
// exactly one terminal state: completed, failed, or canceled.
type streamLifecycleState uint8

const (
	streamStateOpen streamLifecycleState = iota
	streamStateReading
	streamStateCompleted
	streamStateFailed
	streamStateCanceled
)

// responseStreamScope keeps the request's async context active around lazy
// stream callbacks (getReader, read, cancel, releaseLock) for one VM run. It
// is owned by the VM goroutine and never retained after the run.
type responseStreamScope struct {
	v     *runtime.VM
	token runtime.AsyncContextToken
	state streamLifecycleState
}

func newResponseStreamScope(v *runtime.VM) *responseStreamScope {
	return &responseStreamScope{
		v:     v,
		token: v.CaptureStreamAsyncContext(),
		state: streamStateOpen,
	}
}

func (s *responseStreamScope) beginReading() {
	if s.state == streamStateOpen {
		s.state = streamStateReading
	}
}

func (s *responseStreamScope) complete() {
	if s.state == streamStateReading {
		s.state = streamStateCompleted
	}
}

func (s *responseStreamScope) markFailed() {
	if s.state == streamStateReading {
		s.state = streamStateFailed
	}
}

func (s *responseStreamScope) call(fn func() (goja.Value, error)) (goja.Value, error) {
	release := s.v.RestoreStreamAsyncContext(s.token)
	defer release()
	return fn()
}

func (s *responseStreamScope) invoke(obj *goja.Object, name string, args ...goja.Value) (goja.Value, error) {
	if obj == nil {
		return nil, fmt.Errorf("pbssr: stream has no %s method", name)
	}
	fn, ok := goja.AssertFunction(obj.Get(name))
	if !ok {
		return nil, fmt.Errorf("pbssr: stream has no %s method", name)
	}
	return s.call(func() (goja.Value, error) {
		return fn(obj, args...)
	})
}

// tryInvoke is best effort cleanup: a producer can return an unsettled cancel
// promise, so do not wait for it or let cleanup replace the original error.
func (s *responseStreamScope) tryInvoke(obj *goja.Object, name string, args ...goja.Value) {
	if obj == nil {
		return
	}
	_ = s.v.Goja().Try(func() {
		_, _ = s.invoke(obj, name, args...)
	})
}

// cleanup performs the state transition for an open/reading stream and
// releases the reader lock. It is idempotent.
func (s *responseStreamScope) cleanup(stream, reader *goja.Object, err error) {
	switch s.state {
	case streamStateOpen:
		s.state = streamStateCanceled
		if stream != nil {
			s.tryInvoke(stream, "cancel", s.v.Goja().ToValue("response stream failed"))
		}
		if reader != nil {
			s.tryInvoke(reader, "releaseLock")
		}
	case streamStateReading, streamStateFailed:
		s.state = streamStateCanceled
		reason := "response stream failed"
		if err != nil {
			reason = err.Error()
		}
		target := reader
		if target == nil {
			target = stream
		}
		s.tryInvoke(target, "cancel", s.v.Goja().ToValue(reason))
		if reader != nil {
			s.tryInvoke(reader, "releaseLock")
		}
	case streamStateCompleted:
		if reader != nil {
			s.tryInvoke(reader, "releaseLock")
		}
	case streamStateCanceled:
	}
}

// readResponseStream checks each chunk before copying it into a buffer or
// handing it to an HTTP writer. The reader stays owned by the current VM run
// and its request scope stays active across every lazy pull until completion,
// error, panic, timeout, or cancellation.
func readResponseStream(v *runtime.VM, response, stream *goja.Object, getReader goja.Callable, maxBytes int64, dst io.Writer) (err error) {
	vm := v.Goja()
	scope := newResponseStreamScope(v)
	var reader *goja.Object
	defer func() {
		scope.cleanup(stream, reader, err)
	}()
	defer func() {
		if err != nil {
			_ = flushBufferedStream(dst)
		}
	}()

	if used := response.Get("bodyUsed"); used != nil && used.ToBoolean() {
		return errors.New("pbssr: response body has already been read")
	}
	readerVal, err := scope.call(func() (goja.Value, error) {
		return getReader(stream)
	})
	if err != nil {
		return fmt.Errorf("pbssr: get stream reader: %w", err)
	}
	var ok bool
	reader, ok = readerVal.(*goja.Object)
	if !ok {
		return errors.New("pbssr: invalid stream reader")
	}
	scope.beginReading()
	var read goja.Callable
	if _, err := scope.call(func() (goja.Value, error) {
		var found bool
		read, found = goja.AssertFunction(reader.Get("read"))
		if !found {
			return nil, errors.New("pbssr: stream reader has no read method")
		}
		return nil, nil
	}); err != nil {
		scope.markFailed()
		return err
	}
	_ = response.Set("bodyUsed", true)

	left := byteLimit(maxBytes)
	for {
		step, err := scope.call(func() (goja.Value, error) {
			return read(reader)
		})
		if err != nil {
			scope.markFailed()
			return fmt.Errorf("pbssr: read stream chunk: %w", err)
		}
		if pendingPromise(step) {
			if err := flushBufferedStream(dst); err != nil {
				scope.markFailed()
				return fmt.Errorf("pbssr: flush stream chunk: %w", err)
			}
		}
		step, err = v.Await(step)
		if err != nil {
			scope.markFailed()
			return fmt.Errorf("pbssr: await stream chunk: %w", err)
		}
		result, ok := step.(*goja.Object)
		if !ok {
			scope.markFailed()
			return errors.New("pbssr: invalid stream read result")
		}
		if done := result.Get("done"); done != nil && done.ToBoolean() {
			if err := flushBufferedStream(dst); err != nil {
				scope.markFailed()
				return fmt.Errorf("pbssr: flush stream chunk: %w", err)
			}
			scope.complete()
			return nil
		}
		if chunk := result.Get("value"); presentJSValue(chunk) {
			if err := writeResponseChunk(vm, dst, &left, chunk); err != nil {
				scope.markFailed()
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
	buffered   []byte
}

func (dst *streamPageWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if !dst.wroteChunk {
		n, err := dst.w.Write(p)
		if err == nil && n == len(p) {
			dst.wroteChunk = true
			err = flushPage(dst.w)
		}
		return n, err
	}
	if dst.buffered == nil {
		dst.buffered = make([]byte, 0, streamChunkFlushThreshold)
	}
	dst.buffered = append(dst.buffered, p...)
	if len(dst.buffered) >= streamChunkFlushThreshold {
		if err := dst.flushBuffered(); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

func (dst *streamPageWriter) flushBuffered() error {
	if len(dst.buffered) == 0 {
		return nil
	}
	p := dst.buffered
	dst.buffered = dst.buffered[:0]
	n, err := dst.w.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return err
	}
	dst.wroteChunk = true
	return flushPage(dst.w)
}
