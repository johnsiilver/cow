# Design: Copy-on-write slices and maps

## Context

**Having a handle is not the same as using it.** A holder is one registered handle to a version of a slice or map. It may be read-only or writable, and it may be idle. An active reader or writer is executing an operation on that version. The table applies to any number of holders, including shares of shares.

| When B writes | Default | `WithMultiAccessCopy()` |
|---|---|---|
| B is the only holder of this version | B writes in place | B writes in place |
| One or more others hold it; all are idle | B copies first; the others keep the old contents | B writes in place; all see the change |
| One or more others are reading it (including a writer copying from it) | B copies first | B copies first, even if other holders are idle |
| Another writer is changing it in place | Not possible while shared under this policy | B waits, then rechecks: write in place if now alone; otherwise edit a copy of the committed value |

“B copies first” means B changes only a private candidate; its handle switches versions only when the edit succeeds. One detach makes **one private version for B**, not one per sibling. “In place” means no copy *for isolation*: native append or map growth can still allocate. Invalid operations and defined no-ops do not split the writer. The [behavior spec](specs/cow-collections/spec.md) gives examples.

## Goals / Non-Goals

Make the usual case (one holder, many operations) close to indexing a slice or using a native map. Make sharing and dropping independent of the number of holders. Go 1.27 is the minimum supported release; the portable build needs no experimental flags.

Not goals: transparent detection of Go assignments, deep copying arbitrary object graphs, automatic synchronization of pointees, or a sorted map.

## Decisions

### 1. Use explicit handles, not guessed ownership

`SliceEditor[T]` and `MapEditor[K,V]` are the writable handles. `ReadOnlySlice[T]` and `ReadOnlyMap[K,V]` are live handles without write methods. Each points to private holder state. `alias := b` is the same holder: `b.Drop()` invalidates `alias` too. `c := b.Share()` is a distinct holder: dropping B does nothing to C, even if B created C. Go variable assignment and collection by the GC are not notifications to decrement a live version's holder count.

Read-only is a **permission**, not an immutable snapshot. Give the public wrappers distinct underlying types across permission and lifetime boundaries. For example, an editor can have a private `rw *holder` field and its read-only counterpart an `ro *holder` field. Different type names or struct tags alone do not rule out an explicit Go conversion. The same rule separates scoped views from durable snapshots. Verify the forbidden conversions from a consumer package; no per-write permission check is needed.

On a writable receiver `Share()` gives a writable share and `ShareReadOnly()` a read-only one. On a read-only receiver `Share()` preserves the restriction. **Share inherits; Edit starts fresh.** `Edit(opts...)` on a read-only handle or snapshot makes one independent writable copy using only its supplied options. Without options it uses the default even if the source used `WithMultiAccessCopy()`. It never upgrades access to the source version.

The zero `Slice[T]` or `Map[K,V]` snapshot is a valid nil collection: `var s Map[string,int]; w := s.Edit()` produces a usable writer. The zero `SliceEditor`, `MapEditor`, `ReadOnlySlice`, and `ReadOnlyMap` are invalid handles. They and dropped handles panic on every method; neither reads nor writes implicitly initialize them.

Proposed public surface (`T, V any`, `K comparable`; `opts` means `...Option`):

| Operation | Slice | Map |
|---|---|---|
| Copy native input into an exclusive editor | `FromSlice(src, opts...)` | `FromMap(src, opts...)` |
| Take exclusive native input, no copy | `TakeSlice(src, opts...)` | `TakeMap(src, opts...)` |
| View caller-maintained read-only input, no copy | `BorrowSlice(src) Slice[T]` | `BorrowMap(src) Map[K,V]` |
| Share from a writable handle | `Share() SliceEditor[T]`, `ShareReadOnly() ReadOnlySlice[T]` | `Share() MapEditor[K,V]`, `ShareReadOnly() ReadOnlyMap[K,V]` |
| Share from a read-only handle | `Share() ReadOnlySlice[T]` | `Share() ReadOnlyMap[K,V]` |
| Release either kind of handle | `Drop()` | `Drop()` |
| Point reads on either handle, snapshot, or scoped read view | `Len() int`, `At(i int) T` | `Len() int`, `Get(k K) (V, bool)` |
| Edit | `Set(i int, v T)`, `Append(v ...T)`, `Truncate(n int)` | `Set(k K, v V)`, `Delete(k K)`, `Clear()` |
| Scoped stable read on either handle | `Read(func(SliceRead[T]))` | `Read(func(MapRead[K,V]))` |
| Iterate on snapshot or scoped read view | `Range(func(int, T) bool)` | `Range(func(K, V) bool)` |
| Keep a durable shallow copy from either handle | `Snapshot() Slice[T]` | `Snapshot() Map[K,V]` |
| Independent writer from read-only handle or snapshot | `Edit(opts...) SliceEditor[T]` | `Edit(opts...) MapEditor[K,V]` |
| Export from either handle, snapshot/borrowed input, or scoped view | `Copy() []T` | `Copy() map[K]V` |
| Send bytes to an `io.Writer` | `cow.WriteBytes(dst, src) (int, error)` for byte slices | Not applicable |

Iterate with `for i, v := range view.Range` or `for k, v := range snap.Range`. The `Range` method value itself is assignable to `iter.Seq2[int, T]` or `iter.Seq2[K, V]`; no adapter or second iterator API is needed. `break` stops the iterator. A scoped view's iterator must be consumed inside its `Read` callback.

`WithMultiAccessCopy() Option` is opt-in at construction; a share inherits the policy. There is no per-call switch that could give holders contradictory policies. For example:

```go
a := cow.FromMap(map[string]int{"port": 80}, cow.WithMultiAccessCopy())
b := a.Share()
r := b.ShareReadOnly()
b.Set("port", 443) // A and R are idle; all three now see 443.
r.Read(func(view cow.MapRead[string, int]) {
	b.Set("port", 8443)           // R is active: only B gets a copy.
	fmt.Println(view.Get("port")) // 443 true
})
b.Drop()
fmt.Println(a.Get("port")) // 443 true; dropping B did not drop A or R.
a.Drop()
r.Drop()
```

`Read` pins through callback exit, including panic. Its view cannot be retained or used asynchronously past return. To keep a durable version, use `Snapshot()`; to keep an independently writable native collection, call `Copy()` directly. Both make a coherent shallow copy. A live handle's `Copy` takes one read and copies directly into the result, not via `Snapshot().Copy()`. A scoped view uses its existing pin, so `v.Copy()` inside `Read` can safely outlive the callback without re-entering the holder. A borrowed input must remain unmodified and unrecycled; taken input must not be used through any prior alias.

#### Example: send a byte slice to an `io.Writer`

```go
func send(dst io.Writer) error {
	b := cow.TakeSlice([]byte("cat\n"))
	defer b.Drop()
	original := b.ShareReadOnly()
	defer original.Drop()

	b.Set(0, 'b')
	if _, err := cow.WriteBytes(dst, original); err != nil { // writes "cat\n"
		return err
	}
	_, err := cow.WriteBytes(dst, b) // writes "bat\n"
	return err
}
```

`func WriteBytes(dst io.Writer, src ByteSource) (int, error)` accepts either kind of byte handle, a `Slice[byte]` snapshot or borrowed input, or a `SliceRead[byte]` inside its callback. It forwards to a package-private operation typed to the destination's `Write([]byte)` method. Only byte slices satisfy `ByteSource`; no collection gains a public `WriteTo` method.

For a live handle, enter the same stable read as `Read`, release the admission mutex, and call `dst.Write(p[:len(p):len(p)])` once, even for empty input. Release the read on return or panic; a scoped view uses its existing read. No snapshot, payload copy, or `unsafe` conversion is needed. The [`io.Writer` contract](https://pkg.go.dev/io#Writer) forbids modifying `p`, even temporarily, or retaining it after return. Clipping capacity hides spare storage; it does not make the bytes immutable. A destination that queues asynchronous work must copy the bytes itself before returning.

Validate the count before classifying a short write. For `n < 0` or `n > len(p)`, return zero and the writer's error, or a non-nil invalid-count error if none was supplied. For a valid count, return `n` and the writer's error unchanged, except that a short count with a nil error yields `io.ErrShortWrite`. Never retry. An idle read-only holder can see an earlier edit in multi-access mode, but once `WriteBytes` is reading, any other holder modifying that version detaches first.

### 2. Admit access before touching native storage

Start with a private holder and a native `[]T` or `map[K]V`: no mutex or atomic reader count on the never-shared path. On the first share, promote the **header as well as the payload** to a common version record. Otherwise a conditional-mode append that reallocates, a truncate, or a clear would be invisible to an idle sibling. Each holder inherits the same immutable policy; the version tracks its holder count in an atomic and, for multi-access mode only, active readers and the in-place writer claim. Shares point directly to versions, never through a chain of parent handles.

Both kinds of share increment the current version's holder count. `Drop()` unregisters its holder once, clears its reference, and marks it invalid. No step scans siblings. An in-place write claim and a foreign read pin must **never coexist**. A writer preparing a private version is still a registered holder **and** a reader of the source until commit. A sibling must not see “sole holder” while that copy is in progress.

**Default mode needs only the atomic holder count.** Shared data is immutable while more than one holder is registered, so reads take no lock and no pin. A writer that loads a count of one is alone: each former holder finished with the data before its atomic decrement, and only the survivor itself could register another holder. It can therefore reclaim and edit in place. Otherwise it validates the edit, copies, and decrements the count **after** the copy, so that no sibling can write in place while the copy is still reading. A panic before that point leaves the writer registered on an untouched version. A forgotten `Drop` keeps the count high, which costs an unnecessary copy on a later write but does not slow reads.

**Multi-access mode also needs a gate and pins,** because its writers change data that others still hold. The rest of this section describes that mode, except that rejecting invalid edits, eliding no-ops, and committing only a successful candidate apply to both. `Share` and `Drop` use the atomic count without the gate in either mode: the caller's own registration keeps the count from reaching one under a sibling until the decrement.

Use a short mutex (the gate) per shared version. Only in-place writers have waiters: the first waiter creates a channel under the gate, and the writer closes it on exit to wake everyone waiting on that write. The gate guards admission and publication; do not hold it across callbacks or bulk copies.

1. **Admit a read.** Wait for any in-place write to finish, then pin before unlocking if still shared. `At`, `Get`, and `Len` access the shared data outside the gate under that pin, then unpin. Nothing waits on readers: a conflicting writer copies instead. Overlap of call timestamps alone promises nothing. `Read`, `Snapshot`, `Copy`, read-only-handle `Edit`, and `WriteBytes` protect their entire access. Scoped views reuse the enclosing pin; independent snapshots need none.
2. **Admit a write.** Under the gate, remember an observed in-place writer **before** waiting. Recheck the state after every wake; inspect data only when stable. Reject invalid slice bounds, append length overflow, and dynamically unhashable map keys before reserving a write claim or copy pin. Otherwise a *different* writer could see the rejected operation as a conflict and split unnecessarily. Elide no-ops at the same point. If B is now sole with no foreign access, edit in place. If still shared, split on a current read pin or the remembered writer conflict, and otherwise claim the in-place write. Record the chosen pin or claim before unlocking.
3. **Prepare and commit a split.** B holds its source pin and registration while it copies the stable data and applies the edit to an unpublished candidate outside the gate. On success, under the source gate, rebind B to the private version, decrement the old holder count and release the pin as one transition. On failure discard the candidate, release the pin, and leave B on the old version. If two default-mode writers both see two holders before either commits, both can legitimately make a copy; counts are per admitted edit, not per group of concurrent calls.
4. **Release on every exit.** Gate scopes, pins, and in-place claims need panic-safe cleanup, including validation or a missing-key check under the gate. A bad index, truncate length, or dynamically unhashable interface key must not change contents, nil state, or membership. For example, don't publish a new map for a first insertion into a nil map until that insertion succeeds. Propagate the original panic; do not promise to undo user callback side effects or recover from fatal runtime failures. `Share` binds to a committed version.

On read or write admission a **sole survivor** can reclaim the header without copying or locking on subsequent access. It must observe exactly one holder and, in multi-access mode, do so under the stable version's gate with no readers and no in-place writer. A foreign waiter or copying writer still counts as a holder, so it cannot be overlooked. Keep the empty version record for that holder's next share; never infer exclusive access from a count that is not read atomically.

The caller serializes access through one holder and its assignment aliases, including sharing and dropping. Do not re-enter that holder during its `Read` callback. To hand objects around, give each concurrent user its own writable or read-only share and publish it with normal Go synchronization. Any of them can share again without consulting the original creator.

### 3. Use native typed operations for the first implementation

- **Slices:** detach with one allocation sized for the result, then typed `copy` of live elements. On a shared append, account for the requested length before copying so it does not immediately grow and copy a second time. Check length arithmetic; do not inherit a huge spare capacity from a tiny input. A detached truncate needs only the retained prefix. On private truncation, zero removed slots to release pointers. Never clear or write through another holder's retained backing.
- **Maps:** for a detached `Set` or `Delete`, use the standard library's shallow `maps.Clone` and apply the edit to the clone. There is no dependency on runtime table layout. Skip cloning when inserting into an empty map, deleting its only entry, or clearing it. Preserve nil versus initialized-empty, and use native `clear` for an in-place clear (including NaN keys). Sparse tables are a measured exception to the usual speed advantage of cloning; see below.
- **Both:** `Set` is a write; do not compare arbitrary `T` or `V` to suppress it. No-op `Delete`, `Clear`, `Append()`, and `Truncate(Len())` do not split holders. For pointer-, slice-, or map-valued elements, copies isolate assignments to slots, **not** changes through the values. Range yields Go values, never `*slot`, `[]T`, or a native map alias to the backing. See the spec for nil, empty, panic, and iteration behavior.

For example, if A and B share a `[]*Item`, `b.At(0).Count++` changes the same `Item` that A sees, without calling COW at all. To edit privately under the default policy, copy the item (`next := *b.At(0)`), change `next.Count`, then call `b.Set(0, &next)`. If the edit goes through a nested pointer, slice, or map, copy that part before changing it too. Read-only handles and snapshots do not freeze pointees. Store types that must not be copied after first use (such as `sync.Mutex`) by pointer, not by value.

### 4. Prior work and performance gates

| Prior art | What to use here; what not to import |
|---|---|
| C: [CRoaring's shared containers](https://github.com/RoaringBitmap/CRoaring/blob/f36488a1883cbf72896ac8b7bca47cdab4cb9954/src/containers/containers.c#L180-L252) | Its writable extraction reuses a uniquely referenced container and clones a shared one. Count explicit holders, but start with a whole slice/map as the copy unit; do not adopt C memory management. |
| C++: [Qt implicit sharing](https://doc.qt.io/qt-6/implicit-sharing.html), [`QList`](https://github.com/qt/qtbase/blob/v6.8.0/src/corelib/tools/qlist.h#L627-L633) and [`QHash`](https://github.com/qt/qtbase/blob/v6.8.0/src/corelib/tools/qhash.h#L1229-L1232) | Qt can count value copies and detach even on mutable iterator access. Go has no assignment hook: make `Share` explicit and expose no writable iterator that could bypass the decision. |
| Go: [`google/btree.Clone`](https://github.com/google/btree/blob/v1.1.3/btree_generic.go#L624-L635) and [`mutableFor`](https://github.com/google/btree/blob/v1.1.3/btree_generic.go#L235-L253) | Separate write contexts let unchanged nodes stay shared. Path copying is an alternative if large collections repeatedly change one entry; not the first choice for contiguous slices and native map lookups. |
| Go: [`atomic.Value` read-mostly example](https://pkg.go.dev/sync/atomic#example-Value-ReadMostly) | Publishing a fully copied immutable map is simple and a useful baseline. It pays on every published update; neither of our policies copies every write. Publication and ownership are separate concerns. |

Go's typed [`copy` path](https://github.com/golang/go/blob/go1.27.0/src/runtime/mbarrier.go#L276-L328) handles GC barriers for pointer-containing slices; [`memmove` on amd64](https://github.com/golang/go/blob/go1.27.0/src/runtime/memmove_amd64.s) already has architecture-tuned paths. First profile detachment, admission, and allocation **separately**. A faster byte mover cannot help a sole holder that copies nothing.

| Measure separately | Baselines and proposed acceptance criteria |
|---|---|
| Never shared versus shared then sole again | Compare the same point reads and existing-slot overwrites against native `[]T`/`map[K]V`; drop the sibling before timing the formerly shared case. Both owe zero isolation copies. Target zero steady-state allocations. Only optimize away the retained gate if it matters and no operation or waiter can still use it. Measure `Share`/`Drop` separately as fan-out grows. |
| Shared idle, pinned point read, long reader, overlapping writer, then 100 private writes | Compare manual eager clone, clone-on-first-shared-write, and a lock-protected native collection. Check copy counts for controlled admissions in an instrumented test build. Measure ns/op, B/op, allocs/op and contention in a normal build with test hooks and counters compiled out. |
| `WriteBytes` by source form | Compare a writable handle, read-only handle, snapshot, and scoped view with `dst.Write(raw)` on the same non-allocating writer. Report allocations as well as payload copies. Keep `ByteSource` unless measurements show interface boxing costs enough to justify a different signature. |
| Size, type and retention | Sweep 0, 1, 16, 1K and 64K elements; byte, numeric and pointer-rich slices; integer and string map keys with scalar and reference-valued payloads. Include spare-capacity append, insert/delete, long read callbacks, many holders and retained durable snapshots. Report snapshot cost separately from `Share`. |

Run repeated `go test -run='^$' -bench=. -benchmem -count=10` on real amd64 and arm64 hosts and compare with `benchstat`, recording Go version and CPU. An optional byte-only detach kernel is a candidate for [`simd`/`archsimd`](https://go.dev/blog/archsimd) or assembly **only** if it beats builtin `copy` end to end: proposed gate is at least 10% improvement on the targeted workload with no significant common-path regression over 5%. These are acceptance targets, not measured results.

Any such path needs Go-version/build tags, runtime CPU-feature dispatch, exact bounds for unaligned inputs and tails, and a `purego` fallback; use the instrumented Go path for race builds. `//go:noescape` is appropriate only for a verified non-retaining assembly declaration. Do not copy pointer-bearing data with raw byte stores, depend on runtime map layout, or bypass barriers with `//go:linkname`. Test optimized and portable results against each other under GC stress and `checkptr` before enabling a fast path.

### Measurements for the portable implementation

Go 1.27.0, darwin/arm64, Apple M1 Max (10 cores). From the module root, run `go test -run='^$' -bench=. -benchmem -benchtime=100ms -count=15` on a native host and summarize with `benchstat`. Use `go test -race ./...` for the race suite and `go test -race -tags=cowtest .` for the deterministic admission tests. The default benchmark build contains neither the hook nor its counters.

| Workload | Median time | Allocation |
|---|---:|---:|
| Native slice: point read / overwrite | 2.87 / 2.22 ns | 0 B/op |
| `RWMutex` slice: point read / overwrite | 14.8 / 19.8 ns | 0 B/op |
| Never-shared slice: point read / overwrite | 5.49 / 4.95 ns | 0 B/op |
| Formerly shared, now sole slice: point read / overwrite | 5.49 / 5.02 ns | 0 B/op |
| Native map: lookup / overwrite | 2.78 / 4.96 ns | 0 B/op |
| `RWMutex` map: lookup / overwrite | 14.6 / 19.8 ns | 0 B/op |
| Never-shared map: lookup / overwrite | 4.64 / 9.52 ns | 0 B/op |
| Formerly shared, now sole map: lookup / overwrite | 4.57 / 9.64 ns | 0 B/op |
| Share, edit one byte of 1 KiB, drop: default / multi-idle / multi-reader | 171 / 50 / 202 ns | 1,072 / 48 / 1,072 B/op |
| 1 KiB byte-slice snapshot / 1,024-entry integer map snapshot | 216 ns / 6.08 µs | 1 KiB / 36.1 KiB per snapshot |
| Parallel conditional writers sharing a 1 KiB source | 460 ns | 1,041 B/op; overlap is scheduler-dependent |
| `WriteBytes`: native `Write` / editor / shared read-only / snapshot / scoped view | 2.23 / 5.97 / 6.30 / 4.30 / 4.29 ns | 0 B/op for all five concrete calls |

Reclaiming the sole holder reduced its steady-state access from 27–29 ns to the never-shared range. Dispatching `WriteBytes` directly to the source retained the public `ByteSource` signature and eliminated the 24-byte interface box on snapshots and scoped views.

**First shared map edits.** Ten interleaved 100 ms samples, 1,024 live entries. The insert/delete workload detaches on insert and then deletes privately; delete-first measures detachment on delete. Eager uses native `maps.Clone` and the same edits without handle bookkeeping.

| Source and workload | Eager | COW before: reinsert | COW after: clone | COW allocation before / after |
|---|---:|---:|---:|---:|
| Dense integer, insert/delete | 5.78 µs | 22.58 µs | 5.86 µs | 36.15 / 36.15 KiB |
| Dense integer, delete-first | 5.59 µs | 21.91 µs | 5.46 µs | 36.15 / 36.15 KiB |
| Dense string/pointer, insert/delete | 8.37 µs | 28.59 µs | 8.28 µs | 53.40 / 53.40 KiB |
| Sparse integer, insert/delete | 318 µs | 87 µs | 329 µs | 36.15 KiB / 2.26 MiB |
| Sparse integer, delete-first | 337 µs | 90 µs | 322 µs | 36.15 KiB / 2.26 MiB |

The sparse map once held 65,536 keys; all but every 64th key were deleted before timing. `maps.Clone` can retain that table capacity. Go exposes no portable capacity query for an arbitrary native map. For a known heavily pruned input that will split repeatedly, compact it **once** before taking it: `m := make(map[K]V, len(src)); maps.Copy(m, src); w := cow.TakeMap(m)`. The default optimizes dense maps rather than charging every detach for compaction.

**Concurrent reads without writers.** `BenchmarkParallelReads` gives each worker its own read-only handle or uses a single already-built snapshot. At 10 workers, aggregate ns/op (shared / `RWMutex` / snapshot) was 0.66 / 114 / 0.50 for slice `At` and 3.42 / 122 / 4.08 for map `Get`, with the cow figures varying by up to 12% between samples. These are throughput figures, not individual lookup latency. They use the default policy, whose shared reads take no lock. In multi-access mode a live point read still registers and releases a pin; use `Read` to amortize admission across several lookups, or a snapshot if readers can reuse a frozen version.

**Atomic holder count versus the gate in default mode.** Eight interleaved 100 ms samples at `GOMAXPROCS=8`.

| Workload | Gate and pins | Atomic count |
|---|---:|---:|
| Shared slice point read: default / multi-access | 27.9 / 27.8 ns | 5.28 / 27.9 ns |
| Parallel shared reads: slice / map | 287 / 287 ns | 0.59 / 2.97 ns |
| Share and drop | 35.4 ns | 19.0 ns |
| Share, edit one byte of 1 KiB, drop: default / multi-idle | 183 / 66.9 ns | 156 / 48.2 ns |
| Parallel conditional writers sharing a 1 KiB source | 488 ns, 671 B/op | 404 ns, 926 B/op |

**Standard `sync` instead of `gostdlib/base`.** The package needs only `Mutex`, which `base` aliases. Linking `base` for it grew a small program from 2.4 to 54.8 MB, from 60 to 839 packages, and from 4 to 25 MB of resident memory at startup. Cloning 1 KiB with `slices.Clone` went from 130 to 206 ns, because each GC cycle has more to scan; with the GC off the two match.

**Backend decision:** keep typed Go `copy` and standard map operations. The 64 KiB detach CPU profile did not identify byte movement as the dominant cost, and the competing-writer mutex profile showed contention in admission and commit. There is no measured end-to-end win for `unsafe`, assembly, or SIMD. The suite cross-builds for linux/amd64; native amd64 measurements remain outstanding rather than treating translation or cross-compilation as a benchmark.

## Risks / Trade-offs

- **Conditional mode is not version isolation for idle holders, even read-only ones.** Keep it opt-in. A callback is for a stable read now; `Snapshot` is for keeping one.
- **First conflicting write to a large collection can be expensive.** It copies the retained slice or scans the map; sparse maps can cost more to scan than their live count suggests. Multiple divergent holders retain multiple backings. Measure this cost before considering segmented slices or a persistent map.
- **Native aliases and nested references bypass structural protection.** The safe constructors copy input. Reserve `Take` and `Borrow` for callers that control alias lifetime.

## Migration Plan

Ship as the standalone module `github.com/johnsiilver/cow` with `go 1.27.0` in its `go.mod`. Deliver the portable package with both policies and handle types first. Specialize only after benchmarks; disabling an optimized backend must not change either copy policy. There is no data migration.
