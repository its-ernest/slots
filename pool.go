package slots

import (
	"math/bits"
	"sync"
)

// Pool16 is a fixed-capacity memory pool storing up to 16 items of type T.
type Pool16[T any] struct {
	mu     sync.Mutex
	items  [16]T
	groups [16]TaskGroup
	mask   uint16
}

// Cap returns the fixed capacity of the pool (16).
func (p *Pool16[T]) Cap() int {
	return 16
}

// Len returns the number of currently active/in-use slots.
func (p *Pool16[T]) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return int(bits.OnesCount16(p.mask))
}

func (p *Pool16[T]) acquire() (int, bool) {
	idx := bits.TrailingZeros16(^p.mask)
	if idx >= 16 {
		return 0, false
	}
	p.mask |= (1 << idx)
	return idx, true
}

func (p *Pool16[T]) release(idx int) {
	p.mask &^= (1 << idx)
}

// With acquires a slot, executes the callback with the slot pointer and a TaskGroup,
// waits for asynchronous tasks to complete, cleans up, and returns the slot to the pool.
// Returns false if no slots are available.
func (p *Pool16[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	p.mu.Lock()
	idx, ok := p.acquire()
	if !ok {
		p.mu.Unlock()
		return false
	}
	valPtr := &p.items[idx]
	p.mu.Unlock()

	var zero T
	*valPtr = zero

	group := &p.groups[idx]
	group.wg.Add(1)

	func() {
		defer func() {
			group.wg.Done()
			group.wg.Wait()

			*valPtr = zero

			p.mu.Lock()
			p.release(idx)
			p.mu.Unlock()
		}()

		fn(valPtr, group)
	}()

	return true
}

// Pool64 is a fixed-capacity memory pool storing up to 64 items of type T.
type Pool64[T any] struct {
	mu     sync.Mutex
	items  [64]T
	groups [64]TaskGroup
	mask   uint64
}

// Cap returns the fixed capacity of the pool (64).
func (p *Pool64[T]) Cap() int {
	return 64
}

// Len returns the number of currently active/in-use slots.
func (p *Pool64[T]) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return int(bits.OnesCount64(p.mask))
}

func (p *Pool64[T]) acquire() (int, bool) {
	idx := bits.TrailingZeros64(^p.mask)
	if idx >= 64 {
		return 0, false
	}
	p.mask |= (1 << idx)
	return idx, true
}

func (p *Pool64[T]) release(idx int) {
	p.mask &^= (1 << idx)
}

// With acquires a slot, executes the callback, waits for tasks, and reclaims the slot.
func (p *Pool64[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	p.mu.Lock()
	idx, ok := p.acquire()
	if !ok {
		p.mu.Unlock()
		return false
	}
	valPtr := &p.items[idx]
	p.mu.Unlock()

	var zero T
	*valPtr = zero

	group := &p.groups[idx]
	group.wg.Add(1)

	func() {
		defer func() {
			group.wg.Done()
			group.wg.Wait()

			*valPtr = zero

			p.mu.Lock()
			p.release(idx)
			p.mu.Unlock()
		}()

		fn(valPtr, group)
	}()

	return true
}

// Pool256 is a fixed-capacity memory pool storing up to 256 items of type T.
type Pool256[T any] struct {
	mu     sync.Mutex
	items  [256]T
	groups [256]TaskGroup
	mask   [4]uint64
}

// Cap returns the fixed capacity of the pool (256).
func (p *Pool256[T]) Cap() int {
	return 256
}

// Len returns the number of currently active/in-use slots.
func (p *Pool256[T]) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := 0
	for _, m := range p.mask {
		count += bits.OnesCount64(m)
	}
	return count
}

func (p *Pool256[T]) acquire() (int, bool) {
	for i := 0; i < 4; i++ {
		idx := bits.TrailingZeros64(^p.mask[i])
		if idx < 64 {
			p.mask[i] |= (1 << idx)
			return i*64 + idx, true
		}
	}
	return 0, false
}

func (p *Pool256[T]) release(idx int) {
	wordIdx := idx / 64
	bitIdx := idx % 64
	p.mask[wordIdx] &^= (1 << bitIdx)
}

// With acquires a slot, executes the callback, waits for tasks, and reclaims the slot.
func (p *Pool256[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	p.mu.Lock()
	idx, ok := p.acquire()
	if !ok {
		p.mu.Unlock()
		return false
	}
	valPtr := &p.items[idx]
	p.mu.Unlock()

	var zero T
	*valPtr = zero

	group := &p.groups[idx]
	group.wg.Add(1)

	func() {
		defer func() {
			group.wg.Done()
			group.wg.Wait()

			*valPtr = zero

			p.mu.Lock()
			p.release(idx)
			p.mu.Unlock()
		}()

		fn(valPtr, group)
	}()

	return true
}

// Pool1024 is a fixed-capacity memory pool storing up to 1024 items of type T.
type Pool1024[T any] struct {
	mu     sync.Mutex
	items  [1024]T
	groups [1024]TaskGroup
	mask   [16]uint64
}

// Cap returns the fixed capacity of the pool (1024).
func (p *Pool1024[T]) Cap() int {
	return 1024
}

// Len returns the number of currently active/in-use slots.
func (p *Pool1024[T]) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := 0
	for _, m := range p.mask {
		count += bits.OnesCount64(m)
	}
	return count
}

func (p *Pool1024[T]) acquire() (int, bool) {
	for i := 0; i < 16; i++ {
		idx := bits.TrailingZeros64(^p.mask[i])
		if idx < 64 {
			p.mask[i] |= (1 << idx)
			return i*64 + idx, true
		}
	}
	return 0, false
}

func (p *Pool1024[T]) release(idx int) {
	wordIdx := idx / 64
	bitIdx := idx % 64
	p.mask[wordIdx] &^= (1 << bitIdx)
}

// With acquires a slot, executes the callback, waits for tasks, and reclaims the slot.
func (p *Pool1024[T]) With(fn func(value *T, tasks *TaskGroup)) bool {
	p.mu.Lock()
	idx, ok := p.acquire()
	if !ok {
		p.mu.Unlock()
		return false
	}
	valPtr := &p.items[idx]
	p.mu.Unlock()

	var zero T
	*valPtr = zero

	group := &p.groups[idx]
	group.wg.Add(1)

	func() {
		defer func() {
			group.wg.Done()
			group.wg.Wait()

			*valPtr = zero

			p.mu.Lock()
			p.release(idx)
			p.mu.Unlock()
		}()

		fn(valPtr, group)
	}()

	return true
}
