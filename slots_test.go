package slots

import (
	"sync"
	"sync/atomic"
	"testing"
)

type TestItem struct {
	Value int
	Name  string
}

func TestPool16_Basic(t *testing.T) {
	var pool Pool16[TestItem]

	if pool.Cap() != 16 {
		t.Errorf("expected cap 16, got %d", pool.Cap())
	}
	if pool.Len() != 0 {
		t.Errorf("expected len 0, got %d", pool.Len())
	}

	ok := pool.With(func(item *TestItem, tasks *TaskGroup) {
		if pool.Len() != 1 {
			t.Errorf("expected len 1 inside With, got %d", pool.Len())
		}
		item.Value = 42
		item.Name = "hello"
	})

	if !ok {
		t.Errorf("expected With to succeed")
	}

	if pool.Len() != 0 {
		t.Errorf("expected len 0 after With, got %d", pool.Len())
	}
}

func TestPool_CapacityEnforcement(t *testing.T) {
	var pool Pool16[int]

	// Fill all 16 slots concurrently or recursively
	var wg sync.WaitGroup
	var activeCount atomic.Int32

	blocker := make(chan struct{})

	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pool.With(func(v *int, tasks *TaskGroup) {
				activeCount.Add(1)
				<-blocker
			})
		}()
	}

	// Wait until all 16 are acquired
	for activeCount.Load() < 16 {
		// spin or yield
	}

	if pool.Len() != 16 {
		t.Errorf("expected len 16, got %d", pool.Len())
	}

	// Try acquiring when full
	ok := pool.With(func(v *int, tasks *TaskGroup) {
		t.Errorf("should not acquire when pool is full")
	})

	if ok {
		t.Errorf("expected With to return false when full")
	}

	// Release blocker
	close(blocker)
	wg.Wait()

	if pool.Len() != 0 {
		t.Errorf("expected len 0 after release, got %d", pool.Len())
	}
}

func TestPool_DataClearing(t *testing.T) {
	var pool Pool16[TestItem]

	pool.With(func(item *TestItem, tasks *TaskGroup) {
		item.Value = 999
		item.Name = "stale"
	})

	pool.With(func(item *TestItem, tasks *TaskGroup) {
		if item.Value != 0 || item.Name != "" {
			t.Errorf("expected slot data to be zeroed, got Value=%d Name=%q", item.Value, item.Name)
		}
	})
}

func TestPool_TaskGroup(t *testing.T) {
	var pool Pool16[int]

	var counter atomic.Int32

	pool.With(func(v *int, tasks *TaskGroup) {
		for i := 0; i < 10; i++ {
			tasks.Go(func() {
				counter.Add(1)
			})
		}
	})

	if counter.Load() != 10 {
		t.Errorf("expected counter 10, got %d", counter.Load())
	}
}

func TestPool_NestedTaskGroup(t *testing.T) {
	var pool Pool16[int]

	var counter atomic.Int32

	pool.With(func(v *int, tasks *TaskGroup) {
		tasks.Go(func() {
			counter.Add(1)
			tasks.Go(func() {
				counter.Add(1)
			})
		})
	})

	if counter.Load() != 2 {
		t.Errorf("expected counter 2, got %d", counter.Load())
	}
}

func TestPool_PanicRecovery(t *testing.T) {
	var pool Pool16[int]

	defer func() {
		if r := recover(); r == nil {
			t.Errorf("expected panic to be propagated")
		}
		if pool.Len() != 0 {
			t.Errorf("expected pool to be reclaimed after panic, len=%d", pool.Len())
		}
	}()

	pool.With(func(v *int, tasks *TaskGroup) {
		*v = 123
		panic("boom")
	})
}

func TestPool64(t *testing.T) {
	var p Pool64[int]
	if p.Cap() != 64 {
		t.Errorf("expected cap 64, got %d", p.Cap())
	}
	ok := p.With(func(v *int, tasks *TaskGroup) {
		*v = 100
	})
	if !ok || p.Len() != 0 {
		t.Errorf("failed basic Pool64 test")
	}
}

func TestPool256(t *testing.T) {
	var p Pool256[int]
	if p.Cap() != 256 {
		t.Errorf("expected cap 256, got %d", p.Cap())
	}
	ok := p.With(func(v *int, tasks *TaskGroup) {
		*v = 200
	})
	if !ok || p.Len() != 0 {
		t.Errorf("failed basic Pool256 test")
	}
}

func TestPool1024(t *testing.T) {
	var p Pool1024[int]
	if p.Cap() != 1024 {
		t.Errorf("expected cap 1024, got %d", p.Cap())
	}
	ok := p.With(func(v *int, tasks *TaskGroup) {
		*v = 300
	})
	if !ok || p.Len() != 0 {
		t.Errorf("failed basic Pool1024 test")
	}
}

func BenchmarkPool64(b *testing.B) {
	var pool Pool64[int]
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			pool.With(func(v *int, tasks *TaskGroup) {
				*v++
			})
		}
	})
}
