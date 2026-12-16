// Package nodejs provides an optional goja_nodejs integration for pbssr.
//
// Pass New(Options) into runtime.Config.Modules (or pbssr.Config.Runtime.Modules)
// to attach a per-runtime sandboxed require.Registry across pooled VMs and enable
// safe Node.js compatibility modules (buffer, util, url, and opt-in formatted
// console) while keeping pbssr's non-blocking SSR timers, sandboxed process.env,
// and Web Platform URL/URLSearchParams intact by default. Init(Options) remains
// available as the raw *goja.Runtime OnInitVM escape hatch.
//
// Note: goja_nodejs/eventloop and goja_nodejs/process are intentionally not enabled.
// eventloop creates and owns its own goja.Runtime and blocks on non-zero timers, which
// conflicts with pbssr's VM pool and SSR render lifecycle. goja_nodejs/process exposes
// the entire host os.Environ() into SSR JavaScript.
//
// # Ownership & Concurrency
//
// [New] defensively clones Options.Env and Options.NativeModules and constructs a
// separate per-VM require.Registry during VM initialization (never an ambient global
// registry). The returned [runtime.Module] is safe to share across concurrent VMs in
// a [runtime.Runtime].
//
// # Zero-Value Behavior
//
// Zero-value [Options] enables safe Node compatibility modules (buffer, util, url),
// keeps pbssr's sandboxed process.env (empty env) and Web Platform URL/console intact,
// and blocks filesystem loading.
//
// # Failure Semantics
//
// Invalid native module names, duplicate registry installations on the same VM, or
// conflicting global overrides fail VM initialization with sentinel errors such as
// [ErrInvalidNativeModule], [ErrDuplicateRegistry], [ErrAsyncLocalStorageRequiresModule],
// or [runtime.ErrGlobalConflict].
package nodejs

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/buffer"
	"github.com/dop251/goja_nodejs/console"
	"github.com/dop251/goja_nodejs/require"
	nodeurl "github.com/dop251/goja_nodejs/url"
	"github.com/dop251/goja_nodejs/util"
	"github.com/nedpals/playground/pbssr/asynccontext"
	"github.com/nedpals/playground/pbssr/runtime"
)

var (
	// ErrInvalidNativeModule indicates an empty native module name or nil loader
	// in Options.NativeModules.
	ErrInvalidNativeModule = errors.New("pbssr/nodejs: invalid native module")

	// ErrNativeModuleConflict indicates an Options.NativeModules entry conflicts
	// with a sandboxed builtin managed by pbssr/nodejs's default registry.
	ErrNativeModuleConflict = errors.New("pbssr/nodejs: native module conflict")

	// ErrDuplicateRegistry indicates require() is already installed on a VM,
	// such as when two nodejs modules or hooks are attached to the same runtime.
	ErrDuplicateRegistry = errors.New("pbssr/nodejs: duplicate require registry on VM")

	// ErrAsyncLocalStorageRequiresModule indicates EnableAsyncLocalStorage was
	// requested via nodejs.Init instead of nodejs.New. AsyncLocalStorage requires
	// *runtime.VM lifecycle hooks and async context tracking, which raw
	// *goja.Runtime OnInitVM hooks do not have.
	ErrAsyncLocalStorageRequiresModule = errors.New("pbssr/nodejs: EnableAsyncLocalStorage requires nodejs.New(Options) in runtime.Config.Modules (nodejs.Init lacks *runtime.VM lifecycle access)")
)

// Options configures the goja_nodejs modules installed by New or Init.
type Options struct {
	// Registry optionally supplies a trusted goja_nodejs require.Registry.
	// A supplied registry controls its own loaders and process modules. PBSSR's
	// default file-loading restriction and process module bindings only apply
	// when New/Init constructs the registry.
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

	// NativeModules optionally registers custom Go-backed modules on the
	// per-runtime registry. The map is cloned defensively at construction.
	// Names must be non-empty with non-nil loaders; when Registry is nil,
	// overriding sandboxed builtins ("process", "node:process", "console",
	// "node:console") returns ErrNativeModuleConflict.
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
	// (preserving log, info, warn, error, debug, trace, and dir). When Logger is set
	// (or when New attaches to a runtime with Config.Logger), formatted output is
	// routed to that logger instead of stdout/stderr.
	EnableConsole bool

	// Logger receives formatted console output when EnableConsole is true.
	// Uses the same signature as runtime.Config.Logger / pbssr.Config.Logger.
	Logger func(level string, args ...any)

	// Env optionally adds allowlisted key/value pairs to process.env (merged on top
	// of pbssr's default NODE_ENV="production") without exposing host os.Environ().
	// The map is cloned defensively at construction.
	Env map[string]string

	// EnableAsyncLocalStorage opts into a minimal node:async_hooks / async_hooks
	// module exporting { AsyncLocalStorage } (run and getStore only), wired into
	// pbssr/runtime's per-VM AsyncContextTracker adapter.
	//
	// Requires nodejs.New(Options) in runtime.Config.Modules; calling nodejs.Init
	// with EnableAsyncLocalStorage fails with ErrAsyncLocalStorageRequiresModule.
	// Unsupported Node async_hooks APIs (enterWith, exit, disable, bind, snapshot,
	// AsyncResource, createHook, executionAsyncId) are omitted rather than stubbed.
	//
	// AsyncLocalStorage is NOT a security isolation boundary. Authenticated or
	// private requests still require fresh VMs.
	EnableAsyncLocalStorage bool
}

type module struct {
	opts    Options
	envCopy map[string]string
	reg     *require.Registry
	initErr error

	loggerMu  sync.RWMutex
	vmLoggers map[*goja.Runtime]func(level string, args ...any)

	alsMu sync.RWMutex
	vmALS map[*goja.Runtime]*goja.Object
}

func newModule(opts Options) *module {
	envCopy := maps.Clone(opts.Env)
	nativeCopy := maps.Clone(opts.NativeModules)
	opts.Env = nil
	opts.NativeModules = nil

	m := &module{
		opts:    opts,
		envCopy: envCopy,
	}
	m.reg, m.initErr = m.buildRegistry(nativeCopy)
	return m
}

// New builds a runtime.Module that enables selected goja_nodejs modules on every
// VM created by a runtime.Runtime or pbssr.Renderer.
//
// Each New call constructs its own per-runtime require.Registry (never an ambient
// process-wide registry), shared safely across that runtime's pooled VMs while
// each VM receives its own isolated CommonJS module instance cache. Options.Env
// and Options.NativeModules are cloned defensively at construction.
func New(opts Options) runtime.Module {
	return newModule(opts)
}

// Init builds a raw *goja.Runtime OnInitVM escape hatch that enables selected
// goja_nodejs modules on every VM created by a runtime.Runtime or pbssr.Renderer.
// Prefer New(opts) in runtime.Config.Modules for standard module composition.
//
// The underlying require.Registry is created per Init call and shared safely
// across pooled VMs, while each VM receives its own isolated module instance cache.
func Init(opts Options) func(*goja.Runtime) error {
	m := newModule(opts)
	return func(vm *goja.Runtime) error {
		if vm == nil {
			return errors.New("pbssr/nodejs: nil goja runtime")
		}
		if m.opts.EnableAsyncLocalStorage {
			return ErrAsyncLocalStorageRequiresModule
		}
		if m.initErr != nil {
			return m.initErr
		}
		return m.initGoja(vm)
	}
}

// Capabilities declares the installed goja_nodejs module subsets honestly.
// Optional features are reported only when enabled by Options; partial support
// never claims full Node.js compatibility, and capability metadata is not
// authorization for any host operation.
func (m *module) Capabilities() []runtime.Capability {
	caps := []runtime.Capability{
		{
			ID:     "node.require",
			Status: runtime.CapabilityPartial,
			Notes:  "sandboxed per-runtime CommonJS require for declared core/native modules; filesystem loading denied by default and no native ESM loader",
		},
		{
			ID:     "node.buffer",
			Status: runtime.CapabilityPartial,
			Notes:  "goja_nodejs Buffer subset via require('buffer')/require('node:buffer'); global Buffer is installed unless DisableBuffer is set",
		},
		{
			ID:     "node.util",
			Status: runtime.CapabilityPartial,
			Notes:  "goja_nodejs util.format subset via require('util')/require('node:util')",
		},
		{
			ID:     "node.url",
			Status: runtime.CapabilityPartial,
			Notes:  "goja_nodejs/url subset via require('url')/require('node:url'); global URL/URLSearchParams replacement requires EnableGlobalURL",
		},
		{
			ID:     "node.console",
			Status: runtime.CapabilityPartial,
			Notes:  "require('console')/require('node:console') bridge; util-backed formatted global console replacement requires EnableConsole",
		},
	}
	if m.opts.EnableGlobalURL {
		caps = append(caps, runtime.Capability{
			ID:     "node.url.global",
			Status: runtime.CapabilityPartial,
			Notes:  "goja_nodejs global URL and URLSearchParams replacement enabled; static URL.canParse/URL.parse are not provided by goja_nodejs/url",
		})
	}
	if m.opts.EnableAsyncLocalStorage {
		caps = append(caps, asynccontext.Capabilities()...)
	}
	return caps
}

// GlobalOverrides explicitly declares intentional core global replacements for
// configured nodejs options: EnableGlobalURL replaces URL and URLSearchParams,
// and EnableConsole replaces console. Other global writes fail fast in the
// runtime collision policy.
func (m *module) GlobalOverrides() []string {
	var overrides []string
	if m.opts.EnableGlobalURL {
		overrides = append(overrides, "URL", "URLSearchParams")
	}
	if m.opts.EnableConsole {
		overrides = append(overrides, "console")
	}
	return overrides
}

// InitVM implements runtime.Module.
func (m *module) InitVM(v *runtime.VM) error {
	if v == nil || v.Goja() == nil {
		return errors.New("pbssr/nodejs: nil runtime VM")
	}
	if m.initErr != nil {
		return m.initErr
	}

	gojaVM := v.Goja()
	if existing := gojaVM.Get("require"); existing != nil && !goja.IsUndefined(existing) && !goja.IsNull(existing) {
		return fmt.Errorf("%w: require() is already installed on this VM; combine NativeModules into one nodejs.New(Options) module", ErrDuplicateRegistry)
	}

	if m.opts.EnableAsyncLocalStorage {
		ctor, err := asynccontext.Attach(v)
		if err != nil {
			return fmt.Errorf("pbssr/nodejs: enable async_hooks: %w", err)
		}
		m.setVMALS(gojaVM, ctor)
		v.OnDispose(func() {
			m.deleteVMALS(gojaVM)
		})
	}

	if m.opts.EnableConsole && m.opts.Logger == nil {
		if logger := v.Logger(); logger != nil {
			m.setVMLogger(gojaVM, logger)
			v.OnDispose(func() {
				m.deleteVMLogger(gojaVM)
			})
		}
	}

	return m.initGoja(gojaVM)
}

func (m *module) initGoja(vm *goja.Runtime) error {
	if existing := vm.Get("require"); existing != nil && !goja.IsUndefined(existing) && !goja.IsNull(existing) {
		return fmt.Errorf("%w: require() is already installed on this VM; combine NativeModules into one nodejs.New(Options) module", ErrDuplicateRegistry)
	}

	applyAllowlistedEnv(vm, m.envCopy)
	m.reg.Enable(vm)

	if !m.opts.DisableBuffer {
		buffer.Enable(vm)
	}
	if m.opts.EnableGlobalURL {
		nodeurl.Enable(vm)
	}
	if m.opts.EnableConsole {
		console.Enable(vm)
	}

	return nil
}

func (m *module) setVMLogger(vm *goja.Runtime, logger func(level string, args ...any)) {
	m.loggerMu.Lock()
	if m.vmLoggers == nil {
		m.vmLoggers = make(map[*goja.Runtime]func(level string, args ...any))
	}
	m.vmLoggers[vm] = logger
	m.loggerMu.Unlock()
}

func (m *module) deleteVMLogger(vm *goja.Runtime) {
	m.loggerMu.Lock()
	delete(m.vmLoggers, vm)
	m.loggerMu.Unlock()
}

func (m *module) vmLogger(vm *goja.Runtime) func(level string, args ...any) {
	m.loggerMu.RLock()
	logger := m.vmLoggers[vm]
	m.loggerMu.RUnlock()
	return logger
}

func (m *module) setVMALS(vm *goja.Runtime, ctor *goja.Object) {
	m.alsMu.Lock()
	if m.vmALS == nil {
		m.vmALS = make(map[*goja.Runtime]*goja.Object)
	}
	m.vmALS[vm] = ctor
	m.alsMu.Unlock()
}

func (m *module) deleteVMALS(vm *goja.Runtime) {
	m.alsMu.Lock()
	delete(m.vmALS, vm)
	m.alsMu.Unlock()
}

func (m *module) vmALSConstructor(vm *goja.Runtime) *goja.Object {
	m.alsMu.RLock()
	ctor := m.vmALS[vm]
	m.alsMu.RUnlock()
	return ctor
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

func isReservedBuiltin(name string) bool {
	switch name {
	case "process", "node:process", console.ModuleName, "node:" + console.ModuleName:
		return true
	default:
		return false
	}
}

func (m *module) buildRegistry(nativeModules map[string]require.ModuleLoader) (*require.Registry, error) {
	names := slices.Sorted(maps.Keys(nativeModules))
	canonicalNames := make(map[string]string, len(names))
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%w: native module name must not be empty", ErrInvalidNativeModule)
		}
		if nativeModules[name] == nil {
			return nil, fmt.Errorf("%w: native module %q has nil loader", ErrInvalidNativeModule, name)
		}
		// Match goja_nodejs's normalization before checking ownership.
		canonical := path.Clean(name)
		if previous, ok := canonicalNames[canonical]; ok {
			return nil, fmt.Errorf("%w: %q and %q resolve to the same native module", ErrNativeModuleConflict, previous, name)
		}
		canonicalNames[canonical] = name
		if m.opts.Registry == nil && isReservedBuiltin(canonical) {
			return nil, fmt.Errorf("%w: %q is managed by the default sandboxed registry (supply Options.Registry to override)", ErrNativeModuleConflict, name)
		}
		if m.opts.EnableAsyncLocalStorage && (canonical == "async_hooks" || canonical == "node:async_hooks") {
			return nil, fmt.Errorf("%w: %q is managed by EnableAsyncLocalStorage", ErrNativeModuleConflict, name)
		}
	}

	if m.opts.Registry != nil {
		if m.opts.EnableAsyncLocalStorage {
			asyncHooksLoader := m.makeAsyncHooksLoader()
			m.opts.Registry.RegisterNativeModule("async_hooks", asyncHooksLoader)
			m.opts.Registry.RegisterNativeModule("node:async_hooks", asyncHooksLoader)
		}
		for _, name := range names {
			m.opts.Registry.RegisterNativeModule(name, nativeModules[name])
		}
		return m.opts.Registry, nil
	}

	var reqOpts []require.Option
	switch {
	case m.opts.SourceLoader != nil:
		reqOpts = append(reqOpts, require.WithLoader(m.opts.SourceLoader))
		if m.opts.PathResolver != nil {
			reqOpts = append(reqOpts, require.WithPathResolver(m.opts.PathResolver))
		}
	case m.opts.FS != nil:
		reqOpts = append(reqOpts,
			require.WithLoader(fsSourceLoader(m.opts.FS)),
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
	consoleLoader := m.makeConsoleLoader()
	reg.RegisterNativeModule(console.ModuleName, consoleLoader)
	reg.RegisterNativeModule("node:"+console.ModuleName, consoleLoader)

	if m.opts.EnableAsyncLocalStorage {
		asyncHooksLoader := m.makeAsyncHooksLoader()
		reg.RegisterNativeModule("async_hooks", asyncHooksLoader)
		reg.RegisterNativeModule("node:async_hooks", asyncHooksLoader)
	}

	for _, name := range names {
		reg.RegisterNativeModule(name, nativeModules[name])
	}

	return reg, nil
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

func (m *module) makeConsoleLoader() require.ModuleLoader {
	enableFormatted := m.opts.EnableConsole
	return func(vm *goja.Runtime, module *goja.Object) {
		if !enableFormatted {
			if existing := vm.Get("console"); existing != nil && !goja.IsUndefined(existing) && !goja.IsNull(existing) {
				_ = module.Set("exports", existing)
				return
			}
		}

		logger := m.opts.Logger
		if logger == nil {
			logger = m.vmLogger(vm)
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

func (m *module) makeAsyncHooksLoader() require.ModuleLoader {
	return func(vm *goja.Runtime, mod *goja.Object) {
		ctor := m.vmALSConstructor(vm)
		if ctor == nil {
			panic(vm.NewTypeError("pbssr/nodejs: node:async_hooks is unavailable on this VM"))
		}
		exports := mod.Get("exports").(*goja.Object)
		_ = exports.Set("AsyncLocalStorage", ctor)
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
