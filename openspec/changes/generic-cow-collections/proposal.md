# Proposal: Copy-on-write slices and maps

## Why

A Go slice or map can be handed to another owner cheaply, but ordinary assignment cannot say whether a subsequent write should be private or visible to both. `cow` should make sharing explicit and never charge a sole holder for a copy just to write.

## What Changes

- Provide read/write and read-only handles for generic slices and maps. From a writer, `Share()` gives another writable handle and `ShareReadOnly()` gives a handle with no mutators. Sharing and `Drop()` take O(1) bookkeeping regardless of fan-out. Go assignment aliases one handle; a writer with no other holders of its version writes in place.
- Offer two policies. By default a writer copies if another holder exists on its version. With `WithMultiAccessCopy()`, idle holders see the change; an overlapping access calls for a private edit. A writer that waited rechecks whether it is now alone. Only a successful private edit moves the writer to the new version.
- Separate a temporary read from a durable snapshot. `Copy()` exports native storage in one shallow copy from any handle, snapshot, or scoped read view. For `[]byte`, `WriteBytes(dst, src)` passes the bytes directly to an `io.Writer` for the duration of its `Write` call.
- Set allocation and copying budgets, and require measured improvements before introducing `unsafe`, compiler directives, or SIMD. The [design](design.md) compares C, C++, and Go implementations and defines the benchmark workloads.

## Capabilities

### New Capabilities

- `cow-collections`: Share, read, write, snapshot, and drop Go slice and map handles. The [behavior spec](specs/cow-collections/spec.md) defines both copy policies and the ownership boundary.

### Modified Capabilities

None.

## Impact

The package is its own module, `github.com/johnsiilver/cow`, with `go 1.27.0` in its `go.mod`. It uses the standard `sync` rather than the one in `github.com/gostdlib/base`; the [design](design.md#measurements-for-the-portable-implementation) records why.
