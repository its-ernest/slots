# Examples

`_` prefix keeps them out of `go test ./...` / `go vet ./...`.

```bash
go run ./_examples/basic
go run ./_examples/benchmark                          # n=200k, 8 workers
go run ./_examples/benchmark -n 2000000 -workers 16   # scale up
go run ./_examples/benchmark -n 20000                 # quick smoke
```

Proper Go benchmarks (in `slots_test.go`):

```bash
go test -run='^$' -bench=. -benchmem .
go test -race ./...
```

Note: `slots` never allocates backing storage beyond the pool itself,
but `With` closures / `TaskGroup.Go` goroutines in application code may.
`benchmark` reports total `Mallocs` delta per scenario so you can see it.
