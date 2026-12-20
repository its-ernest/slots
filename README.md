# slots

**Fixed-capacity, reusable memory pools for Go**

`slots` lets you reuse memory instead of repeatedly allocating new objects.

Less allocation means less garbage for Go's garbage collector to handle.

Slots provides:
- Fixed-capacity, type-safe storage
- Automatic cleanup and reuse without triggering GC
- Concurrent access using atomic operations
- Task groups for asynchronous works and objects that need to exist across function lifetimes, without heap allocations
- Zero allocations on the `With()` path

Slots doesn't disable Go's garbage collector or eliminate GC pauses across your application.

## Installation

```bash
go get github.com/its-ernest/slots@latest
```

## Quick Start

```go
package main

import "github.com/its-ernest/slots"

type User struct {
    ID   int
    Name string
}

// Create a pool that can hold up to 64 users at once.
var users slots.Pool64[User]

func main() {
    // Acquire a slot and use it inside With().
    ok := users.With(func(u *User, tasks *slots.TaskGroup) {
        u.ID = 1
        u.Name = "Ernest"

        // Use tasks.Go() for work that needs to run
        // in a separate goroutine.
        tasks.Go(func() {
            println(u.Name)
        })

        // The slot is reclaimed after the callback
        // and all registered tasks finish.
    })

    if !ok {
        println("Pool is full")
    }
}
```

When the callback finishes, the slot is cleared and becomes available for reuse.

## Documentation

- [How Slots Works](docs/how-it-works.md)
- [Usage and Examples](docs/usage.md)
- [API Reference](docs/api.md)
- [Design and Limitations](docs/design.md)
- [Static Linter (`slotscheck`)](tools/README.md)

## Linter

The repository includes `slotscheck`, a `go/analysis` static analyzer in an
isolated nested module under `tools/` (the library itself keeps zero
dependencies). It warns when a pooled object may escape its `With()` lifetime:
untracked goroutines, channel sends, globals or outer variables, retained
closures, and helpers that do any of those.

```bash
go -C tools install ./cmd/slotscheck

slotscheck ./...
# or, as a go vet tool:
go vet -vettool="$(command -v slotscheck)" ./...
```

See [tools/README.md](tools/README.md) for the rules, limitations, and
examples.

## Capacity

| Pool | Slots |
|---|---:|
| `Pool16[T]` | 16 |
| `Pool64[T]` | 64 |
| `Pool256[T]` | 256 |
| `Pool1024[T]` | 1024 |

Choose a pool based on the maximum number of objects you expect to use simultaneously.

When a pool is full, `With()` returns `false`.


There is no GC triggers on `slots`. Reclamation is done automatically. 
Objects in slots can exist across other functions with the help of TaskGroup instead of handing it off to GC. 