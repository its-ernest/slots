package slots_test

import (
	"testing"

	"github.com/its-ernest/slots"
)

type allocItem struct {
	ID      int64
	Payload [1024]byte
}

// A closure created once, outside the measured region. If With allocates
// per call, this test still sees it (unlike a fresh closure each op).
var prebuiltAlloc = func(p *allocItem, _ *slots.TaskGroup) { p.ID++ }

func TestWithAllocsPerRun(t *testing.T) {
	var pool slots.Pool256[allocItem]

	got := testing.AllocsPerRun(1000, func() {
		pool.With(prebuiltAlloc)
	})
	if got != 0 {
		t.Fatalf("Pool256.With allocates %.2f per op, want 0", got)
	}

	// Capturing closures are allocated by the caller, not by With.
	// Verify the pool path adds nothing on top of a reused closure.
	var i int64
	got = testing.AllocsPerRun(1000, func() {
		pool.With(func(p *allocItem, _ *slots.TaskGroup) { p.ID = i })
	})
	if got != 0 {
		t.Fatalf("With with capturing closure allocates %.2f per op, want 0", got)
	}
}

func TestWithAllocsAllPools(t *testing.T) {
	var p16 slots.Pool16[allocItem]
	var p64 slots.Pool64[allocItem]
	var p256 slots.Pool256[allocItem]
	var p1024 slots.Pool1024[allocItem]

	for name, fn := range map[string]func(){
		"Pool16":   func() { p16.With(prebuiltAlloc) },
		"Pool64":   func() { p64.With(prebuiltAlloc) },
		"Pool256":  func() { p256.With(prebuiltAlloc) },
		"Pool1024": func() { p1024.With(prebuiltAlloc) },
	} {
		if got := testing.AllocsPerRun(1000, fn); got != 0 {
			t.Errorf("%s.With allocates %.2f per op, want 0", name, got)
		}
	}
}

func TestTaskGroupGoAllocs(t *testing.T) {
	// Go must allocate a goroutine and its closure; this documents the
	// expected cost rather than asserting zero.
	var pool slots.Pool16[allocItem]
	got := testing.AllocsPerRun(100, func() {
		pool.With(func(_ *allocItem, tasks *slots.TaskGroup) {
			tasks.Go(func() {})
		})
	})
	if got < 1 {
		t.Fatalf("expected TaskGroup.Go to allocate, got %.2f allocs/op", got)
	}
	t.Logf("With + one TaskGroup.Go: %.2f allocs/op", got)
}
