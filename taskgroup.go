package slots

import "sync"

// TaskGroup tracks asynchronous work started during a pool callback.
//
// A TaskGroup is created by Pool.With and passed to the callback as its second
// argument. Callers should not construct or retain one themselves. The group
// starts with a root task representing the callback itself; that keeps the
// internal WaitGroup counter positive while the callback can still register
// work. Pool.With waits for the root task and every task registered through Go
// before it clears and reclaims the slot.
//
// Registration rules:
//
//   - Go may be called from the callback or from an already registered task.
//   - A task must register all of its children before it returns.
//   - Untracked goroutines must not call Go or use the pooled pointer.
//
// The group tracks completion only. It is not a mutex, does not serialize
// access to the pooled object, and carries no cancellation or error
// propagation. A panic inside a function passed to Go is not recovered here;
// as with any unrecovered goroutine panic, it follows normal Go behaviour.
type TaskGroup struct {
	// wg is positive from the root Add until the callback has returned and all
	// registered tasks have called Done. The root task keeps it positive so
	// Add calls from nested tasks are valid even while Wait is already blocked.
	wg sync.WaitGroup
}

// Go starts fn in a new goroutine and tracks it in the group.
//
// Add is called on the spawning goroutine before the new goroutine starts, so
// the counter cannot reach zero while fn is still able to register children.
// Done is deferred, so the group is released even if fn panics. Go itself
// allocates the goroutine and its closure; that cost is inherent to spawning
// concurrent work, not to slot bookkeeping.
//
// fn must not use the pooled pointer after it returns, and must register any
// child tasks before returning.
func (g *TaskGroup) Go(fn func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		fn()
	}()
}
