package fetch

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"strings"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

// Multipart parsing stays in Go so file bytes never pass through a text decoder.
func installFormDataParser(vm *goja.Runtime) error {
	return vm.Set("__pbssrParseMultipart", func(call goja.FunctionCall) goja.Value {
		raw, err := runtime.ExtractBytes(vm, call.Argument(0))
		if err != nil {
			panic(vm.NewTypeError("formData: %s", err))
		}
		mediaType, params, err := mime.ParseMediaType(call.Argument(1).String())
		if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
			panic(vm.NewTypeError("formData: multipart/form-data requires a valid boundary"))
		}
		fd, err := vm.New(vm.Get("FormData"))
		if err != nil {
			panic(err)
		}
		appendField, _ := goja.AssertFunction(fd.Get("append"))
		reader := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				return fd
			}
			if err != nil {
				panic(vm.NewTypeError("formData: invalid multipart body: %s", err))
			}
			content, err := io.ReadAll(part)
			_ = part.Close()
			if err != nil {
				panic(vm.NewTypeError("formData: read part: %s", err))
			}
			kind, disposition, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			if _, hasName := disposition["name"]; kind != "form-data" || !hasName {
				continue
			}
			var value goja.Value
			if _, isFile := disposition["filename"]; isFile {
				data, err := vm.New(vm.Get("Uint8Array"), vm.ToValue(vm.NewArrayBuffer(content)))
				if err != nil {
					panic(err)
				}
				opts := vm.NewObject()
				contentType := part.Header.Get("Content-Type")
				if contentType == "" {
					contentType = "application/octet-stream"
				}
				_ = opts.Set("type", contentType)
				value, err = vm.New(vm.Get("File"), vm.NewArray(data), vm.ToValue(part.FileName()), opts)
				if err != nil {
					panic(err)
				}
			} else {
				value = vm.ToValue(strings.ToValidUTF8(string(content), "\ufffd"))
			}
			if _, err := appendField(fd, vm.ToValue(part.FormName()), value); err != nil {
				panic(err)
			}
		}
	})
}
