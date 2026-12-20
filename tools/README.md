# slotscheck

`slotscheck` is a static analyzer for code that uses
[`slots`](../README.md). It protects the pool's lifetime rule: the `*T` passed
to `Pool.With` points inside the pool, so it must not be used after the callback
and all tasks registered through its `TaskGroup` have finished.

It is built with Go's [`go/analysis`](https://pkg.go.dev/golang.org/x/tools/go/analysis)
framework and lives in this nested module (`github.com/its-ernest/slots/tools`)
so the library itself stays dependency-free and its hot path stays untouched.
`With` performs no runtime inspection.

## Build and run

From the repository root:

```bash
go -C tools install ./cmd/slotscheck

slotscheck ./...
```

`go install` places `slotscheck` in `$(go env GOPATH)/bin`. To build a binary
somewhere else:

```bash
go -C tools build -o /usr/local/bin/slotscheck ./cmd/slotscheck
```

It also works as a `go vet` tool:

```bash
go vet -vettool="$(command -v slotscheck)" ./...
```

Example diagnostic:

```text
slots/escape.go:18:3: pooled object escapes the With callback into global; copy the required data first or use tasks.Go() for asynchronous work
```

## What it reports

Given a `slots.PoolN[T].With(func(value *T, tasks *slots.TaskGroup) { ... })`
callback (a function literal, a named function, a method value, or a local
function variable), it reports when the pooled pointer or anything containing it:

- is stored in a global, an outer variable, a struct field, a slice, a map, or
  another container that can outlive the callback;
- is captured by an untracked `go` statement instead of `tasks.Go`;
- is sent on a channel;
- is captured by a closure that is stored, sent, or passed to another call;
- is returned from a helper function;
- is passed to a synchronous helper declared in the same package that does any
  of the above (the diagnostic points inside the helper).

It also follows pointers derived from the slot, such as `&u`, `&u.Field`,
`u.Array[:]`, and local aliases or containers created inside the callback.

### Safe patterns it accepts

```go
users.With(func(u *User, tasks *slots.TaskGroup) {
    u.ID = 1                    // write to the slot
    u.Name = "Ernest"
    helper(u)                   // local helper that only uses u synchronously
    copied := u.Name            // value copy out of the slot
    saved = copied              // saving a copied value is fine

    tasks.Go(func() {
        u.ID = 2                // tracked asynchronous work
        tasks.Go(func() {
            u.ID = 3            // nested tracked work
        })
    })
})
```

Nested `Pool.With` calls, immediately invoked closures, and local functions
that only copy data are also handled.

### Reported patterns

```go
users.With(func(u *User, tasks *slots.TaskGroup) {
    global = u                      // outer/global storage
    ch <- u                         // channel send
    go func() { use(u) }()          // untracked goroutine
    fn = func() { use(u) }          // retained closure
    ptr = &u.Field                  // pointer into the slot
    slice = u.Buf[:]                // slice backed by slot storage
})
```

## How it works

The analyzer is deliberately conservative and syntactic:

1. It locates calls to `With` on the `slots` pool types and seeds the callback's
   first parameter (the pooled pointer) as tainted.
2. It performs a small flow-insensitive fixed-point taint analysis over local
   assignments, keeping track of slot pointers and containers that hold them.
3. It checks assignments, goroutine starts, channel sends, returns, captures,
   and calls. Calls to functions and methods declared in the same package are
   followed with tainted arguments; `TaskGroup.Go` closures and nested `With`
   calls are treated as tracked; ordinary synchronous calls are not flagged
   unless they receive a closure that captures the pooled object.
4. Diagnostics are reported only through `pass.Reportf`, so the checker works
   with the standalone driver and `go vet -vettool`.

## Limitations

No static analyzer can prove every lifetime violation. `slotscheck` cannot see
through:

- reflection, `unsafe`, or cgo;
- pointers converted to/from interfaces and passed across package boundaries;
- external functions that retain a pointer or run a callback asynchronously;
- function values whose body is not a local literal/function visible to the
  analyzer;
- aliasing through pointers that come from outside the analyzed callback.

For those cases, keep the ownership rule in mind: a pooled pointer must not
outlive the callback and its tracked tasks. Passing data out of the callback is
safe only after copying it into independent storage.

## Development

The analyzer lives in [`slotscheck/slotscheck.go`](slotscheck/slotscheck.go)
and [`slotscheck/escape.go`](slotscheck/escape.go), with the command in
[`cmd/slotscheck/main.go`](cmd/slotscheck/main.go). Tests use `analysistest` with
a minimal stub of the `slots` package under `slotscheck/testdata/src`.

```bash
go -C tools test ./...
```

From the repository root, the library remains a zero-dependency module; only
this nested module requires `golang.org/x/tools`.
