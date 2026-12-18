package slots

import "sync"

// TaskGroup coordinates asynchronous work spawned within a pool callback.
type TaskGroup struct {
	wg sync.WaitGroup
}

// Go spawns a new asynchronous task tracked by the TaskGroup.
// The task must be registered before the callback or parent task returns.
func (g *TaskGroup) Go(fn func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		fn()
	}()
}
