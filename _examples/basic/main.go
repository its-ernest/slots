// Command basic is a small end-to-end demonstration of slots: reuse of a
// pooled Request, asynchronous work registered on the TaskGroup, capacity
// exhaustion returning false, and zeroing of slots between uses.
package main

import (
	"fmt"

	"github.com/its-ernest/slots"
)

type Request struct {
	ID      int
	Payload string
}

var pool slots.Pool64[Request]

func main() {
	fmt.Printf("cap=%d len=%d\n", pool.Cap(), pool.Len())

	// Sequential use + tracked async work. With() waits for tasks
	// before reclaiming/clearing the slot, so req is safe to touch.
	for i := 1; i <= 3; i++ {
		ok := pool.With(func(req *Request, tasks *slots.TaskGroup) {
			req.ID = i
			req.Payload = fmt.Sprintf("data-%d", i)
			tasks.Go(func() {
				fmt.Printf("  task: id=%d payload=%s (len=%d)\n", req.ID, req.Payload, pool.Len())
			})
			tasks.Go(func() { fmt.Printf("  task: id=%d done\n", req.ID) })
		})
		fmt.Printf("req %d ok=%v len_after=%d\n", i, ok, pool.Len())
	}

	// Pool-full: Pool16 nested 16 deep, 17th must fail.
	var small slots.Pool16[int]
	var dive func(depth int) bool
	dive = func(depth int) bool {
		return small.With(func(_ *int, _ *slots.TaskGroup) {
			if depth < 15 { // depth 15 holds the 16th/last slot
				dive(depth + 1)
			} else {
				fmt.Printf("full: len=%d 17th_ok=%v\n", small.Len(),
					small.With(func(*int, *slots.TaskGroup) {}))
			}
		})
	}
	dive(0)
	fmt.Printf("small after: len=%d (slot was cleared before reuse)\n", small.Len())
	small.With(func(v *int, _ *slots.TaskGroup) { fmt.Printf("reused slot value=%d (want 0)\n", *v) })
}
