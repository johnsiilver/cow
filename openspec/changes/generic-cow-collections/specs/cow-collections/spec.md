# Copy-on-write collections

## Purpose

Let any number of read-only and read/write handles share slice or map storage. Choose whether a writer branches because another holder exists on its version or because another holder is actively accessing it.

## ADDED Requirements

### Requirement: Go 1.27 baseline and native iterators

The package SHALL ship as the module `github.com/johnsiilver/cow` with `go 1.27.0` in its `go.mod`, without requiring experiments for the default build. Slice and map snapshots and scoped read views SHALL expose `Range` method values usable directly in a `for range` loop and assignable to `iter.Seq2[int, T]` and `iter.Seq2[K, V]`, respectively.

#### Scenario: Iterate on the minimum supported toolchain
- **WHEN** a caller using Go 1.27 ranges over `view.Range` inside `Read` and breaks after the first pair
- **THEN** the loop compiles without an adapter and the iterator yields no further pairs

### Requirement: Explicit holders

`Share()` on any live holder SHALL create another holder on its current version in O(1), without copying elements or entries. Sharing SHALL support arbitrary fan-out and chains of shares, with no distinguished original holder. Go assignment SHALL alias the same holder, not register another; losing an alias is not a `Drop()`. A sole registered holder SHALL NOT copy for isolation in either mode.

#### Scenario: Share a share
- **WHEN** A shares with B, B shares with C, and C shares with D
- **THEN** all four are distinct holders on one version, regardless of which holder is used or dropped first

#### Scenario: Share after divergence
- **WHEN** A, B, C and D share a version, B detaches on write, shares its changed version with E, and then drops its handle
- **THEN** E retains B's changed version while A, C and D retain their original version

### Requirement: Read-only and read/write shares

A writer's `Share()` SHALL return a read/write holder; `ShareReadOnly()` SHALL return a read-only holder at the same cost and on the same version. Both SHALL count equally as holders. The read-only type SHALL expose no mutators or writable shares of its version. Its `Share()` SHALL stay read-only; its `Edit()` SHALL make an independent writable shallow copy. Read-only restricts writes through the handle, not visibility of other holders' writes or mutability of referents.

#### Scenario: An idle read-only holder counts in default mode
- **WHEN** B has a writable handle, R is its only sibling from `ShareReadOnly()`, and B writes while R is idle
- **THEN** B changes its own private copy and R continues to read the old value

#### Scenario: Read-only does not mean frozen in multi-access mode
- **WHEN** B writes while its read-only sibling R is idle and then writes again while R is inside `Read`
- **THEN** R sees the first write but not the second; the second write goes to B's private copy

#### Scenario: Make a writable copy from a read-only source
- **WHEN** R makes a read-only share S and uses `Edit()` to make a writable copy W
- **THEN** neither R nor S has a setter, and writing through W cannot change R or S under either policy

### Requirement: Type-safe access and lifetime boundaries

Ordinary Go type conversions SHALL NOT allow a consumer to turn a read-only handle into a writer on its version, or a scoped read view into a live handle or durable snapshot. Making a native copy inside a scoped read SHALL remain possible.

#### Scenario: Consumer attempts to bypass the boundary
- **WHEN** a consumer package directly converts a `ReadOnlySlice` or `ReadOnlyMap` to the corresponding editor, or a `SliceRead` or `MapRead` to its corresponding snapshot type
- **THEN** the expressions fail to type-check without relying on a runtime permission check

### Requirement: Edit starts with fresh options

`Edit(opts...)` on a read-only handle or snapshot SHALL create an independent writer whose policy is determined solely by `opts`. Without options it SHALL use the default policy; `WithMultiAccessCopy()` selects the alternative. Both kinds of share, unlike `Edit`, SHALL inherit their holder's policy.

#### Scenario: Edit from a multi-access source
- **WHEN** a read-only holder from a multi-access version creates one writer with `Edit()` and another with `Edit(WithMultiAccessCopy())`, and each new writer shares with an idle sibling before writing
- **THEN** the first writer detaches from its sibling, the second writes in place, and neither changes the source

### Requirement: Dropping a holder

`Drop()` SHALL release one holder's reference to its version without copying, clearing the collection, or finding a successor. It SHALL invalidate that handle and all its assignment aliases, but no independently shared handle or snapshot. Its bookkeeping SHALL be O(1) in the number of holders. Calling any holder method on a zero or dropped handle, including a second `Drop`, SHALL panic.

#### Scenario: Drop in any order
- **WHEN** A, B, C and D share a version, `alias := b` is made, and A, B and D drop
- **THEN** `alias` can neither read nor drop B again; C still sees the contents and can write in place under either policy

#### Scenario: Drop the last holder
- **WHEN** the sole remaining holder takes a durable snapshot and drops
- **THEN** the dropped handle no longer retains the version, and the snapshot remains readable without a successor holder

### Requirement: Default copy on shared ownership

By default, a writer admitted to modify a version with another live holder SHALL apply its change to private storage, not to the source. It SHALL remain a holder and reader of the source until the private edit commits. A successful edit SHALL switch only its own handle. Subsequent private writes SHALL NOT copy for isolation.

#### Scenario: Only B writes
- **WHEN** A, B, C and D share `{"port":80}` and B sets the port to `443` and then `8443` while the others are idle
- **THEN** only B reads `8443`; A, C and D still share `80`, and B's two writes together cause one isolation copy

#### Scenario: Two default-mode writers both observe sharing
- **WHEN** B is paused while copying a map shared with A and A is admitted to change another key before B commits
- **THEN** A still sees B as a holder and edits a private copy too; neither mutates the other's source, and each committed version contains only its own change to the original

### Requirement: Opt-in copy on overlapping access

A modifying writer using `WithMultiAccessCopy()` SHALL edit privately if it observes a source read pin. If it observes an in-place writer, it SHALL wait, then edit privately if still shared or in place if now sole with no foreign access. Otherwise it SHALL write in place. A detaching writer SHALL stay registered and keep its source pinned until commit or failure. Access on another version SHALL NOT force a split.

#### Scenario: Idle holders see the change
- **WHEN** A, B, C and D share `{"port":80}` in this mode and B sets the port to `443` while the others are idle
- **THEN** all four read `443`; no isolation copy occurred

#### Scenario: Some holders are reading and some are idle
- **WHEN** A and C are inside `Read` on that `443` version, D is idle, and B sets the port to `8443`
- **THEN** B makes one copy and reads `8443`; A and C keep reading `443`, and D still shares `443` with them afterwards

#### Scenario: Two writers overlap and the version is still shared
- **WHEN** B observes A writing `x` in place, waits to write `y`, and another holder remains on the version when B resumes
- **THEN** B edits a private copy including A's committed `x`; holders on the source do not see B's `y`

#### Scenario: Waiting writer becomes sole
- **WHEN** B observes its only sibling A writing in place, and A finishes and drops before B is readmitted, with no foreign access outstanding
- **THEN** B sees A's completed write and applies its own in place; the earlier conflict causes no isolation copy

#### Scenario: A copying writer is itself an active reader
- **WHEN** B starts copying because A is reading, then A finishes its read and writes before B commits, with no other holders
- **THEN** A still sees B's source pin and edits privately; both writers start from the original contents and neither sees the other's edit

#### Scenario: Slice header changes are visible too
- **WHEN** A and B share a one-element slice in this mode, B is idle, and A appends enough elements to grow the allocation
- **THEN** B sees the new length and elements; native growth is not an isolation copy

### Requirement: Temporary reads and durable snapshots

`Len`, `At`, and `Get` on a shared handle SHALL count as active reads during their admitted access to the data. No read or clone SHALL access native storage during an in-place mutation. `Read(fn)` SHALL pin a stable view through callback exit, including panic; the view and its iterator MUST NOT be used outside the callback. `Snapshot()` SHALL produce an independently backed shallow version, readable after any write or drop, requiring no release.

#### Scenario: A point read can cause a split
- **WHEN** a writer in multi-access mode is admitted after a sibling's `Get` is pinned but before the lookup ends
- **THEN** the writer edits privately and the sibling stays on the old version; if the read ended before admission it would not, by itself, trigger a split

#### Scenario: A read arrives after the writer is admitted
- **WHEN** A has claimed an in-place write, B starts a read of that version, and A finishes before any other write
- **THEN** B's read waits and sees A's completed edit; it does not retroactively force A to copy

#### Scenario: End of a read is not the end of ownership
- **WHEN** B finishes a read without a concurrent write, retains an earlier snapshot of the contents, and A then modifies their common version in multi-access mode
- **THEN** B observes the change, its snapshot does not, and the write does not detach

### Requirement: Native input ownership

`FromSlice` and `FromMap` SHALL start editors with independent shallow copies. `BorrowSlice` and `BorrowMap` SHALL create read-only views without copying; callers MUST keep their input unmodified and unrecycled while the views use it. `TakeSlice` and `TakeMap` SHALL start exclusive editors without copying; callers MUST relinquish all aliases to that storage. Taking and borrowing SHALL be explicit, not default behavior.

#### Scenario: Caller keeps using an input map
- **WHEN** the caller creates an editor with `FromMap` and then inserts, replaces, or deletes entries in the input
- **THEN** the editor still has the original entries

#### Scenario: Borrow then write
- **WHEN** an editor derived from `BorrowSlice(input)` overwrites an element
- **THEN** the borrowed snapshot and `input` still contain the original element

#### Scenario: Take exclusive native input
- **WHEN** a caller gives its sole native map to `TakeMap` and the editor replaces an entry before taking any snapshot
- **THEN** no copy of the entries is required and the editor reads the replacement

### Requirement: Shallow isolation and native export

Isolation SHALL apply to slice slots and map entries, not objects reachable through them. Reads and iteration SHALL return elements, keys and values by ordinary Go assignment, without exposing the collection's backing slice, native map or slot addresses as accessors. `Copy()` on either live handle, a scoped read view, or a snapshot (including borrowed input) SHALL export a coherent, independently writable native collection in one shallow copy without an intermediate snapshot.

#### Scenario: Pointer-valued map
- **WHEN** a snapshot holds a pointer `p` and an editor replaces the entry with `q`
- **THEN** the snapshot still holds `p`; writes through `p` are visible to other holders of `p`, not isolated by the collection

#### Scenario: Native export while a read is pinned
- **WHEN** a caller takes `v.Copy()` inside `Read`, returns from the callback, then changes a slot or deletes an entry in the native result
- **THEN** the export retains the version the callback saw, remains writable after return, and its structural changes do not affect the source

### Requirement: Write a byte slice to an `io.Writer`

`WriteBytes(dst, src)` SHALL accept either byte handle, `Slice[byte]` (including borrowed input), or `SliceRead[byte]` within its callback. It SHALL call `dst.Write(p)` once with stable visible bytes, even for empty input, without a payload copy. On return or panic it SHALL release only a pin it acquired. As required by `io.Writer`, `dst` MUST NOT modify or retain `p`.

#### Scenario: Write while a sibling changes the bytes
- **WHEN** a destination is blocked inside `Write` reading `"cat"` from a read-only holder and a writable sibling changes the first byte to `'b'` under `WithMultiAccessCopy()`
- **THEN** the destination still receives `"cat"`, the sibling reads `"bat"`, and the only isolation copy is the sibling's

### Requirement: Byte writer results

`WriteBytes` SHALL NOT retry. For `0 <= n <= len(p)` it SHALL return `n` and the writer's error, substituting `io.ErrShortWrite` only for a short count with nil error. For any other `n` it SHALL return zero and the writer's error, or a non-nil invalid-count error if none was supplied.

#### Scenario: Short or failed output
- **WHEN** the destination accepts two of three bytes
- **THEN** `WriteBytes` returns two and the destination's error, or two and `io.ErrShortWrite` if the destination returned no error

#### Scenario: Impossible output count
- **WHEN** a destination handed three bytes reports `-1` or `4`
- **THEN** `WriteBytes` returns zero and an error, whether or not the destination supplied one, and does not retry or leave the read active

### Requirement: Slice operations

Slices SHALL support length, indexed reads and replacement, append, and truncation to `0 <= n <= Len()`. Invalid indexes or lengths SHALL panic without changing the editor. Iteration on a snapshot or scoped view SHALL visit increasing indexes and stop on the first `false` returned by the visitor. Empty append and truncation to the current length SHALL be no-ops.

#### Scenario: Append after shortening a shared slice
- **WHEN** an editor of `[a,b,c]` shares with B under the default policy, truncates to one element, then appends `x` even though the old array had spare room
- **THEN** B still reads `[a,b,c]` and the editor reads `[a,x]`

#### Scenario: Invalid edit
- **WHEN** an editor of length two attempts `Set(2, v)`, `Truncate(-1)`, or `Truncate(3)`
- **THEN** each attempt panics and leaves its length and elements unchanged

### Requirement: Map operations

Maps SHALL use Go's `comparable` key constraint and native key equality. They SHALL support length, lookup returning `(value, found)`, insert or replace, delete, and clear. A miss SHALL return the zero value and `false`. Deleting a missing key SHALL be a no-op. Iteration on a snapshot or scoped view SHALL visit each entry once in unspecified order unless the visitor returns `false`.

#### Scenario: Present zero versus miss
- **WHEN** an editor stores zero at key `a`, publishes a snapshot, deletes `a` and inserts `b`
- **THEN** the snapshot returns `(0, true)` for `a` and `(0, false)` for `b`; the editor no longer finds `a`

#### Scenario: Clear includes non-reflexive keys
- **WHEN** a map editor with a floating-point NaN key publishes a snapshot and then clears the map
- **THEN** the editor has length zero and the snapshot still yields the original entry during iteration

### Requirement: Nil and empty values

A zero `Slice[T]` or `Map[K,V]` snapshot SHALL represent a nil native collection; its `Edit()` SHALL return an initialized handle over nil storage. Zero editor and read-only holder values SHALL remain invalid. `Copy()` and no-op edits SHALL preserve nil versus initialized-empty. Appending elements or setting the first key SHALL initialize nil storage. Truncating an initialized slice to zero or clearing an initialized map SHALL leave it non-nil.

#### Scenario: Start from a nil map
- **WHEN** `var s cow.Map[string,int]; w := s.Edit()` creates a writer, and `w` deletes a missing key, clears, takes snapshot `a`, inserts its first key, then clears and takes snapshot `b`
- **THEN** `a.Copy()` is nil and `b.Copy()` is a non-nil empty map

### Requirement: Invalid operations preserve ownership

An invalid index, truncation length, overflowing append length, or dynamically unhashable map key SHALL panic without changing contents, nil state, or holder membership. A rejected edit SHALL NOT publish an in-place write claim or a source-copy pin. Gates, read pins, and writer claims SHALL be released on panic. This does not undo unrelated writes or user callback side effects.

#### Scenario: An invalid edit is not a competing writer
- **WHEN** A attempts an invalid edit while B submits a valid write on their shared multi-access version, with no other access
- **THEN** A's edit panics, B writes in place, and both see B's change

#### Scenario: Invalid shared map edit does not split the writer
- **WHEN** A and B share a `MapEditor[any,int]` version in multi-access mode, B calls `Set` with a `[]byte` key during A's read, and the caller recovers
- **THEN** no entry or private version was published; a valid write through B after A's read ends is visible to A

#### Scenario: Invalid first insertion into a nil map
- **WHEN** the first `Set` on a valid editor over a nil `map[any]int` panics on a dynamically unhashable key
- **THEN** `Copy()` still returns nil and the next valid insertion succeeds

### Requirement: No-op writes

Deleting a missing key, clearing an empty map, appending no elements, or truncating to the current length SHALL NOT cause a detach in either mode. A valid `Set` SHALL count as a write without requiring equality on arbitrary elements or values.

#### Scenario: Preserve the sharing relationship
- **WHEN** A and B share a map in multi-access mode, A deletes a missing key during B's read, then A inserts a key after B's read ends
- **THEN** B sees the insertion because the missed delete did not split the holders

### Requirement: Concurrency and lifetime

Properly published snapshots SHALL support simultaneous reads. Distinct holders SHALL support concurrent access under the chosen policy. Callers MUST serialize operations on a single holder and its assignment aliases, including completing callbacks before reusing or dropping the holder. A `Read` callback can use its scoped view and independently shared handles, not re-enter the holder that supplied the view. Mutable referents and native input aliases remain the caller's responsibility.

#### Scenario: Publish to concurrent readers
- **WHEN** a snapshot of scalar entries is sent over a channel and two goroutines edit separate forks while a third ranges over the snapshot
- **THEN** the reader sees only the published entries, and collection accesses do not race
