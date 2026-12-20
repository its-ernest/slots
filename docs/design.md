# Design and Limitations

`slots` is a small, opinionated storage layer: fixed-capacity pools that hand
out a slot for the duration of a callback, wait for registered asynchronous
work, clear the slot, and reuse it. This page records why it is built that way,
what was measured, and what it intentionally does not do.

## Goals

- Fixed-capacity, type-safe storage embedded in the pool.
- Zero-value usable; no constructors or initialization.
- No manual `Free`/`Get`: `With` owns the full lifecycle.
- Automatic cleanup and reuse, including for panics and async work.
- Fixed capacity is predictable: storage never grows and the pool never
  allocates inside `With`.
- Safe for concurrent goroutines using the same pool.
- Standard library only, no external dependencies.

It is not a replacement for Go's garbage collector. It is an alternative
storage strategy for workloads with a known upper bound on concurrency.

## Why fixed capacity makes a bitmask and CAS a natural fit

A pool with capacity `N` has exactly `N` reusable slots. That makes its
occupancy state a bit vector: one bit per slot, `0` for free, `1` for occupied.

- 16 slots = low 16 bits of one `uint64`.
- 64 slots = one `uint64`.
- 256 slots = four `uint64` words.
- 1024 slots = sixteen `uint64` words.

Nothing grows, so there is no allocator metadata to update, no splitting or
coalescing, and no dynamic table of free slots. Acquiring a slot is a single
CAS on a 64-bit word: load the word, pick a zero bit, try to set it. Only one
caller can win the bit; losers retry. Releasing clears the bit with a CAS loop.
No goroutine ever blocks on a lock, so there is no futex wake-up path when the
pool is busy.

That does not make CAS free. Under contention, every core modifying the same
word must take ownership of its cache line. Two consequences shaped the
implementation:

1. **Cache-line padding.** Every `maskWord` is padded to 64 bytes, so bits in
   different words are on different cache lines and do not false-share.
2. **Rotating starting word.** If every caller scanned from word 0, all
   contention would stay on one line. Multi-word pools start at a rotating word
   instead.

### Strategy comparison

Three multi-word acquisition strategies were benchmarked in
`investigation_test.go` (opt-in via build tag `invbench`) on an Intel
i3-1315U laptop, Go 1.27 linux/amd64. Numbers are metadata only (acquire +
release, 64-byte-padded words), `-benchtime=400–500ms`:

| Strategy | 4 words, 1 CPU | 4 words, 8 CPU | 16 words, 8 CPU |
|---|---:|---:|---:|
| A: first-fit, retry word 0 until it fills | 18.8 ns | 119.9 ns | 106.5 ns |
| B: on CAS failure, skip to next word | 18.9 ns | 78.5 ns | 78.3 ns |
| C: rotate start word via shared counter | 21.8 ns | **43.6 ns** | **38.1 ns** |
| C with CAS-loop release instead of `And` | 22.8 ns | 38.5 ns* | — |

\*small run-to-run difference; the CAS-loop release was kept because it is also
more portable across Go's atomic surface.

Strategy C costs about 3 ns in the uncontended case and is ~2.7x faster under
8-way contention, so it is what ships. The shared rotation counter is now the
main contention point under heavy parallelism; see [Future work](#future-work).

## Allocations

`Pool.With` is asserted at **0 allocs/op** for all four pool types by
`alloc_test.go` (`testing.AllocsPerRun`).

Getting there required one non-obvious fix. The original code declared a local
`TaskGroup` and passed `&group` into the callback. Because the callback is not
inlined, escape analysis assumed the pointer could be retained, and the
`TaskGroup` was heap-allocated on every call. Profiling with
`testing.AllocsPerRun` and a pre-built closure showed the allocation was not
the callback closure and not the pooled `T`; it disappeared once each pool
stored a `TaskGroup` per slot (`groups [N]TaskGroup`) and handed out
`&p.groups[idx]`.

What is still allocated, by design:

- **`TaskGroup.Go`**: starts a goroutine and captures its closure, roughly two
  allocations per task. This is the cost of concurrency, not pool bookkeeping.
- **Caller closures**: a callback closure that escapes in the caller's own code
  is the caller's allocation. A non-escaping closure passed directly to `With`
  measures 0 allocs/op.
- **Pool storage itself**: `items`, `groups`, and padded `maskWord`s live inside
  the pool variable. A multi-word pool carries 8 bytes of occupancy per 64-bit
  word plus 56 bytes of padding; for `Pool1024` that is 1 KiB of mask lines plus
  one 64-byte rotation counter.

## Zeroing invariant

**A slot is zeroed whenever it is handed to a callback.**

This is maintained without clearing twice:

- A zero-value pool starts with zeroed items.
- Every release clears the slot before publishing the bit as free.
- Cleanup is deferred, so a panicking callback still clears.

The original implementation also cleared on acquire. That was redundant and
cost roughly one extra `memclr` of `T` per operation (about 25 ns for a 1 KiB
type in the measurements above). Removing the pre-clear keeps the same visible
guarantee.

Clearing is done for all `T`, including pointer-free types. Skipping it for
pointer-free types could be an optimization, but it would weaken the stale-data
guarantee and is intentionally not done. For types containing strings, slices,
maps, or pointers, clearing drops those references so the garbage collector
can reclaim them.

## TaskGroup protocol

`TaskGroup` wraps a `sync.WaitGroup`. `With` registers one **root task** before
calling the callback, and completes it after the callback returns:

1. `wg.Add(1)` (root).
2. Run `fn(value, group)`.
3. `wg.Done()` (root).
4. `wg.Wait()`.
5. Clear and release the slot.

Why the root task matters: `sync.WaitGroup` requires that positive `Add` calls
happen while the counter is non-zero if `Wait` may already be running. The root
keeps the counter positive for the whole callback, and each registered task is
counted before the task can register children. Thus nested `tasks.Go` calls are
safe from the callback and from tasks, while `Wait` blocks in step 4 until the
root and all descendants finish. `Done`/`Wait` are not exposed publicly,
because callers should not complete the root early or wait from inside a task.

Limitations of the model:

- It tracks completion, not mutual exclusion. Concurrent access to the same
  slot still needs caller synchronization.
- Registration rules are contractual: untracked goroutines must not touch the
  slot, and a task must not keep using the pointer after it returns.
- A panic in the callback is cleaned up and propagated. A panic in a task
  goroutine follows normal Go behaviour (unrecovered goroutine panic).
- There is no cancellation, timeout, or error propagation.

## Performance snapshot

The manual example benchmark (`go run ./_examples/benchmark`) compares a 1 KiB
pointer-free `Item` allocated from the heap, a `Pool256[Item]`, and `sync.Pool`,
with the heap side forced to escape. Representative run on the same laptop
(`n=500000`, 8 workers, `GOMAXPROCS=8`):

| Scenario | ns/op | Mops/s | mallocs/op |
|---|---:|---:|---:|
| heap serial | 279.2 | 3.58 | 1.00 |
| slots serial | 71.7 | 13.94 | 0.00 |
| sync.Pool serial | 18.0 | 55.56 | 0.00 |
| heap parallel | 380.4 | 2.63 | 1.00 |
| slots parallel | 82.4 | 12.13 | 0.00 |
| sync.Pool parallel | 31.5 | 31.74 | 0.00 |

Caveats:

- This is a simple wall-clock/`MemStats` example, not a calibrated benchmark
  suite. It includes a shared atomic `sink.Add` in every `touch` call, which
  inflates parallel timings for all three approaches. The opt-in
  `investigation_test.go` no-sink variants show the same direction (for
  example, slots ~73 ns serial / ~62 ns parallel vs heap ~133 ns / ~413 ns on
  those runs).
- `sync.Pool` is generally faster in raw throughput, especially serially. It
  also has no fixed capacity and the garbage collector may drop its contents.
  `slots` trades that for predictable reserved storage, guaranteed zeroing, and
  a fixed bounded footprint. It is not trying to beat `sync.Pool`.
- Exact ns/op vary with hardware, Go version, object size, and thermal state.
  The allocation counts are the stable, asserted property.

## Static checking instead of runtime inspection

`With` deliberately does not inspect `T` at runtime. Whether a value escapes
depends on how it is used, not on whether its type contains a pointer: a slice
or string field can be read and copied without allocating, while the same
field can be stored in a global and outlive the callback. A runtime check would
either miss real escapes or produce false positives, and it would slow down the
hot path the library exists to keep fast.

Instead, the repository includes `slotscheck`, a `go/analysis` analyzer in a
separate nested module at `tools/`. It stays out of the library's dependency
graph and runtime path, runs at development time (`slotscheck ./...` or
`go vet -vettool=...`), and warns about pooled pointers that are stored
outside the callback, captured by untracked goroutines or closures, sent on
channels, returned, or passed through local helpers that do so.

Like any static analyzer, it is conservative and has limits: it cannot follow
reflection, `unsafe`, interfaces, or code in external packages. See
[`tools/README.md`](../tools/README.md) for the rules, examples, and limits.

## API scope (v1)

Included:

- `Pool16`, `Pool64`, `Pool256`, `Pool1024` with `With`, `Len`, `Cap`.
- `TaskGroup.Go`.

Excluded on purpose:

- Public `Free`, `Get`, `Alloc`, or manual lifecycle methods.
- Growable pools or dynamic resizing.
- Reference counting, generational handles, or arena APIs.
- Channels or dynamic slices for backing storage.
- Cancellation, timeouts, and error propagation.
- Object-level locking.

Keeping `With` as the only entry point is what makes automatic clearing and
reclamation reliable; adding manual acquire/release would move that
responsibility back to every caller.

## Portability and tests

- Standard library only; atomics used are `Load`, `Store`, `Add`, and
  `CompareAndSwap` on `atomic.Uint64`.
- Verified here with `go test ./...`, `go test -race ./...`,
  `go test -run='^$' -bench=. -benchmem .`, and the allocation tests.
- TinyGo was part of the original motivation, but no TinyGo toolchain was
  available in this environment, so TinyGo builds are not verified here.

## Future work

These are possible improvements that would preserve the fixed-capacity,
zero-allocation contract:

- Reduce contention on the shared rotation counter for multi-word pools, for
  example a per-worker starting word without a single shared cache line.
- Reduce serial fixed overhead further (`WaitGroup` plus defer costs about
  35–40 ns per call; the clear is about 14 ns for 1 KiB).
- More benchmarks across object sizes and core counts, and comparison with
  `sync.Pool` under realistic workloads.
- Optional, carefully designed helpers (never mandatory manual `Free`) only if
  they do not weaken automatic reclamation.

Not planned: automatic growth, GC-eviction semantics, or cancellation/error
frameworks inside `TaskGroup`.
