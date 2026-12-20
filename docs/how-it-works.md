# How slots works

`slots` reuses fixed, pre-allocated storage instead of asking the Go heap for a
new object on every operation.

> Think of a hotel with fixed rooms. Guests check in, use a room, and check out.
> The room stays available for the next guest. No new rooms need to be built.
> When a guest's time is up, the room is available for the next use.

This page explains the machinery behind that model. For task-oriented code, see
[Usage and Examples](usage.md); for every public symbol, see the
[API Reference](api.md).

## One pool = storage + occupancy bits + task groups

Every pool embeds everything it needs. For example, `Pool256[T]` is laid out as:

```text
items  [256]T          slot storage; item i belongs to whoever holds bit i
groups [256]TaskGroup  per-slot task tracking, paired with items[i]
words  [4]maskWord     4 x 64 occupancy bits; one bit per slot
rot    maskWord        rotating start-word counter for multi-word pools
```

| Pool | Capacity | Mask words | Occupancy bits |
|---|---:|---:|---:|
| `Pool16[T]` | 16 | 1 | low 16 bits of one word |
| `Pool64[T]` | 64 | 1 | all 64 bits |
| `Pool256[T]` | 256 | 4 | 4 × 64 |
| `Pool1024[T]` | 1024 | 16 | 16 × 64 |

Because each pool embeds its arrays, the storage exists as soon as the pool
exists. A zero-value pool is ready to use; there is no constructor.

Each `maskWord` is a 64-bit atomic occupancy word padded to a full cache line
(64 bytes). In multi-word pools this keeps workers claiming bits in different
words from bouncing the same cache line between CPU cores.

## The occupancy bitmask

One bit per slot:

- `1` = occupied
- `0` = available

For slot index `idx`:

```text
word = idx >> 6   // idx / 64
bit  = idx & 63   // idx % 64
```

A slot is free when its bit is clear. `Len()` counts the set bits across the
mask words.

## Acquiring a slot without a mutex

Acquisition is lock-free and uses compare-and-swap (CAS).

For a single-word pool (`Pool16`, `Pool64`) the loop is:

1. Load the mask.
2. Invert it and mask to the pool's capacity to find free bits.
3. If none are free, report full.
4. Pick the lowest free bit and try to set it with CAS.
5. If the CAS fails, another goroutine changed the mask; reload and retry.

A CAS succeeds only if the mask still equals the value that was loaded, so two
callers can never claim the same bit. Exactly one wins; the other retries.

For multi-word pools (`Pool256`, `Pool1024`) there is a second concern: if every
caller always started at word 0, all contention would concentrate on one cache
line. Instead `acquireMany`:

1. Reads a rotating counter (`rot`) and starts at word
   `counter & (numWords-1)`.
2. Tries each word once in circular order:
   - a word with no free bit is skipped;
   - a word whose CAS succeeds returns `word*64 + bit`;
   - a lost CAS moves on to the next word.
3. If any word had a free bit that this caller could not claim, the pass is not
   conclusive: it advances the rotation and tries again.
4. It returns `false` only after a complete pass finds every word full.

Because the pass covers every word, a caller cannot be told the pool is full
while some word still has a free bit; waiting only happens on a lost race.

## Releasing a slot

Release clears the slot's bit with a CAS loop:

```go
clear := ^(uint64(1) << uint(idx&63))
for {
    m := w.v.Load()
    if w.v.CompareAndSwap(m, m&clear) {
        return
    }
}
```

Only the current owner releases a bit, but other goroutines may be setting or
clearing other bits in the same word concurrently, hence the loop.

## What `With` does

`With` owns the whole lifecycle of one slot:

1. **Claim** a free slot from the bitmask. If none is free, return `false`
   without calling the callback.
2. **Register a root task** in the slot's `TaskGroup`. The root task keeps the
   internal `WaitGroup` counter positive while the callback runs, so the
   callback and any registered task may call `TaskGroup.Go`.
3. **Run the callback** with `*T` pointing into the slot and the slot's
   `TaskGroup`.
4. **Wait** for the root task (`Done`) and every registered task.
5. **Clear** the slot to the zero value of `T`.
6. **Release** the bit so the slot can be claimed again.

Steps 4–6 run in a `defer`, so they still happen if the callback panics. The
panic is not swallowed; it continues to propagate after the slot is clean and
free again.

```go
if !users.With(func(u *User, tasks *slots.TaskGroup) {
    u.ID = 1
    tasks.Go(func() {
        // runs before the slot is cleared or reused
        println(u.ID)
    })
}) {
    // pool was full
}
```

## Why slots are always zeroed

The pool maintains one invariant: **a slot is zeroed whenever it is handed to a
callback**.

- A zero-value pool has zeroed storage.
- Every release writes the zero value before publishing the slot as free.
- The release is deferred, so panics do not leave stale data.

Because release clears and the pool starts cleared, `With` does not need to
clear again on acquire. This is why a slot can never expose data from a
previous user, why strings, slices, maps, and pointers in `T` stop being
retained, and why pointer-free `T` stays cheap.

`TaskGroup` is tracked per slot too (`groups[idx]`). The group lives inside the
pool rather than in a local variable passed by pointer, so it does not escape
to the heap on every call. That is what keeps `With` at **0 allocs/op** in the
allocation tests.

Not everything is allocation-free: the callback closure and goroutines started
with `TaskGroup.Go` are ordinary Go constructs. See the
[Design and Limitations](design.md#allocations) page for what is measured.

## Concurrency and ownership

- The pool metadata is safe for concurrent use; no mutex is used.
- A slot is exclusively owned by one callback until its registered work
  finishes. Two callbacks never receive the same slot at the same time.
- The pool does **not** lock the object itself. Concurrent writes to the same
  `*T` still need caller-side synchronization.
- `Len()` is a snapshot under concurrency; a slot can change state right after
  the count is read.
- Go's atomic operations provide the ordering that makes the clear visible
  before the slot is released and the slot's new ownership visible before the
  next callback starts.

## Where to next

- [Usage and Examples](usage.md) — practical patterns and pitfalls.
- [API Reference](api.md) — exported types, methods, and guarantees.
- [Design and Limitations](design.md) — why these choices were made, what was
  measured, and what `slots` deliberately does not do.
