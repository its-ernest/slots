package slots

import (
	"math/bits"
	"sync/atomic"
)

// maskWord is a 64-bit occupancy mask word padded to a cache line so
// concurrent workers touching different words do not false-share.
type maskWord struct {
	v atomic.Uint64
	_ [56]byte
}

// acquireOne claims a free bit in a single mask word.
// limit restricts which bits may be claimed (0xffff for Pool16, all ones for Pool64).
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

// acquireMany claims a free bit in one of the mask words. Each attempt starts
// at a rotating word so concurrent callers spread across cache lines instead of
// all contending on word zero. On a lost CAS the scan continues with the next
// word; it reports full only after a pass that found no free bit anywhere.
// len(words) must be a power of two (4 or 16).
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

// releaseAt clears the occupied bit for idx. A CAS loop rather than atomic.And
// keeps the code within the atomic operations TinyGo supports.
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
type Pool16[T any] struct {
	items  [16]T
	groups [16]TaskGroup
	words  [1]maskWord
}

const pool16Bits = uint64(1)<<16 - 1

// Cap returns the fixed capacity of the pool (16).
func (p *Pool16[T]) Cap() int {
	return 16
}

// Len returns the number of currently active/in-use slots.
func (p *Pool16[T]) Len() int {
	return bits.OnesCount64(p.words[0].v.Load())
}

// With acquires a slot, executes the callback with the slot pointer and a TaskGroup,
// waits for asynchronous tasks to complete, cleans up, and returns the slot to the pool.
// Returns false if no slots are available.
func (p *Pool16[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireOne(&p.words[0], pool16Bits)
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

	group.wg.Add(1)
	defer func() {
		group.wg.Done()
		group.wg.Wait()

		// Slots are always handed out zeroed: the zero-value pool starts
		// zeroed and every release clears the slot (including on panic).
		*value = zero
		releaseAt(&p.words[idx>>6], idx)
	}()

	fn(value, group)
	return true
}

// Pool64 is a fixed-capacity memory pool storing up to 64 items of type T.
type Pool64[T any] struct {
	items  [64]T
	groups [64]TaskGroup
	words  [1]maskWord
}

// Cap returns the fixed capacity of the pool (64).
func (p *Pool64[T]) Cap() int {
	return 64
}

// Len returns the number of currently active/in-use slots.
func (p *Pool64[T]) Len() int {
	return bits.OnesCount64(p.words[0].v.Load())
}

// With acquires a slot, executes the callback, waits for tasks, and reclaims the slot.
func (p *Pool64[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireOne(&p.words[0], ^uint64(0))
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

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

// Pool256 is a fixed-capacity memory pool storing up to 256 items of type T.
type Pool256[T any] struct {
	items  [256]T
	groups [256]TaskGroup
	words  [4]maskWord
	rot    maskWord
}

// Cap returns the fixed capacity of the pool (256).
func (p *Pool256[T]) Cap() int {
	return 256
}

// Len returns the number of currently active/in-use slots.
func (p *Pool256[T]) Len() int {
	count := 0
	for i := range p.words {
		count += bits.OnesCount64(p.words[i].v.Load())
	}
	return count
}

// With acquires a slot, executes the callback, waits for tasks, and reclaims the slot.
func (p *Pool256[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireMany(p.words[:], &p.rot)
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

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
type Pool1024[T any] struct {
	items  [1024]T
	groups [1024]TaskGroup
	words  [16]maskWord
	rot    maskWord
}

// Cap returns the fixed capacity of the pool (1024).
func (p *Pool1024[T]) Cap() int {
	return 1024
}

// Len returns the number of currently active/in-use slots.
func (p *Pool1024[T]) Len() int {
	count := 0
	for i := range p.words {
		count += bits.OnesCount64(p.words[i].v.Load())
	}
	return count
}

// With acquires a slot, executes the callback, waits for tasks, and reclaims the slot.
func (p *Pool1024[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	idx, ok := acquireMany(p.words[:], &p.rot)
	if !ok {
		return false
	}
	value := &p.items[idx]
	group := &p.groups[idx]
	var zero T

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
