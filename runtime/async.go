package runtime

import (
	"context"
	"errors"
	"slices"
	"sync"
)

var (
	// ErrNoActiveRun indicates dispatch during initialization or cleanup.
	ErrNoActiveRun = errors.New("pbssr: DispatchAsync called outside active run")
	// ErrPendingAsyncLimit indicates that this run has too many unsettled tasks.
	ErrPendingAsyncLimit = errors.New("pbssr: pending async task limit reached")
	// ErrAsyncWorkerLimit indicates that all runtime worker slots are occupied.
	ErrAsyncWorkerLimit = errors.New("pbssr: async worker limit reached")
)

// Each run gets a distinct queue. Its identity is the generation tag carried
// by workers and cancel handles. Neither needs a reference back to the VM.
type asyncRun struct {
	pending map[*asyncTask]struct{} // only the owner adds and removes tasks

	// Workers publish under mu. Cancellation removes even already queued
	// results, so neither the queue nor cleanup costs grow with total calls.
	mu    sync.Mutex
	ready []asyncResult
	wake  chan struct{}
}

type asyncTask struct {
	cancel   context.CancelFunc
	asyncCtx asyncSnapshot // owner-only: captured in DispatchAsync, restored in completeNext
}

type asyncResult struct {
	task     *asyncTask
	complete func()
	panicked any
}

// DispatchAsync admits a task without waiting. On failure it returns nil and
// an error without launching work, so callers can reject a JS promise or
// report the failure directly instead of panicking the run.
//
// The returned cancel handle has type context.CancelFunc, but calling it (like
// every VM operation) is owner-only and not goroutine-safe: invoke it only on
// the goroutine that currently owns the VM, such as from an AbortSignal
// listener or a completion callback. Cancellation is idempotent on the owner,
// frees pending capacity immediately, and suppresses completion even after the
// worker has returned.
//
// fn must use only Go data, honor its context and release its own resources.
// Await invokes the returned completion at most once on the owner, or forwards
// a worker panic there. A canceled or expired task may never be observed.
func (v *VM) DispatchAsync(fn func(context.Context) func()) (context.CancelFunc, error) {
	run := v.asyncDone
	if run == nil {
		return nil, ErrNoActiveRun
	}
	if err := v.activeCtx.Err(); err != nil {
		return nil, err
	}
	if len(run.pending) >= v.maxPendingAsync {
		return nil, ErrPendingAsyncLimit
	}
	workers := v.workers
	select {
	case workers <- struct{}{}:
	default:
		return nil, ErrAsyncWorkerLimit
	}

	// Capture can call a host extension. Until the worker takes ownership,
	// release the slot if setup panics.
	started := false
	defer func() {
		if !started {
			<-workers
		}
	}()
	snap := v.captureAsyncContext()
	workerCtx, cancelWorker := context.WithCancel(v.subCtx)
	task := &asyncTask{cancel: cancelWorker, asyncCtx: snap}
	run.pending[task] = struct{}{}
	v.activity.Go(func() {
		result := asyncResult{task: task}
		defer func() {
			result.panicked = recover()
			run.publish(workerCtx, result, workers)
		}()
		result.complete = fn(workerCtx)
	})
	started = true
	return context.CancelFunc(func() { run.cancel(task) }), nil
}

// Publish on worker exit. Release the slot before unlocking so even a
// completion that immediately dispatches again can use the freed slot.
func (r *asyncRun) publish(ctx context.Context, result asyncResult, workers chan struct{}) {
	r.mu.Lock()
	if ctx.Err() == nil {
		r.ready = append(r.ready, result)
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
	<-workers
	r.mu.Unlock()
}

func (r *asyncRun) finish(task *asyncTask) {
	delete(r.pending, task)
	task.cancel()
	task.cancel = nil
	task.asyncCtx = asyncSnapshot{}
}

func (r *asyncRun) cancel(task *asyncTask) {
	if task.cancel == nil {
		return
	}
	r.finish(task)
	r.mu.Lock()
	r.ready = slices.DeleteFunc(r.ready, func(res asyncResult) bool { return res.task == task })
	r.mu.Unlock()
}

// The owner has canceled the parent context. No later publication can pass
// the context check under mu, even if a worker ignores cancellation.
func (r *asyncRun) close() {
	for task := range r.pending {
		task.cancel = nil
		task.asyncCtx = asyncSnapshot{}
	}
	r.pending = nil
	r.mu.Lock()
	r.ready = nil
	r.mu.Unlock()
}

// tryCompleteNext performs one non-blocking owner-side dequeue of a ready
// completion. It reports whether a completion was consumed. Callers multiplex
// due timers and context cancellation between calls before blocking on wake.
func (r *asyncRun) tryCompleteNext(ctx context.Context, v *VM) (bool, error) {
	r.mu.Lock()
	if len(r.ready) == 0 {
		r.mu.Unlock()
		return false, nil
	}
	result := r.ready[0]
	r.ready[0] = asyncResult{}
	r.ready = r.ready[1:]
	r.mu.Unlock()

	snap := result.task.asyncCtx
	r.finish(result.task)
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return true, err
		}
	}
	if result.panicked != nil {
		panic(result.panicked)
	}
	if result.complete != nil {
		func() {
			release := v.restoreAsyncContext(snap)
			defer release()
			result.complete()
		}()
	}
	return true, nil
}

// completeNext waits until one completion is processed or ctx is canceled.
// Await uses tryCompleteNext directly so it can interleave timers fairly.
func (r *asyncRun) completeNext(ctx context.Context, v *VM) error {
	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	for {
		done, err := r.tryCompleteNext(ctx, v)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		select {
		case <-r.wake:
		case <-ctxDone:
			if ctx != nil {
				return ctx.Err()
			}
			return nil
		}
	}
}
