# Usage and Examples

## Installation

```bash
go get github.com/its-ernest/slots@latest
```

## Quick start

```go
package main

import "github.com/its-ernest/slots"

type User struct {
    ID   int
    Name string
}

// A zero-value pool is ready to use. 64 users can be active at once.
var users slots.Pool64[User]

func main() {
    ok := users.With(func(u *User, tasks *slots.TaskGroup) {
        u.ID = 1
        u.Name = "Ernest"

        // Tracked asynchronous work: the slot stays owned until this finishes.
        tasks.Go(func() {
            println(u.Name)
        })

        // The slot is cleared and reclaimed after the callback and all
        // registered tasks complete.
    })

    if !ok {
        println("Pool is full")
    }
}
```

When the callback returns, `With` waits for every task registered through
`tasks.Go`, clears the slot, and makes it available for reuse.

## Choosing a pool

| Type | Capacity |
|---|---:|
| `slots.Pool16[T]` | 16 |
| `slots.Pool64[T]` | 64 |
| `slots.Pool256[T]` | 256 |
| `slots.Pool1024[T]` | 1024 |

Pick the smallest pool whose capacity covers the maximum number of **simultaneously
active** slots you expect. A pool never grows. If every slot is occupied,
`With` returns `false` and does not call your callback.

Multiple pools for the same type are independent:

```go
var small slots.Pool16[Job]
var large slots.Pool1024[Request]
```

## Handling a full pool

`With` returning `false` is the back-pressure signal. There is no `Get`, `Free`,
or blocking acquire; choose how to respond:

```go
// Option 1: reject / fall back.
if !pool.With(func(j *Job, _ *slots.TaskGroup) {
    process(j)
}) {
    http.Error(w, "busy", http.StatusServiceUnavailable)
}
```

```go
// Option 2: wait briefly and retry (keep retries bounded in production).
for !pool.With(func(j *Job, _ *slots.TaskGroup) {
    process(j)
}) {
    runtime.Gosched()
}
```

```go
// Option 3: do the work without a slot (normal heap allocation).
p := new(Job)
process(p)
```

Do not spin indefinitely in a hot loop; size the pool from measured concurrency
or add backoff/queueing above this layer.

## Asynchronous work with TaskGroup

`With` passes a `*TaskGroup` bound to the slot. Work that needs the slot after
the callback returns must be registered with `tasks.Go`:

```go
users.With(func(u *User, tasks *slots.TaskGroup) {
    u.ID = 42
    u.Name = "Ernest"

    tasks.Go(func() {
        sendWelcomeEmail(u)
    })

    tasks.Go(func() {
        auditLogin(u)
    })
})
```

Rules:

- `tasks.Go` may be called from the callback or from an already registered task.
- A task must register all of its children before it returns.
- Registration happens before the task returns, so the group keeps waiting for
  children as well.
- Do not launch an untracked `go func() { ... u ... }()`. `With` cannot know
  about it and will clear/reuse the slot while it runs.

Nested registration works:

```go
users.With(func(u *User, tasks *slots.TaskGroup) {
    tasks.Go(func() {
        prepare(u)
        tasks.Go(func() {
            finish(u) // still waited for before reclamation
        })
    })
})
```

Each call to `tasks.Go` starts a goroutine and therefore allocates (goroutine +
closure). The slot and its `TaskGroup` themselves do not allocate per call.

## Data clearing and reuse

Slots are zeroed for every user:

```go
var p slots.Pool16[User]

p.With(func(u *User, _ *slots.TaskGroup) {
    u.ID = 7
    u.Name = "temporary"
})

p.With(func(u *User, _ *slots.TaskGroup) {
    // u.ID == 0, u.Name == ""
    // Storage from the previous user (including string backing memory)
    // is no longer retained by the pool.
})
```

This also applies after a panic: cleanup runs before the panic propagates.

## Ownership rules

The `*T` passed to the callback points into the pool. It is only valid until the
callback and all registered tasks finish.

**Do:**

- Use the pointer inside the callback and inside `tasks.Go` callbacks.
- Pass the pointer to synchronous helper functions that return before the
  callback/task returns.
- Copy values out if they must outlive the work (for example, a computed
  result), rather than keeping the `*T`.

**Do not:**

- Store the pointer (or pointers into it) in a global, map, channel, or long-lived
  object that outlives the callback.
- Use it from an untracked goroutine.
- Share the same `*T` across tasks without your own synchronization if they
  read and write overlapping fields. `TaskGroup` tracks completion, not access.

Safe patterns:

```go
type Result struct {
    ID   int
    Name string
}

func loadUser(id int) (res Result) {
    users.With(func(u *User, _ *slots.TaskGroup) {
        u.ID = id
        u.Name = fetchName(id)

        // Copy what should outlive the slot; the slot is cleared after With.
        res = Result{ID: u.ID, Name: u.Name}
    })
    return res
}
```

Assignments made inside the callback (or inside a tracked task) are visible to
the caller after `With` returns because `With` waits for that work before
returning.

## Panics

If the callback panics, `With`'s deferred cleanup still clears and releases the
slot, then the panic propagates to the caller. A panic inside a `tasks.Go`
goroutine behaves like any other unrecovered goroutine panic: it is not caught
by `slots`, and it terminates the program.

## Structuring a request

```go
type Request struct {
    Method string
    Path   string
    Body   []byte
}

var requests slots.Pool256[Request]

func handle(w http.ResponseWriter, r *http.Request) {
    ok := requests.With(func(req *Request, tasks *slots.TaskGroup) {
        req.Method = r.Method
        req.Path = r.URL.Path
        req.Body = req.Body // make sure this doesn't escape past the work

        tasks.Go(func() {
            writeAudit(req)
        })
        respond(w, req)
    })
    if !ok {
        http.Error(w, "server busy", http.StatusServiceUnavailable)
    }
}
```

Remember that anything stored into `req` that outlives the callback (for example
`respond` retaining `req.Body`) must be copied out; the slot is cleared and can
be reused immediately afterwards.

## Running the examples and tests

From the module root:

```bash
# Runnable examples
go run ./_examples/basic
go run ./_examples/benchmark
go run ./_examples/benchmark -n 2000000 -workers 16

# Tests and benchmarks
go test ./...
go test -race ./...
go test -run='^$' -bench=. -benchmem .
```

See [`_examples/README.md`](../_examples/README.md) for allocation notes and
caveats about the manual benchmark.

## Static checking with slotscheck

The module ships an optional static analyzer in the isolated `tools/` module.
It reports pooled pointers that escape the callback lifetime without adding any
runtime inspection to `With`:

```bash
go -C tools install ./cmd/slotscheck
slotscheck ./...
```

It catches outer/global storage, untracked goroutines, channel sends, retained
closures, pointers into slot storage, and synchronous helpers that do any of
those. See [`tools/README.md`](../tools/README.md) for details and limitations.

## Common mistakes

| Mistake | Consequence | Fix |
|---|---|---|
| Keeping `*T` after `With` returns | Race / corrupted data once reused | Copy values out |
| Untracked goroutine using `*T` | Slot cleared/reused mid-use | Use `tasks.Go` |
| Expecting `With` to block when full | Work silently skipped if `ok` ignored | Check the bool and apply back-pressure |
| Concurrent writes to the same `*T` | Data race | Synchronize inside the callback or use separate slots |
| Assuming `Len()` is exact under concurrency | Snapshot can be stale immediately | Treat it as a diagnostic |
| Copying a pool after first use | Copied atomics are invalid | Use a pointer or keep one pool variable |

For the exact signatures and guarantees, continue to the
[API Reference](api.md).
