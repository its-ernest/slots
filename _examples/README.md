# Examples

`_` prefix keeps them out of `go test ./...` / `go vet ./...`.

```bash
go run ./_examples/basic
go run ./_examples/benchmark                          # n=200k, 8 workers
go run ./_examples/benchmark -n 2000000 -workers 16   # scale up
go run ./_examples/benchmark -n 20000                 # quick smoke
```

Proper Go benchmarks (in `slots_test.go` / `alloc_test.go`):

```bash
go test -run='^$' -bench=. -benchmem .
go test -race ./...
```

## Allocation attribution

`Pool.With` is **0 allocs/op** (asserted by `alloc_test.go`). Earlier
measurements showed 1 alloc/op; that was not the callback closure and not
the pooled `T` — it was the local `TaskGroup` escaping to the heap because
`&group` was passed into a non-inlinable callback. Each pool now stores one
`TaskGroup` per slot, so the group is reused and nothing escapes.

Costs that remain, by design:

- `TaskGroup.Go` allocates a goroutine plus its closure (~2 allocs/op) —
  inherent to spawning concurrent work.
- The heap baseline in `benchmark` forces a real escape so the comparison
  isn't optimized away.
- `sync.Pool` is faster serially (no mutex, per-P caches) but has no fixed
  capacity and the GC may drop its contents; `slots` trades that for
  predictable, reserved storage.
