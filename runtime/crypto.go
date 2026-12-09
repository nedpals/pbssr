package runtime

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"fmt"
	"hash"
	"slices"
	"strings"

	"github.com/dop251/goja"
)

type hmacKeyData struct {
	raw      []byte
	hashName string
	usages   []string
}

func installCryptoSubtle(vm *goja.Runtime, cryptoObj *goja.Object) {
	subtleObj := vm.NewObject()
	keyStore := make(map[*goja.Object]hmacKeyData)

	rejectWithDOMException := func(reject func(any) error, msg, name string) goja.Value {
		var errVal any
		if ctor := vm.Get("DOMException"); ctor != nil && !goja.IsUndefined(ctor) {
			if obj, err := vm.New(ctor, vm.ToValue(msg), vm.ToValue(name)); err == nil {
				errVal = obj
			}
		}
		if errVal == nil {
			errVal = vm.NewTypeError(msg)
		}
		if err := reject(errVal); err != nil {
			panic(err)
		}
		return goja.Undefined()
	}

	rejectWithTypeError := func(reject func(any) error, msg string) goja.Value {
		if err := reject(vm.NewTypeError(msg)); err != nil {
			panic(err)
		}
		return goja.Undefined()
	}

	resolveHashAlg := func(val goja.Value) (string, func() hash.Hash, error) {
		if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
			return "", nil, fmt.Errorf("algorithm is required")
		}
		var name string
		if obj, ok := val.(*goja.Object); ok && val.ExportType() != nil {
			if n := obj.Get("name"); n != nil && !goja.IsUndefined(n) {
				name = n.String()
			}
		} else {
			name = val.String()
		}
		switch strings.ToUpper(strings.TrimSpace(name)) {
		case "SHA-1":
			return "SHA-1", sha1.New, nil
		case "SHA-256":
			return "SHA-256", sha256.New, nil
		case "SHA-384":
			return "SHA-384", sha512.New384, nil
		case "SHA-512":
			return "SHA-512", sha512.New, nil
		default:
			return "", nil, fmt.Errorf("unsupported algorithm: %q", name)
		}
	}

	resolveHMACAlg := func(val goja.Value) (string, bool) {
		if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
			return "", false
		}
		if obj, ok := val.(*goja.Object); ok && val.ExportType() != nil {
			n := obj.Get("name")
			if n == nil || goja.IsUndefined(n) {
				return "", false
			}
			return strings.ToUpper(strings.TrimSpace(n.String())), true
		}
		return strings.ToUpper(strings.TrimSpace(val.String())), true
	}

	hashFuncForName := func(name string) func() hash.Hash {
		switch name {
		case "SHA-1":
			return sha1.New
		case "SHA-256":
			return sha256.New
		case "SHA-384":
			return sha512.New384
		case "SHA-512":
			return sha512.New
		default:
			return nil
		}
	}

	_ = subtleObj.Set("digest", func(call goja.FunctionCall) goja.Value {
		promise, resolve, reject := vm.NewPromise()

		_, newHash, err := resolveHashAlg(call.Argument(0))
		if err != nil {
			rejectWithDOMException(reject, "crypto.subtle.digest: "+err.Error(), "NotSupportedError")
			return vm.ToValue(promise)
		}

		data, err := ExtractBytes(vm, call.Argument(1))
		if err != nil {
			rejectWithTypeError(reject, "crypto.subtle.digest: "+err.Error())
			return vm.ToValue(promise)
		}

		h := newHash()
		_, _ = h.Write(data)
		sum := h.Sum(nil)

		if err := resolve(vm.NewArrayBuffer(sum)); err != nil {
			panic(err)
		}
		return vm.ToValue(promise)
	})

	_ = subtleObj.Set("importKey", func(call goja.FunctionCall) goja.Value {
		promise, resolve, reject := vm.NewPromise()

		format := ""
		if !goja.IsUndefined(call.Argument(0)) && !goja.IsNull(call.Argument(0)) {
			format = call.Argument(0).String()
		}
		if format != "raw" {
			rejectWithDOMException(reject, fmt.Sprintf("crypto.subtle.importKey: unsupported format %q", format), "NotSupportedError")
			return vm.ToValue(promise)
		}

		keyBytes, err := ExtractBytes(vm, call.Argument(1))
		if err != nil {
			rejectWithTypeError(reject, "crypto.subtle.importKey: "+err.Error())
			return vm.ToValue(promise)
		}

		algArg := call.Argument(2)
		algName, ok := resolveHMACAlg(algArg)
		if !ok || algName != "HMAC" {
			rejectWithDOMException(reject, fmt.Sprintf("crypto.subtle.importKey: unsupported algorithm %q", algName), "NotSupportedError")
			return vm.ToValue(promise)
		}

		var hashVal goja.Value
		if algObj, ok := algArg.(*goja.Object); ok {
			hashVal = algObj.Get("hash")
		}
		hashName, _, err := resolveHashAlg(hashVal)
		if err != nil {
			rejectWithDOMException(reject, "crypto.subtle.importKey: HMAC "+err.Error(), "NotSupportedError")
			return vm.ToValue(promise)
		}

		extractable := call.Argument(3).ToBoolean()

		usagesArg := call.Argument(4)
		var usages []string
		if uObj, ok := usagesArg.(*goja.Object); ok && !goja.IsNull(usagesArg) {
			if lv := uObj.Get("length"); lv != nil && !goja.IsUndefined(lv) {
				n := int(lv.ToInteger())
				for i := 0; i < n; i++ {
					u := uObj.Get(fmt.Sprintf("%d", i)).String()
					if u != "sign" && u != "verify" {
						rejectWithDOMException(reject, fmt.Sprintf("crypto.subtle.importKey: unsupported key usage %q", u), "SyntaxError")
						return vm.ToValue(promise)
					}
					if !slices.Contains(usages, u) {
						usages = append(usages, u)
					}
				}
			}
		}
		if len(usages) == 0 {
			rejectWithDOMException(reject, "crypto.subtle.importKey: keyUsages cannot be empty", "SyntaxError")
			return vm.ToValue(promise)
		}

		clonedKey := make([]byte, len(keyBytes))
		copy(clonedKey, keyBytes)

		keyObj := vm.NewObject()
		_ = keyObj.Set("type", "secret")
		_ = keyObj.Set("extractable", extractable)
		_ = keyObj.Set("algorithm", map[string]any{
			"name": "HMAC",
			"hash": map[string]any{"name": hashName},
		})
		_ = keyObj.Set("usages", usages)

		keyStore[keyObj] = hmacKeyData{
			raw:      clonedKey,
			hashName: hashName,
			usages:   usages,
		}

		if err := resolve(keyObj); err != nil {
			panic(err)
		}
		return vm.ToValue(promise)
	})

	_ = subtleObj.Set("sign", func(call goja.FunctionCall) goja.Value {
		promise, resolve, reject := vm.NewPromise()

		algName, ok := resolveHMACAlg(call.Argument(0))
		if !ok || algName != "HMAC" {
			rejectWithDOMException(reject, fmt.Sprintf("crypto.subtle.sign: unsupported algorithm %q", algName), "NotSupportedError")
			return vm.ToValue(promise)
		}

		keyObj, ok := call.Argument(1).(*goja.Object)
		if !ok {
			rejectWithTypeError(reject, "crypto.subtle.sign: key must be a CryptoKey")
			return vm.ToValue(promise)
		}
		kd, exists := keyStore[keyObj]
		if !exists {
			rejectWithTypeError(reject, "crypto.subtle.sign: invalid CryptoKey")
			return vm.ToValue(promise)
		}
		if !slices.Contains(kd.usages, "sign") {
			rejectWithDOMException(reject, "crypto.subtle.sign: key does not support 'sign' usage", "InvalidAccessError")
			return vm.ToValue(promise)
		}

		data, err := ExtractBytes(vm, call.Argument(2))
		if err != nil {
			rejectWithTypeError(reject, "crypto.subtle.sign: "+err.Error())
			return vm.ToValue(promise)
		}

		mac := hmac.New(hashFuncForName(kd.hashName), kd.raw)
		_, _ = mac.Write(data)
		sig := mac.Sum(nil)

		if err := resolve(vm.NewArrayBuffer(sig)); err != nil {
			panic(err)
		}
		return vm.ToValue(promise)
	})

	_ = subtleObj.Set("verify", func(call goja.FunctionCall) goja.Value {
		promise, resolve, reject := vm.NewPromise()

		algName, ok := resolveHMACAlg(call.Argument(0))
		if !ok || algName != "HMAC" {
			rejectWithDOMException(reject, fmt.Sprintf("crypto.subtle.verify: unsupported algorithm %q", algName), "NotSupportedError")
			return vm.ToValue(promise)
		}

		keyObj, ok := call.Argument(1).(*goja.Object)
		if !ok {
			rejectWithTypeError(reject, "crypto.subtle.verify: key must be a CryptoKey")
			return vm.ToValue(promise)
		}
		kd, exists := keyStore[keyObj]
		if !exists {
			rejectWithTypeError(reject, "crypto.subtle.verify: invalid CryptoKey")
			return vm.ToValue(promise)
		}
		if !slices.Contains(kd.usages, "verify") {
			rejectWithDOMException(reject, "crypto.subtle.verify: key does not support 'verify' usage", "InvalidAccessError")
			return vm.ToValue(promise)
		}

		sig, err := ExtractBytes(vm, call.Argument(2))
		if err != nil {
			rejectWithTypeError(reject, "crypto.subtle.verify: signature: "+err.Error())
			return vm.ToValue(promise)
		}

		data, err := ExtractBytes(vm, call.Argument(3))
		if err != nil {
			rejectWithTypeError(reject, "crypto.subtle.verify: data: "+err.Error())
			return vm.ToValue(promise)
		}

		mac := hmac.New(hashFuncForName(kd.hashName), kd.raw)
		_, _ = mac.Write(data)
		expected := mac.Sum(nil)

		if err := resolve(hmac.Equal(sig, expected)); err != nil {
			panic(err)
		}
		return vm.ToValue(promise)
	})

	_ = cryptoObj.Set("subtle", subtleObj)
}
