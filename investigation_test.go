//go:build invbench

// Opt-in diagnostics: go test -tags=invbench -run=^$ -bench=Inv -benchmem -cpu=1,8 .

package slots_test

import (
	"math/bits"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/its-ernest/slots"
)

type invTiny struct{ ID int64 }
type invBig struct {
	ID      int64
	Payload [1024]byte
}

var (
	invPoolTiny slots.Pool256[invTiny]
	invPoolBig  slots.Pool256[invBig]
	invMu       sync.Mutex
	invSink     atomic.Int64
	invLast     atomic.Pointer[invBig]
)

func invTouchBig(p *invBig, i int)   { p.ID = int64(i); p.Payload[0] = byte(i); invSink.Add(p.ID) }
func invTouchTiny(p *invTiny, i int) { p.ID = int64(i); invSink.Add(p.ID) }

func BenchmarkInvSlotsSerialTiny(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		invPoolTiny.With(func(p *invTiny, _ *slots.TaskGroup) { invTouchTiny(p, i) })
	}
}

func BenchmarkInvSlotsSerialBig(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		invPoolBig.With(func(p *invBig, _ *slots.TaskGroup) { invTouchBig(p, i) })
	}
}

func BenchmarkInvSlotsSerialBigEmptyCB(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		invPoolBig.With(func(*invBig, *slots.TaskGroup) {})
	}
}

func BenchmarkInvHeapSerialBig(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		p := &invBig{}
		invLast.Store(p)
		invTouchBig(p, i)
	}
}

func BenchmarkInvMutexOnly(b *testing.B) {
	for i := 0; i < b.N; i++ {
		invMu.Lock()
		invMu.Unlock()
		invMu.Lock()
		invMu.Unlock()
	}
}

func BenchmarkInvClearBigOnly(b *testing.B) {
	var zero invBig
	p := &invBig{}
	for i := 0; i < b.N; i++ {
		*p = zero
	}
}

func BenchmarkInvAtomicOnly(b *testing.B) {
	for i := 0; i < b.N; i++ {
		invSink.Add(int64(i))
	}
}

func BenchmarkInvSlotsParallelTiny(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			invPoolTiny.With(func(p *invTiny, _ *slots.TaskGroup) { invTouchTiny(p, i) })
			i++
		}
	})
}

func BenchmarkInvSlotsParallelBig(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			invPoolBig.With(func(p *invBig, _ *slots.TaskGroup) { invTouchBig(p, i) })
			i++
		}
	})
}

func BenchmarkInvHeapParallelBig(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			p := &invBig{}
			invLast.Store(p)
			invTouchBig(p, i)
			i++
		}
	})
}

func BenchmarkInvAtomicParallel(b *testing.B) {
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			invSink.Add(int64(i))
			i++
		}
	})
}

func BenchmarkInvMutexParallel(b *testing.B) {
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			invMu.Lock()
			invMu.Unlock()
			invMu.Lock()
			invMu.Unlock()
		}
	})
}

type invCASPool struct{ mask [4]atomic.Uint64 }

func (c *invCASPool) acquire() (int, bool) {
	for w := 0; w < 4; w++ {
		for {
			m := c.mask[w].Load()
			if m == ^uint64(0) {
				break
			}
			idx := bits.TrailingZeros64(^m)
			if c.mask[w].CompareAndSwap(m, m|1<<uint(idx)) {
				return w*64 + idx, true
			}
		}
	}
	return 0, false
}
func (c *invCASPool) release(i int) { c.mask[i/64].And(^(1 << uint(i%64))) }

var invCAS invCASPool

func BenchmarkInvCASSerial(b *testing.B) {
	for i := 0; i < b.N; i++ {
		idx, _ := invCAS.acquire()
		invTouchBig(&invBig{}, i)
		invCAS.release(idx)
	}
}

func BenchmarkInvCASParallel(b *testing.B) {
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			idx, _ := invCAS.acquire()
			invTouchBig(&invBig{}, i)
			invCAS.release(idx)
			i++
		}
	})
}

var invZero invBig

func BenchmarkInvClearBigValid(b *testing.B) {
	p := &invBig{}
	invLast.Store(p)
	for i := 0; i < b.N; i++ {
		*p = invZero
		invSink.Add(int64(p.Payload[i&1023]))
	}
}

func invTouchBigNS(p *invBig, i int) { p.ID = int64(i); p.Payload[0] = byte(i) }

func BenchmarkInvSlotsParallelBigNoSink(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			invPoolBig.With(func(p *invBig, _ *slots.TaskGroup) { invTouchBigNS(p, i) })
			i++
		}
	})
}

func BenchmarkInvHeapParallelBigNoSink(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			p := &invBig{}
			invLast.Store(p)
			invTouchBigNS(p, i)
			i++
		}
	})
}

func BenchmarkInvHeapSerialBigNoSink(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		p := &invBig{}
		invLast.Store(p)
		invTouchBigNS(p, i)
	}
}
