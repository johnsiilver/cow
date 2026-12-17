# Implementation tasks

## 1. Holder identity and copy policy

- [x] 1.1 Set `go 1.27.0` in the `github.com/johnsiilver/cow` `go.mod`; verify `go list -m` resolves to `github.com/johnsiilver/cow` and run the module tests on the minimum toolchain.
- [x] 1.2 Implement `Share`, `ShareReadOnly`, and `Drop`. Verify zero and dropped handles panic, assignment aliases die together, sharing and dropping copy no elements, and a surviving sole holder writes in place.
- [x] 1.3 Implement per-version admission and read pins for point and scoped reads. Use barriers, not sleeps: pause a `Get` before a sibling writes; reverse the order and verify the reader waits and sees the committed write. Test a waiting writer both while still shared and after its last sibling drops. Assert visibility and isolation-copy counts.
- [x] 1.4 Implement private edit commit and panic-safe cleanup. Pause a default-mode writer mid-copy and admit its sibling before commit. In multi-access mode end the read that triggered the split, then admit the former reader to write while only the copying writer's pin remains. In both tests each writer must publish only its own edit. Verify a panicking callback releases its pin and waiters make progress. Compile admission hooks and counters only into the instrumented test build.

## 2. Slice and map editors

- [x] 2.1 Implement slice ownership, edits and views. Verify zero snapshot versus zero handle, nil versus empty, invalid bounds without a split, spare-capacity append, truncate then append, and shallow pointer values.
- [x] 2.2 Implement native-map operations. Verify misses, stored zero, NaN-key clear, and invalid dynamic keys on `Get`, `Set`, and `Delete` under both policies. Exercise validation under the gate, an in-place edit over nil storage, and a shared edit needing a candidate; after recovery verify original contents, membership, and progress on the next access.
- [x] 2.3 Enforce distinct public representations. Type-check external-consumer negative cases for converting read-only handles to editors and scoped views to live handles or snapshots, for slices and maps. Verify `Share` inherits, whereas plain `Edit()` from a multi-access read-only handle or its snapshot uses the default and `Edit(WithMultiAccessCopy())` opts in.
- [x] 2.4 Implement direct `Copy()` on both live handles, scoped views, and snapshots. Verify one shallow export rather than two, nil/empty preservation, and an export from inside `Read` that stays independent after the callback exits.
- [x] 2.5 Implement `WriteBytes` and the `send` example. Verify borrowed-storage identity during `Write`, stability during a sibling edit, valid partial counts and errors, and negative/oversized counts with and without a writer error. Assert one call even for empty input, zero reported bytes for invalid counts, and cleanup even on panic without releasing an enclosing view's pin.
- [x] 2.6 Run reference-model sequences and concurrent stress tests under `-race` across share, edit, snapshot and drop. Use the instrumented barrier tests, not scheduler timing, for exact copy counts. Add runnable examples comparing idle-holder writes in both modes and `for range` with early `break`.

## 3. Performance and optional acceleration

- [ ] 3.1 Benchmark the native, eager-copy, locked, and COW paths on amd64 and arm64 with test hooks and counters compiled out. Report never-shared and formerly-shared-now-sole reads and writes separately, then shared-idle, active-reader, writer-collision and snapshot costs. Compare `benchstat`, allocations and contention before considering a sole-holder fast-path change.
  Native arm64 results and the reproduction command are in [the design](design.md#measurements-for-the-portable-implementation). The linux/amd64 binary cross-builds; the native amd64 benchmark is the remaining part of this task.
- [x] 3.2 Benchmark `WriteBytes` with each of the four byte source forms against the same writer's `Write(raw)` using `-benchmem`. Keep the `ByteSource` interface unless the measurements support a change.
- [x] 3.3 Profile before selecting a fast path. Keep typed Go `copy` unless a pointer-free kernel meets the stated end-to-end gate; if selected, verify portable/optimized parity on misaligned and tail lengths, feature-disabled CPUs, `-race`, and `-gcflags=all=-d=checkptr=2`. Record the decision even if the portable path wins.

## 4. Implementation review

- [x] 4.1 Reject invalid edits before they can cause another holder to detach. Cover overlapping writes and retain the separate post-admission panic cleanup test.
- [x] 4.2 Measure native map cloning versus reinsertion for dense and sparse first writes, including delete-first detachment. Adopt the measured backend and document its trade-off.
- [x] 4.3 Provide a routine test target covering the normal and instrumented race suites, and measure parallel read-only handles against snapshots and a locked native collection.
- [x] 4.4 Replace the default policy's gate and read pins with an atomic holder count. Verify under `-race`, with only the count ordering them, that a writer reusing storage never overlaps a sibling's reads, copies, or drop; verify a forgotten handle costs one copy. Remeasure shared reads, sharing, and the multi-access workloads.
