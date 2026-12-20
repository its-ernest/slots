# API Reference

```go
import "github.com/its-ernest/slots"
```

The public API is deliberately small: four pool types, three methods, and one
task-group method.

## Pool types

| Type | Capacity | `Cap()` | Backing mask |
|---|---:|---:|---|
| `Pool16[T any]` | 16 | 16 | 1 word, low 16 bits |
| `Pool64[T any]` | 64 | 64 | 1 word, 64 bits |
| `Pool256[T any]` | 256 | 256 | 4 padded words |
| `Pool1024[T any]` | 1024 | 1024 | 16 padded words |

All four types:

- work at their zero value and need no constructor;
- store one element type `T`;
- have a fixed capacity and never grow;
- are safe for concurrent use by multiple goroutines;
- must not be copied after first use (they contain atomics and per-slot
  `sync.WaitGroup` values). Access them through a pointer or keep one variable.

```go
var small slots.Pool16[User]     // ready to use
var large slots.Pool256[Request]
```

`T` may be any Go type. Pointer-free types avoid GC scanning of the slot
contents; types with strings, slices, maps, or pointers are supported and have
their references cleared on release.

## Methods

Every pool type exposes the same three methods. Below, `PoolN` stands for any of
`Pool16`, `Pool64`, `Pool256`, or `Pool1024`.

### `func (p *PoolN[T]) With(fn func(value *T, tasks *TaskGroup)) bool`

Acquires a free slot, runs `fn`, and reclaims the slot.

Semantics:

1. Claim a free slot. If none is free, **do not call `fn`** and return `false`.
2. Call `fn(&p.items[idx], &p.groups[idx])`.
3. Wait for `fn` to return and for every task registered with `tasks.Go` (and
   its descendants) to finish.
4. Clear the slot to the zero value of `T`.
5. Publish the slot as free and return `true`.

Guarantees:

- The `*T` points into the pool and is zeroed when `fn` starts.
- No other callback receives the same slot until all registered work for this
  callback has completed and the slot has been cleared.
- Cleanup runs in a `defer`. If `fn` panics, the slot is still cleared and
  released, then the panic continues to propagate to the caller of `With`.
- `With` itself performs no heap allocations. The callback closure is supplied
  by the caller; a closure that escapes in the caller's code may allocate on the
  caller's side.
- The pool does not hold any lock while `fn` runs or while waiting for tasks.

The `*T` and anything reachable from it must not outlive the callback's
registered work. Do not retain it in globals, channels, maps, or untracked
goroutines.

### `func (p *PoolN[T]) Cap() int`

Returns the fixed capacity of the pool: `16`, `64`, `256`, or `1024`.

### `func (p *PoolN[T]) Len() int`

Returns the number of currently occupied slots, counting set occupancy bits.

Under concurrent use this is a point-in-time snapshot; the count can change
immediately after it is read. It is intended for diagnostics and tests, not for
coordination.

## TaskGroup

```go
type TaskGroup struct {
    // unexported WaitGroup
}
```

`TaskGroup` is created by `With` and passed to the callback. Do not construct or
retain one yourself. The group starts with a root task representing the
callback; `With` waits for that root task and all registered tasks before
clearing the slot.

### `func (g *TaskGroup) Go(fn func())`

Starts `fn` in a new goroutine and tracks it in the group.

Rules:

- May be called from the callback or from an already registered task.
- A task must register all of its children before it returns.
- The callback and every task must not use the pooled pointer after they
  return; registered descendants are still covered by the wait.
- Untracked goroutines must not call `Go` or capture the pooled pointer.
- `Go` allocates a goroutine and its closure. That is the cost of spawning
  concurrent work, separate from the pool's own allocation-free path.
- A panic inside `fn` is not recovered by `TaskGroup`; it follows normal Go
  behaviour for a panicking goroutine.

The group tracks completion only:

- It does not serialize access to the pooled object.
- It has no `Wait`, `Done`, cancellation, or error propagation.
- Task registration is not an object-level lock.

## Guarantees at a glance

| Property | Guaranteed |
|---|---|
| Zero-value pool usable | Yes |
| Fixed capacity / no growth | Yes |
| Slot zeroed when callback starts | Yes |
| Slot cleared and released after callback and tasks | Yes |
| Cleanup on callback panic | Yes, then panic propagates |
| `With` heap allocations | 0 (`testing.AllocsPerRun` asserted) |
| Concurrent use of one pool | Yes, lock-free metadata |
| Concurrent mutation of the same `*T` | No, caller must synchronize |
| Fair/ordered slot selection | No, lowest/rotating bit order |
| Exact `Len()` under concurrency | No, snapshot only |
| Cancellation / errors / timeouts | Not in scope |
| `Free`, `Get`, `Alloc`, growth | Not exported by design |

See [How slots works](how-it-works.md) for the bitmask/CAS mechanism and
[Design and Limitations](design.md) for the reasoning and measurements.
