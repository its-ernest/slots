// Manual benchmark: heap vs slots vs sync.Pool, serial + parallel.
// Usage: go run ./_examples/benchmark [-n 200000] [-workers 8]
//
//	go run ./_examples/benchmark -n 2000000 -workers 16
//
// Caveats: heap scenario forces a real escape (lastHeap) so it isn't
// optimized away. slots is 0 mallocs/op: the TaskGroup lives inside the
// slot instead of escaping per call. TaskGroup.Go still allocates a
// goroutine (not exercised here). Every touch calls a shared atomic sink,
// which inflates parallel timings for all scenarios equally. Not a
// substitute for `go test -bench=.` (see _examples/README.md).
package main

import (
	"flag"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/its-ernest/slots"
)

type Item struct {
	ID      int64
	Payload [1024]byte // ~1 KiB, pointer-free
}

var sink atomic.Int64
var lastHeap atomic.Pointer[Item] // forces heap escape (else &Item{} is optimized away)

func touch(p *Item, i int) {
	p.ID = int64(i)
	p.Payload[0] = byte(i)
	p.Payload[512] = byte(i >> 8)
	sink.Add(p.ID) // per-op atomic: same cost in all scenarios
}

var (
	slotPool slots.Pool256[Item]
	syncPool = sync.Pool{New: func() any { return &Item{} }}
)

func report(name string, n int, d time.Duration, mallocs uint64) {
	fmt.Printf("%-28s %10.1f ns/op  %8.2f Mops/s  %6.2f mallocs/op  (%s)\n",
		name, float64(d.Nanoseconds())/float64(n),
		float64(n)/d.Seconds()/1e6, float64(mallocs)/float64(n), d.Round(time.Millisecond))
}

func bench(name string, n int, fn func(i int)) {
	runtime.GC()
	var m1, m2 runtime.MemStats
	runtime.ReadMemStats(&m1)
	start := time.Now()
	for i := 0; i < n; i++ {
		fn(i)
	}
	d := time.Since(start)
	runtime.ReadMemStats(&m2)
	report(name, n, d, m2.Mallocs-m1.Mallocs)
}

func benchParallel(name string, n, workers int, fn func(i int)) {
	per := n / workers
	runtime.GC()
	var m1, m2 runtime.MemStats
	runtime.ReadMemStats(&m1)
	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				fn(w*per + i)
			}
		}(w)
	}
	wg.Wait()
	d := time.Since(start)
	runtime.ReadMemStats(&m2)
	report(name, per*workers, d, m2.Mallocs-m1.Mallocs)
}

func main() {
	n := flag.Int("n", 200_000, "ops per scenario (parallel: total)")
	workers := flag.Int("workers", 8, "parallel workers")
	flag.Parse()
	fmt.Printf("n=%d workers=%d GOMAXPROCS=%d sink=%d\n\n", *n, *workers, runtime.GOMAXPROCS(0), sink.Load())

	heap := func(i int) { p := &Item{}; lastHeap.Store(p); touch(p, i) }
	bench("heap serial", *n, heap)
	bench("slots serial", *n, func(i int) {
		for !slotPool.With(func(p *Item, _ *slots.TaskGroup) { touch(p, i) }) {
			runtime.Gosched() // pool full (retry)
		}
	})
	bench("sync.Pool serial", *n, func(i int) {
		p := syncPool.Get().(*Item)
		touch(p, i)
		syncPool.Put(p)
	})

	misses := &atomic.Int64{}
	benchParallel("heap parallel", *n, *workers, heap)
	benchParallel("slots parallel", *n, *workers, func(i int) {
		for !slotPool.With(func(p *Item, _ *slots.TaskGroup) { touch(p, i) }) {
			misses.Add(1)
			runtime.Gosched()
		}
	})
	benchParallel("sync.Pool parallel", *n, *workers, func(i int) {
		p := syncPool.Get().(*Item)
		touch(p, i)
		syncPool.Put(p)
	})
	fmt.Printf("\nslots parallel retries (pool-full spins): %d\n", misses.Load())
}
