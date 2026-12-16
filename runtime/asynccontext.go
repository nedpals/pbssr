package runtime

import "errors"

var (
	// ErrNilAsyncContextProvider is returned when SetAsyncContextProvider is called with nil.
	ErrNilAsyncContextProvider = errors.New("pbssr: async context provider must not be nil")

	// ErrDuplicateAsyncContextProvider is returned when a second async context
	// provider is registered on a VM that already has one.
	ErrDuplicateAsyncContextProvider = errors.New("pbssr: async context provider already registered on VM")

	// ErrDisposedVM is returned when a VM configuration method is called after disposal.
	ErrDisposedVM = errors.New("pbssr: VM is disposed")
)

// AsyncContextProvider bridges an optional async-context implementation
// (such as pbssr/asynccontext) into a single runtime.VM.
//
// All methods execute exclusively on the goroutine currently owning the VM.
// Snapshots returned by Capture must be immutable (for example copy-on-write
// maps) so sibling async branches cannot clobber each other.
//
// Restore installs snapshot as the active async context (or clears it when
// snapshot is nil) and returns an optional release function that restores the
// previous context. Returning a nil release function is allowed.
//
// Async context is a convenience for propagating request-scoped values across
// async boundaries; it is NOT a security isolation boundary. Authenticated or
// private requests still require fresh VMs.
type AsyncContextProvider interface {
	Capture() any
	Restore(snapshot any) (release func())
}

// StreamContextProvider is an optional extension implemented by providers that
// can expose a request-scoped context for host-driven lazy work, such as
// ReadableStream pulls and cancellation. The host restores the captured context
// only while invoking those lazy callbacks during the same VM run; it is
// propagation, never an isolation boundary.
type StreamContextProvider interface {
	CaptureStreamContext() any
}

// AsyncContextToken is an opaque, generation-bound async context snapshot.
// Tokens become inert after their VM run ends, resets, is recycled or disposed.
type AsyncContextToken struct {
	snapshot asyncSnapshot
}

// asyncSnapshot pairs a provider snapshot with the VM run generation that
// created it so stale snapshots from prior, canceled, or retired runs are
// discarded rather than resurrected.
type asyncSnapshot struct {
	gen   uint64
	value any
}

// vmAsyncTracker is the single runtime-owned Goja AsyncContextTracker adapter
// per VM. It translates Goja's Grab/Resumed/Exited hooks into generation-checked
// Capture/Restore calls on the VM's registered AsyncContextProvider.
type vmAsyncTracker struct {
	vm       *VM
	releases []func()
}

func (t *vmAsyncTracker) Grab() any {
	return t.vm.captureAsyncContext()
}

func (t *vmAsyncTracker) Resumed(trackingObj any) {
	snap, _ := trackingObj.(asyncSnapshot)
	release := t.vm.restoreAsyncContext(snap)
	t.releases = append(t.releases, release)
}

func (t *vmAsyncTracker) Exited() {
	n := len(t.releases)
	if n == 0 {
		return
	}
	release := t.releases[n-1]
	t.releases[n-1] = nil
	t.releases = t.releases[:n-1]
	if release != nil {
		release()
	}
}

// unwind restores any unbalanced Resumed frames left behind if Goja aborted a
// Promise reaction job via panic or InterruptedError before calling Exited.
func (t *vmAsyncTracker) unwind() {
	for i := len(t.releases) - 1; i >= 0; i-- {
		release := t.releases[i]
		t.releases[i] = nil
		if release != nil {
			release()
		}
	}
	t.releases = t.releases[:0]
}

func noopAsyncRelease() {}

// SetAsyncContextProvider registers the optional AsyncContextProvider for this VM
// and attaches the runtime-owned Goja AsyncContextTracker adapter.
//
// Only one provider may be registered per VM; calling SetAsyncContextProvider a
// second time returns ErrDuplicateAsyncContextProvider without overwriting the
// existing provider. Call this during Module.InitVM while owning the VM.
func (v *VM) SetAsyncContextProvider(provider AsyncContextProvider) error {
	if v == nil || v.vm == nil {
		return errors.New("pbssr: nil VM")
	}
	if v.phase == vmPhaseDisposed {
		return ErrDisposedVM
	}
	if provider == nil {
		return ErrNilAsyncContextProvider
	}
	if v.asyncProvider != nil {
		return ErrDuplicateAsyncContextProvider
	}
	tracker := &vmAsyncTracker{vm: v}
	v.asyncProvider = provider
	v.asyncTracker = tracker
	v.vm.SetAsyncContextTracker(tracker)
	return nil
}

func (v *VM) captureAsyncContext() asyncSnapshot {
	if v == nil || v.asyncProvider == nil || v.phase == vmPhaseDisposed {
		return asyncSnapshot{}
	}
	if v.activeCtx != nil && v.activeCtx.Err() != nil {
		return asyncSnapshot{}
	}
	return asyncSnapshot{
		gen:   v.runGen,
		value: v.asyncProvider.Capture(),
	}
}

func (v *VM) restoreAsyncContext(snap asyncSnapshot) func() {
	if v == nil || v.asyncProvider == nil || v.phase == vmPhaseDisposed {
		return noopAsyncRelease
	}
	var value any
	if snap.gen != 0 && snap.gen == v.runGen && (v.activeCtx == nil || v.activeCtx.Err() == nil) {
		value = snap.value
	}
	release := v.asyncProvider.Restore(value)
	if release == nil {
		return noopAsyncRelease
	}
	return release
}

// CaptureStreamAsyncContext captures the provider's request-scoped streaming
// context (or the current context when no stream extension is installed). The
// token is tagged with the active run generation.
func (v *VM) CaptureStreamAsyncContext() AsyncContextToken {
	if v == nil || v.asyncProvider == nil || v.phase == vmPhaseDisposed {
		return AsyncContextToken{}
	}
	if provider, ok := v.asyncProvider.(StreamContextProvider); ok {
		if value := provider.CaptureStreamContext(); value != nil {
			return AsyncContextToken{snapshot: asyncSnapshot{gen: v.runGen, value: value}}
		}
	}
	return AsyncContextToken{snapshot: v.captureAsyncContext()}
}

// RestoreStreamAsyncContext restores a token while invoking lazy stream
// callbacks on the VM owner. A generation mismatch after run end, reset,
// recycle or disposal makes the token inert. Cancellation of the active run
// does not suppress cleanup callbacks (such as stream cancellation) within
// that same run.
func (v *VM) RestoreStreamAsyncContext(token AsyncContextToken) func() {
	if v == nil || v.asyncProvider == nil || v.phase != vmPhaseRunning {
		return noopAsyncRelease
	}
	var value any
	if token.snapshot.gen != 0 && token.snapshot.gen == v.runGen {
		value = token.snapshot.value
	}
	release := v.asyncProvider.Restore(value)
	if release == nil {
		return noopAsyncRelease
	}
	return release
}

// invalidateAsyncContext advances the VM generation so any previously captured
// snapshots become expired, and unwinds any unbalanced Goja tracker frames.
func (v *VM) invalidateAsyncContext() {
	if v == nil {
		return
	}
	v.runGen++
	if v.asyncTracker != nil {
		v.asyncTracker.unwind()
	}
}
