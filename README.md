# slots

**Fixed-capacity, reusable memory pools for Go and TinyGo.**

`slots` provides type-safe storage with automatic, scope-based reclamation.

Allocate an object, use it within a callback, and let the pool reclaim its storage when the work is complete.

No manual backing arrays. No `Free()`. No constructor boilerplate.

The goal is simple: reduce unnecessary allocations and GC pressure through predictable, reusable storage.

`slots` doesn't replace Go's garbage collector. It provides another storage strategy when fixed capacity makes sense.

## Features

- **Fixed capacity:** Storage never grows automatically.
- **Zero-value ready:** Declare a pool and use it immediately.
- **Automatic reclamation:** Slots become reusable after their work completes.
- **Task groups:** Coordinate asynchronous work without manually managing a `WaitGroup`.
- **Type-safe:** Each pool stores one data type.
- **Concurrency-aware:** Multiple goroutines can use the same pool.
- **Zero dependencies:** No external packages.

## Installation

```bash
go get github.com/its-ernest/slots
```

## Quick Start

```go
package main

import "github.com/its-ernest/slots"

type User struct {
    ID   int
    Name string
}

var users slots.Pool64[User]

func main() {
    ok := users.With(func(u *User, tasks *slots.TaskGroup) {
        u.ID = 1
        u.Name = "Ernest"

        println(u.Name)
    })

    if !ok {
        println("Pool is full")
    }
}
```

When the callback finishes, its slot is cleared and made available for reuse.

## Asynchronous Work

`slots` provides `TaskGroup` to manage asynchronous operations that use pooled objects.

```go
users.With(func(u *User, tasks *slots.TaskGroup) {
    tasks.Go(func() {
        processA(u)
    })

    tasks.Go(func() {
        processB(u)
    })
})
```

The callback waits for all registered tasks, including their registered child tasks, before reclaiming the slot.

Tasks can register additional work:

```go
func processA(u *User, tasks *slots.TaskGroup) {
    tasks.Go(func() {
        processB(u)
    })
}
```

Only work registered through the task group is tracked. Do not launch untracked goroutines that retain the pooled object.

## Choosing a Pool

```go
var small slots.Pool16[User]
var users slots.Pool64[User]
var sessions slots.Pool256[Session]
var requests slots.Pool1024[Request]
```

Each pool has independent storage and capacity.

Choose a capacity based on the maximum number of simultaneously active objects.

## API

### Pools

| Type | Capacity |
|---|---:|
| `Pool16[T]` | 16 |
| `Pool64[T]` | 64 |
| `Pool256[T]` | 256 |
| `Pool1024[T]` | 1024 |

### Methods

| Method | Description |
|---|---|
| `With(fn)` | Acquires a slot, runs the callback and reclaims the slot. |
| `Len()` | Returns the number of occupied slots. |
| `Cap()` | Returns the fixed capacity. |

`With()` returns `false` when the pool is full.

### TaskGroup

| Method | Description |
|---|---|
| `Go(fn)` | Starts and tracks an asynchronous task. |

Task groups are provided by `With()`. Developers do not need to create or manage them manually.

## Design Notes

- Pools never grow automatically.
- Each pool stores one data type.
- Ordinary Go types are supported, including strings, slices and pointers.
- Pointer-free types can reduce GC scanning overhead.
- Pooled pointers must not escape their callback lifetime.
- All asynchronous users must be registered with the task group.
- Task registration must happen from the callback or an already registered task.
- The pool does not protect against concurrent modifications to the same object.

## Verification

```bash
go test ./...
go test -race ./...
go test -bench=. ./...
go test -gcflags="-m" ./...
```

TinyGo compatibility:

```bash
tinygo build -gc=none ./examples/basic
```

## Philosophy

Not every Go allocation needs to be avoided.

But some workloads benefit from knowing exactly how much reusable storage they have and when that storage becomes available again.

That's what `slots` is for.

**Allocate. Use. Complete. Reclaim. Reuse.**