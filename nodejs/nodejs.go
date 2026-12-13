// Package nodejs provides an optional goja_nodejs integration for pbssr.
//
// It returns a pbssr.Config.OnInitVM hook that shares a sandboxed require.Registry
// across pooled VMs and enables safe Node.js compatibility modules (buffer, util,
// url, and opt-in formatted console) while keeping pbssr's non-blocking SSR timers,
// sandboxed process.env, and Web Platform URL/URLSearchParams intact by default.
//
// Note: goja_nodejs/eventloop and goja_nodejs/process are intentionally not enabled.
// eventloop creates and owns its own goja.Runtime and blocks on non-zero timers, which
// conflicts with pbssr's VM pool and SSR render lifecycle. goja_nodejs/process exposes
// the entire host os.Environ() into SSR JavaScript.
package nodejs

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"strings"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/buffer"
	"github.com/dop251/goja_nodejs/console"
	"github.com/dop251/goja_nodejs/require"
	nodeurl "github.com/dop251/goja_nodejs/url"
	"github.com/dop251/goja_nodejs/util"
)

// Options configures the goja_nodejs modules installed by Init.
type Options struct {
	// Registry optionally supplies a trusted goja_nodejs require.Registry.
	// A supplied registry controls its own loaders and process modules. PBSSR's
	// default file-loading restriction and process module bindings only apply
	// when Init constructs the registry.
	Registry *require.Registry

	// FS optionally allows require() to load relative/absolute module files from
	// a trusted fs.FS (such as embed.FS). The host is responsible for file access
	// and symlinks. Ignored when Registry or SourceLoader is set. When Registry, SourceLoader, and FS are all nil,
	// filesystem require() is disabled so SSR JS can only load core and native modules.
	FS fs.FS

	// SourceLoader optionally supplies a trusted module source loader.
	// Ignored when Registry is set.
	SourceLoader require.SourceLoader

	// PathResolver optionally overrides how require() resolves relative module paths.
	// Ignored when Registry is set.
	PathResolver require.PathResolver

	// NativeModules optionally registers custom Go-backed modules on the registry.
	NativeModules map[string]require.ModuleLoader

	// DisableBuffer skips installing the global Buffer constructor.
	// require("buffer") and require("node:buffer") remain available.
	DisableBuffer bool

	// EnableGlobalURL overwrites pbssr's global URL and URLSearchParams with
	// goja_nodejs/url. False by default because goja_nodejs/url does not implement
	// static URL.canParse() or URL.parse(). require("url") and require("node:url")
	// remain available either way.
	EnableGlobalURL bool

	// EnableConsole replaces pbssr's global console with a util.format-backed console
	// (preserving log, info, warn, error, debug, trace, and dir). When Logger is set,
	// formatted output is routed to Logger instead of stdout/stderr.
	EnableConsole bool

	// Logger receives formatted console output when EnableConsole is true.
	// Uses the same signature as pbssr.Config.Logger.
	Logger func(level string, args ...any)

	// Env optionally adds allowlisted key/value pairs to process.env (merged on top
	// of pbssr's default NODE_ENV="production") without exposing host os.Environ().
	Env map[string]string
}

// Init builds a pbssr.Config.OnInitVM hook that enables selected goja_nodejs modules
// on every VM created by a pbssr.Renderer.
//
// The underlying require.Registry is created once and shared safely across pooled VMs,
// while each VM receives its own isolated module instance cache.
func Init(opts Options) func(*goja.Runtime) error {
	envCopy := maps.Clone(opts.Env)
	reg := buildRegistry(opts)

	return func(vm *goja.Runtime) error {
		if vm == nil {
			return errors.New("pbssr/nodejs: nil goja runtime")
		}

		applyAllowlistedEnv(vm, envCopy)
		reg.Enable(vm)

		if !opts.DisableBuffer {
			buffer.Enable(vm)
		}
		if opts.EnableGlobalURL {
			nodeurl.Enable(vm)
		}
		if opts.EnableConsole {
			console.Enable(vm)
		}

		return nil
	}
}

// Chain combines multiple OnInitVM hooks into a single hook executed in order.
// Nil hooks are skipped.
func Chain(hooks ...func(*goja.Runtime) error) func(*goja.Runtime) error {
	copied := append([]func(*goja.Runtime) error(nil), hooks...)
	return func(vm *goja.Runtime) error {
		for _, hook := range copied {
			if hook == nil {
				continue
			}
			if err := hook(vm); err != nil {
				return err
			}
		}
		return nil
	}
}

func buildRegistry(opts Options) *require.Registry {
	if opts.Registry != nil {
		for name, loader := range opts.NativeModules {
			if loader != nil {
				opts.Registry.RegisterNativeModule(name, loader)
			}
		}
		return opts.Registry
	}

	var reqOpts []require.Option
	switch {
	case opts.SourceLoader != nil:
		reqOpts = append(reqOpts, require.WithLoader(opts.SourceLoader))
		if opts.PathResolver != nil {
			reqOpts = append(reqOpts, require.WithPathResolver(opts.PathResolver))
		}
	case opts.FS != nil:
		reqOpts = append(reqOpts,
			require.WithLoader(fsSourceLoader(opts.FS)),
			require.WithPathResolver(fsPathResolver),
		)
	default:
		// Deny arbitrary host filesystem reads by default during SSR.
		reqOpts = append(reqOpts, require.WithLoader(denyFileLoader))
	}

	reg := require.NewRegistry(reqOpts...)

	// Override process / node:process so host os.Environ() cannot leak even if
	// another package in the binary imports github.com/dop251/goja_nodejs/process.
	reg.RegisterNativeModule("process", sandboxedProcessLoader)
	reg.RegisterNativeModule("node:process", sandboxedProcessLoader)

	// Bridge console / node:console so require("console") matches global console behavior.
	consoleLoader := makeConsoleLoader(opts.EnableConsole, opts.Logger)
	reg.RegisterNativeModule(console.ModuleName, consoleLoader)
	reg.RegisterNativeModule("node:"+console.ModuleName, consoleLoader)

	for name, loader := range opts.NativeModules {
		if loader != nil {
			reg.RegisterNativeModule(name, loader)
		}
	}

	return reg
}

func denyFileLoader(string) ([]byte, error) {
	return nil, require.ModuleFileDoesNotExistError
}

func fsPathResolver(base, modPath string) string {
	base = filepath.ToSlash(base)
	modPath = filepath.ToSlash(modPath)
	if strings.HasPrefix(modPath, "/") {
		return path.Clean(strings.TrimPrefix(modPath, "/"))
	}
	if base == "" || base == "." {
		return path.Clean(modPath)
	}
	return path.Clean(path.Join(base, modPath))
}

func fsSourceLoader(fsys fs.FS) require.SourceLoader {
	return func(p string) ([]byte, error) {
		clean := strings.TrimPrefix(path.Clean(filepath.ToSlash(p)), "/")
		if !fs.ValidPath(clean) {
			return nil, require.ModuleFileDoesNotExistError
		}
		info, err := fs.Stat(fsys, clean)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, require.ModuleFileDoesNotExistError
			}
			return nil, err
		}
		if info.IsDir() {
			return nil, require.ModuleFileDoesNotExistError
		}
		data, err := fs.ReadFile(fsys, clean)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, require.ModuleFileDoesNotExistError
			}
			return nil, err
		}
		return data, nil
	}
}

func applyAllowlistedEnv(vm *goja.Runtime, env map[string]string) {
	if len(env) == 0 {
		return
	}
	procVal := vm.Get("process")
	var procObj *goja.Object
	if procVal == nil || goja.IsUndefined(procVal) || goja.IsNull(procVal) {
		procObj = vm.NewObject()
		_ = vm.Set("process", procObj)
	} else {
		procObj = procVal.ToObject(vm)
	}

	envVal := procObj.Get("env")
	var envObj *goja.Object
	if envVal == nil || goja.IsUndefined(envVal) || goja.IsNull(envVal) {
		envObj = vm.NewObject()
		_ = envObj.Set("NODE_ENV", "production")
		_ = procObj.Set("env", envObj)
	} else {
		envObj = envVal.ToObject(vm)
	}

	for k, v := range env {
		_ = envObj.Set(k, v)
	}
}

func sandboxedProcessLoader(vm *goja.Runtime, module *goja.Object) {
	procVal := vm.Get("process")
	if procVal == nil || goja.IsUndefined(procVal) || goja.IsNull(procVal) {
		proc := vm.NewObject()
		env := vm.NewObject()
		_ = env.Set("NODE_ENV", "production")
		_ = proc.Set("env", env)
		procVal = proc
	}
	_ = module.Set("exports", procVal)
}

func makeConsoleLoader(enableFormatted bool, logger func(level string, args ...any)) require.ModuleLoader {
	return func(vm *goja.Runtime, module *goja.Object) {
		if !enableFormatted {
			if existing := vm.Get("console"); existing != nil && !goja.IsUndefined(existing) && !goja.IsNull(existing) {
				_ = module.Set("exports", existing)
				return
			}
		}

		if logger != nil {
			u := util.New(vm)
			exports := module.Get("exports").(*goja.Object)
			for _, level := range []string{"log", "info", "warn", "error", "debug", "trace", "dir"} {
				lvl := level
				_ = exports.Set(lvl, func(call goja.FunctionCall) goja.Value {
					logger(lvl, formatConsoleArgs(u, call.Arguments))
					return goja.Undefined()
				})
			}
			return
		}

		console.Require(vm, module)
		exports := module.Get("exports").(*goja.Object)
		if logFn := exports.Get("log"); logFn != nil && !goja.IsUndefined(logFn) {
			if v := exports.Get("trace"); v == nil || goja.IsUndefined(v) {
				_ = exports.Set("trace", logFn)
			}
			if v := exports.Get("dir"); v == nil || goja.IsUndefined(v) {
				_ = exports.Set("dir", logFn)
			}
		}
	}
}

func formatConsoleArgs(u *util.Util, args []goja.Value) string {
	if len(args) == 0 {
		return ""
	}
	var b bytes.Buffer
	u.Format(&b, fmt.Sprint(args[0].String()), args[1:]...)
	return b.String()
}
