package fetch

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"reflect"
	"strings"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func extractRequestBody(vm *goja.Runtime, v *runtime.VM, maxBytes int64, reqObj *goja.Object, headers http.Header) ([]byte, bool, error) {
	if used := reqObj.Get("bodyUsed"); used != nil && used.ToBoolean() {
		return nil, false, errors.New("request body has already been read")
	}
	if fd := reqObj.Get("_formData"); fd != nil && !goja.IsUndefined(fd) && !goja.IsNull(fd) {
		_ = reqObj.Set("bodyUsed", true)
		return serializeBody(vm, v, maxBytes, fd, headers, true)
	}
	if b := reqObj.Get("_bytes"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
		raw, err := runtime.ExtractBytes(vm, b)
		if err != nil {
			return nil, false, err
		}
		_ = reqObj.Set("bodyUsed", true)
		return bytes.Clone(raw), true, nil
	}
	if txt := reqObj.Get("_bodyText"); txt != nil && !goja.IsUndefined(txt) && !goja.IsNull(txt) {
		_ = reqObj.Set("bodyUsed", true)
		return []byte(txt.String()), true, nil
	}
	if stream := reqObj.Get("_stream"); stream != nil && !goja.IsUndefined(stream) && !goja.IsNull(stream) {
		streamObj, ok := stream.(*goja.Object)
		if !ok {
			return nil, false, errors.New("request body stream is not an object")
		}
		_ = reqObj.Set("bodyUsed", true)
		raw, err := drainReadableStream(vm, v, maxBytes, streamObj)
		if err != nil {
			return nil, false, err
		}
		return raw, true, nil
	}
	return nil, false, nil
}

func drainReadableStream(vm *goja.Runtime, v *runtime.VM, maxBytes int64, streamObj *goja.Object) ([]byte, error) {
	getReaderFn, ok := goja.AssertFunction(streamObj.Get("getReader"))
	if !ok {
		return nil, errors.New("ReadableStream.getReader is not a function")
	}
	readerVal, err := getReaderFn(streamObj)
	if err != nil {
		return nil, err
	}
	readerObj, ok := readerVal.(*goja.Object)
	if !ok {
		return nil, errors.New("ReadableStream.getReader did not return an object")
	}
	defer func() {
		if relFn, ok := goja.AssertFunction(readerObj.Get("releaseLock")); ok {
			_, _ = relFn(readerObj)
		}
	}()

	readFn, ok := goja.AssertFunction(readerObj.Get("read"))
	if !ok {
		return nil, errors.New("ReadableStreamDefaultReader.read is not a function")
	}
	cancelStream := func() {
		if cancelFn, ok := goja.AssertFunction(readerObj.Get("cancel")); ok {
			_, _ = cancelFn(readerObj)
		}
	}

	var buf []byte
	for {
		val, err := readFn(readerObj)
		if err != nil {
			return nil, err
		}
		if val == nil || val.ExportType() != reflect.TypeFor[*goja.Promise]() {
			return nil, errors.New("ReadableStreamDefaultReader.read did not return a Promise")
		}
		p := val.Export().(*goja.Promise)
		if p.State() == goja.PromiseStatePending && v != nil {
			if err := v.DrainZeroTimers(func() bool {
				return p.State() != goja.PromiseStatePending
			}); err != nil {
				cancelStream()
				return nil, err
			}
		}
		switch p.State() {
		case goja.PromiseStateFulfilled:
			resObj := p.Result().ToObject(vm)
			if doneVal := resObj.Get("done"); doneVal != nil && doneVal.ToBoolean() {
				return buf, nil
			}
			chunkVal := resObj.Get("value")
			if chunkVal == nil || goja.IsUndefined(chunkVal) || goja.IsNull(chunkVal) {
				continue
			}
			chunk, err := runtime.ExtractBytes(vm, chunkVal)
			if err != nil {
				chunk = []byte(chunkVal.String())
			}
			if maxBytes > 0 && int64(len(buf))+int64(len(chunk)) > maxBytes {
				cancelStream()
				return nil, ErrRequestBodyTooLarge
			}
			buf = append(buf, chunk...)
		case goja.PromiseStateRejected:
			return nil, errors.New(runtime.FormatJSValue(p.Result()))
		default:
			cancelStream()
			return nil, errors.New("request body stream did not settle synchronously")
		}
	}
}

func serializeBody(vm *goja.Runtime, v *runtime.VM, maxBytes int64, body goja.Value, headers http.Header, fromRequest bool) ([]byte, bool, error) {
	if body == nil || goja.IsUndefined(body) || goja.IsNull(body) {
		return nil, false, nil
	}
	if raw, err := runtime.ExtractBytes(vm, body); err == nil {
		return bytes.Clone(raw), true, nil
	}
	if obj, ok := body.(*goja.Object); ok {
		if isReadableStream(vm, obj) {
			raw, err := drainReadableStream(vm, v, maxBytes, obj)
			if err != nil {
				return nil, false, err
			}
			return raw, true, nil
		}
		if b := obj.Get("_bytes"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
			if raw, err := runtime.ExtractBytes(vm, b); err == nil {
				if headers.Get("Content-Type") == "" {
					if t := obj.Get("type"); t != nil && !goja.IsUndefined(t) && !goja.IsNull(t) && t.String() != "" {
						headers.Set("Content-Type", t.String())
					}
				}
				return bytes.Clone(raw), true, nil
			}
		}
		if isURLSearchParams(vm, obj) {
			if headers.Get("Content-Type") == "" {
				headers.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
			}
			return []byte(body.String()), true, nil
		}
		if entriesVal := obj.Get("_entries"); entriesVal != nil && !goja.IsUndefined(entriesVal) && !goja.IsNull(entriesVal) {
			data, contentType, err := serializeFormData(vm, entriesVal)
			if err != nil {
				return nil, false, err
			}
			if headers.Get("Content-Type") == "" || (fromRequest && headers.Get("Content-Type") == "application/x-www-form-urlencoded;charset=UTF-8") {
				headers.Set("Content-Type", contentType)
			}
			return data, true, nil
		}
	}
	if headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", "text/plain;charset=UTF-8")
	}
	return []byte(body.String()), true, nil
}

func isReadableStream(vm *goja.Runtime, obj *goja.Object) bool {
	return hasPrototype(vm, obj, "ReadableStream")
}

func isURLSearchParams(vm *goja.Runtime, obj *goja.Object) bool {
	if p := obj.Get("_pbssrParams"); p != nil && !goja.IsUndefined(p) && !goja.IsNull(p) {
		return true
	}
	return hasPrototype(vm, obj, "URLSearchParams")
}

func hasPrototype(vm *goja.Runtime, obj *goja.Object, ctorName string) bool {
	ctorVal := vm.Get(ctorName)
	if ctorVal == nil || goja.IsUndefined(ctorVal) || goja.IsNull(ctorVal) {
		return false
	}
	ctorObj, ok := ctorVal.(*goja.Object)
	if !ok {
		return false
	}
	protoVal := ctorObj.Get("prototype")
	if protoVal == nil || goja.IsUndefined(protoVal) || goja.IsNull(protoVal) {
		return false
	}
	targetProto, ok := protoVal.(*goja.Object)
	if !ok {
		return false
	}
	for proto := obj.Prototype(); proto != nil; proto = proto.Prototype() {
		if proto == targetProto {
			return true
		}
	}
	return false
}

var multipartQuoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, `\"`)

func serializeFormData(vm *goja.Runtime, entriesVal goja.Value) ([]byte, string, error) {
	entriesObj := entriesVal.ToObject(vm)
	lengthVal := entriesObj.Get("length")
	var length int64
	if lengthVal != nil && !goja.IsUndefined(lengthVal) && !goja.IsNull(lengthVal) {
		length = lengthVal.ToInteger()
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for i := int64(0); i < length; i++ {
		pairVal := entriesObj.Get(fmt.Sprintf("%d", i))
		if pairVal == nil || goja.IsUndefined(pairVal) || goja.IsNull(pairVal) {
			continue
		}
		pairObj := pairVal.ToObject(vm)
		keyVal := pairObj.Get("0")
		valVal := pairObj.Get("1")
		if keyVal == nil || valVal == nil {
			continue
		}
		key := keyVal.String()

		if vObj, ok := valVal.(*goja.Object); ok {
			if b := vObj.Get("_bytes"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
				if raw, err := runtime.ExtractBytes(vm, b); err == nil {
					filename := "blob"
					if nameVal := vObj.Get("name"); nameVal != nil && !goja.IsUndefined(nameVal) && !goja.IsNull(nameVal) && nameVal.String() != "" {
						filename = nameVal.String()
					}
					contentType := "application/octet-stream"
					if typeVal := vObj.Get("type"); typeVal != nil && !goja.IsUndefined(typeVal) && !goja.IsNull(typeVal) && typeVal.String() != "" {
						contentType = typeVal.String()
					}
					h := make(textproto.MIMEHeader)
					h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`,
						multipartQuoteEscaper.Replace(key), multipartQuoteEscaper.Replace(filename)))
					h.Set("Content-Type", contentType)
					part, err := mw.CreatePart(h)
					if err != nil {
						return nil, "", err
					}
					if _, err := part.Write(raw); err != nil {
						return nil, "", err
					}
					continue
				}
			}
		}
		if err := mw.WriteField(key, valVal.String()); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

// ExtractHeadersInto copies header entries from a JS Headers instance, array of
// [name, value] pairs, or plain object into dst.
func ExtractHeadersInto(vm *goja.Runtime, val goja.Value, dst http.Header) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return
	}
	obj := val.ToObject(vm)
	if obj.ClassName() == "Array" {
		if arr, ok := val.Export().([]any); ok {
			for _, item := range arr {
				if pair, ok := item.([]any); ok && len(pair) >= 2 {
					dst.Add(stringVal(pair[0]), stringVal(pair[1]))
				}
			}
		}
		return
	}
	getSetCookie, hasGetSetCookie := goja.AssertFunction(obj.Get("getSetCookie"))
	if forEachVal := obj.Get("forEach"); forEachVal != nil && !goja.IsUndefined(forEachVal) {
		if forEachFn, ok := goja.AssertFunction(forEachVal); ok {
			_, _ = forEachFn(obj, vm.ToValue(func(call goja.FunctionCall) goja.Value {
				v := call.Argument(0).String()
				k := call.Argument(1).String()
				if hasGetSetCookie && strings.EqualFold(k, "set-cookie") {
					return goja.Undefined()
				}
				dst.Add(k, v)
				return goja.Undefined()
			}))
			if hasGetSetCookie {
				if cookies, err := getSetCookie(obj); err == nil {
					var values []string
					if err := vm.ExportTo(cookies, &values); err == nil {
						for _, cookie := range values {
							dst.Add("Set-Cookie", cookie)
						}
					}
				}
			}
			return
		}
	}
	for _, k := range obj.Keys() {
		dst.Set(k, obj.Get(k).String())
	}
}

func stringVal(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
