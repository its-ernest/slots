// Package slots provides fixed-capacity, reusable memory pools for Go.
//
// A pool embeds all of its storage. Callers borrow a *T for the duration of a
// callback passed to With, use it, and the pool clears and reclaims the slot
// once the callback and every asynchronous task registered through its
// TaskGroup have completed. Pools are ready to use at their zero value, never
// grow, and do not allocate on the With path.
//
// # Lifecycle
//
// Pool.With performs these steps:
//
//  1. Claim a free slot using a lock-free atomic occupancy bitmask.
//  2. Run the callback with a pointer to the slot and its TaskGroup.
//  3. Wait for the callback (the root task) and all tasks registered in the
//     TaskGroup, including nested ones.
//  4. Clear the slot to the zero value of T.
//  5. Publish the slot as free for reuse.
//
// If no slot is free, With returns false without calling the callback.
//
// # Zeroing invariant
//
// A slot is guaranteed to be zeroed when it is handed to a callback. The
// zero-value pool starts zeroed and every release clears the slot, including
// when the callback panics. For that reason With does not clear on acquire.
//
// # Concurrency
//
// A pool is safe for concurrent use by multiple goroutines. Each callback
// exclusively owns its slot until its registered work finishes, but the pool
// does not synchronize concurrent writes to the same *T: callers must arrange
// their own synchronization if they share an object inside the callback.
//
// # Ownership
//
// The pointer passed to the callback, and anything reachable from it, must not
// outlive the callback's registered work. Do not retain it in an untracked
// goroutine, a global, or a longer-lived object. Use TaskGroup.Go for
// asynchronous work that needs the slot.
package slots

import (
	"math/bits"
	"sync/atomic"
)

// maskWord is one 64-bit occupancy bitmap word. Occupied bits are 1 and free
// bits are 0. Each word is padded to 64 bytes so concurrent workers claiming
// bits in different words do not false-share a cache line.
type maskWord struct {
	v atomic.Uint64
	_ [56]byte
}

// acquireOne claims the lowest free bit in a single-word mask using a CAS
// loop. limit restricts which bits may be claimed: 0xffff for Pool16 and all
// ones for Pool64. It returns the bit index, or false when no permitted bit is
// free. The CAS sets the bit atomically, so exactly one caller can win it.
func acquireOne(w *maskWord, limit uint64) (int, bool) {
	for {
		m := w.v.Load()
		free := ^m & limit
		if free == 0 {
			return 0, false
		}
		idx := bits.TrailingZeros64(free)
		if w.v.CompareAndSwap(m, m|uint64(1)<<uint(idx)) {
			return idx, true
		}
	}
}

// acquireMany claims a free bit in one of the mask words of a multi-word pool
// and returns the slot index (word*64 + bit). len(words) must be a power of two
// (4 for Pool256, 16 for Pool1024).
//
// Each attempt starts at a word chosen from a rotating counter so concurrent
// callers spread across cache lines instead of all contending on word zero.
// Within a pass it tries every word once: a word observed as full is skipped,
// and a CAS lost to another caller moves on to the next word. If any word had
// a free bit that this caller failed to claim, the pass is not conclusive, so
// it advances the rotation and retries. It returns false only after a complete
// pass finds every word full.
func acquireMany(words []maskWord, rot *maskWord) (int, bool) {
	last := len(words) - 1
	start := int(rot.v.Add(1) & uint64(last))
	for {
		allFull := true
		for k := 0; k < len(words); k++ {
			i := (start + k) & last
			w := &words[i]
			m := w.v.Load()
			free := ^m
			if free == 0 {
				continue
			}
			allFull = false
			bit := bits.TrailingZeros64(free)
			if w.v.CompareAndSwap(m, m|uint64(1)<<uint(bit)) {
				return i<<6 + bit, true
			}
		}
		if allFull {
			return 0, false
		}
		start = int(rot.v.Add(1) & uint64(last))
	}
}

// releaseAt clears the occupied bit for slot idx in the given mask word. Only
// the slot's current owner calls it, but other goroutines may update the same
// word concurrently, so the bit is cleared with a CAS loop. Using CAS instead
// of atomic.And keeps the atomic surface to Load and CompareAndSwap.
func releaseAt(w *maskWord, idx int) {
	clear := ^(uint64(1) << uint(idx&63))
	for {
		m := w.v.Load()
		if w.v.CompareAndSwap(m, m&clear) {
			return
		}
	}
}

// Pool16 is a fixed-capacity memory pool storing up to 16 items of type T.
// Its zero value is ready to use.
type Pool16[T any] struct {
	items  [16]T         // slot storage; slot i is owned while bit i is set
	groups [16]TaskGroup // per-slot async tracking; embedded so it never escapes
	words  [1]maskWord   // occupancy bits 0..15 (bits 16..63 stay clear)
}

// pool16Bits masks the low 16 occupancy bits of Pool16's single mask word.
const pool16Bits = uint64(1)<<16 - 1

// Cap returns the fixed capacity of the pool (16).
func (p *Pool16[T]) Cap() int {
	return 16
}

// Len returns the number of slots currently occupied. Under concurrent use it
// is a point-in-time snapshot: slots can be acquired or released immediately
// after the count is read.
func (p *Pool16[T]) Len() int {
	return bits.OnesCount64(p.words[0].v.Load())
}

// With acquires a free slot, calls fn with the slot's pointer and its
// TaskGroup, and reclaims the slot once fn returns and all tasks registered
// through the TaskGroup have completed. Before the slot becomes reusable it is
// cleared to the zero value of T. If no slot is free, fn is not called and With
// returns false.
//
// The slot is guaranteed to be zeroed when fn starts. Cleanup is deferred, so
// a panic in fn still clears and releases the slot before the panic continues
// to propagate. With itself does not allocate.
func (p *Pool16[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireOne(&p.words[0], pool16Bits)
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

	// The root task keeps the WaitGroup counter positive while fn runs, so fn
	// and any registered task may safely call TaskGroup.Go.
	group.wg.Add(1)
	defer func() {
		group.wg.Done() // finish the root task
		group.wg.Wait() // wait for every registered task and its children

		// Clear before publishing the bit: the next owner must observe a zero
		// value, and references held by T become collectable.
		*value = zero
		releaseAt(&p.words[idx>>6], idx) // single word: idx>>6 is always 0
	}()

	fn(value, group)
	return true
}

// Pool64 is a fixed-capacity memory pool storing up to 64 items of type T.
// Its zero value is ready to use.
type Pool64[T any] struct {
	items  [64]T         // slot storage; slot i is owned while bit i is set
	groups [64]TaskGroup // per-slot async tracking; embedded so it never escapes
	words  [1]maskWord   // occupancy bits 0..63
}

// Cap returns the fixed capacity of the pool (64).
func (p *Pool64[T]) Cap() int {
	return 64
}

// Len returns the number of slots currently occupied. Under concurrent use it
// is a point-in-time snapshot.
func (p *Pool64[T]) Len() int {
	return bits.OnesCount64(p.words[0].v.Load())
}

// With acquires a free slot, calls fn with the slot's pointer and its
// TaskGroup, and reclaims the slot once fn returns and all registered tasks
// have completed. Before reuse the slot is cleared to the zero value of T. If
// no slot is free, fn is not called and With returns false.
//
// The slot is guaranteed to be zeroed when fn starts. Cleanup is deferred, so
// a panic in fn still clears and releases the slot before the panic continues
// to propagate. With itself does not allocate.
func (p *Pool64[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireOne(&p.words[0], ^uint64(0))
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

	// Root task: keeps the counter positive while the callback can register work.
	group.wg.Add(1)
	defer func() {
		group.wg.Done()
		group.wg.Wait()

		*value = zero
		releaseAt(&p.words[idx>>6], idx) // single word: idx>>6 is always 0
	}()

	fn(value, group)
	return true
}

// Pool256 is a fixed-capacity memory pool storing up to 256 items of type T.
// Its zero value is ready to use.
type Pool256[T any] struct {
	items  [256]T         // slot storage; slot i is owned while bit i is set
	groups [256]TaskGroup // per-slot async tracking; embedded so it never escapes
	words  [4]maskWord    // 4 words x 64 bits = 256 occupancy bits, one per cache line
	rot    maskWord       // rotating start-word counter for acquireMany
}

// Cap returns the fixed capacity of the pool (256).
func (p *Pool256[T]) Cap() int {
	return 256
}

// Len returns the number of slots currently occupied. Under concurrent use it
// is a point-in-time snapshot.
func (p *Pool256[T]) Len() int {
	count := 0
	for i := range p.words {
		count += bits.OnesCount64(p.words[i].v.Load())
	}
	return count
}

// With acquires a free slot, calls fn with the slot's pointer and its
// TaskGroup, and reclaims the slot once fn returns and all registered tasks
// have completed. Before reuse the slot is cleared to the zero value of T. If
// no slot is free, fn is not called and With returns false.
//
// Slots are claimed lock-free across four cache-line-padded mask words; the
// starting word rotates between attempts to spread contention. The slot is
// guaranteed to be zeroed when fn starts. Cleanup is deferred, so a panic in fn
// still clears and releases the slot before the panic continues to propagate.
// With itself does not allocate.
func (p *Pool256[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireMany(p.words[:], &p.rot)
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

	// Root task: keeps the counter positive while the callback can register work.
	group.wg.Add(1)
	defer func() {
		group.wg.Done()
		group.wg.Wait()

		*value = zero
		releaseAt(&p.words[idx>>6], idx)
	}()

	fn(value, group)
	return true
}

// Pool1024 is a fixed-capacity memory pool storing up to 1024 items of type T.
// Its zero value is ready to use.
type Pool1024[T any] struct {
	items  [1024]T         // slot storage; slot i is owned while bit i is set
	groups [1024]TaskGroup // per-slot async tracking; embedded so it never escapes
	words  [16]maskWord    // 16 words x 64 bits = 1024 occupancy bits, one per cache line
	rot    maskWord        // rotating start-word counter for acquireMany
}

// Cap returns the fixed capacity of the pool (1024).
func (p *Pool1024[T]) Cap() int {
	return 1024
}

// Len returns the number of slots currently occupied. Under concurrent use it
// is a point-in-time snapshot.
func (p *Pool1024[T]) Len() int {
	count := 0
	for i := range p.words {
		count += bits.OnesCount64(p.words[i].v.Load())
	}
	return count
}

// With acquires a free slot, calls fn with the slot's pointer and its
// TaskGroup, and reclaims the slot once fn returns and all registered tasks
// have completed. Before reuse the slot is cleared to the zero value of T. If
// no slot is free, fn is not called and With returns false.
//
// Slots are claimed lock-free across sixteen cache-line-padded mask words; the
// starting word rotates between attempts to spread contention. The slot is
// guaranteed to be zeroed when fn starts. Cleanup is deferred, so a panic in fn
// still clears and releases the slot before the panic continues to propagate.
// With itself does not allocate.
func (p *Pool1024[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireMany(p.words[:], &p.rot)
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

	// Root task: keeps the counter positive while the callback can register work.
	group.wg.Add(1)
	defer func() {
		group.wg.Done()
		group.wg.Wait()

		*value = zero
		releaseAt(&p.words[idx>>6], idx)
	}()

	fn(value, group)
	return true
}
