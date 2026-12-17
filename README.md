# cow

[![Go Reference](https://pkg.go.dev/badge/github.com/johnsiilver/cow.svg)](https://pkg.go.dev/github.com/johnsiilver/cow)

Copy-on-write slices and maps for Go.

Assigning a Go slice or map shares its storage, but says nothing about who may change it. `cow` makes that explicit. You hand out shares of a collection in O(1), and a copy is made only when a write would otherwise disturb another holder. A collection with a single holder is always written in place.

- Generic slices and maps, with writable and read-only handles. Read-only is enforced by the compiler.
- A choice of two copy policies: copy when the version is shared, or only when another holder is using it.
- Durable snapshots, scoped reads and native `for range` iteration.

## Install

Requires Go 1.27 or later.

```sh
go get github.com/johnsiilver/cow
```

## Quick start

```go
package main

import (
	"fmt"

	"github.com/johnsiilver/cow"
)

func main() {
	release := cow.TakeSlice([]string{"build", "test", "publish"})
	defer release.Drop()

	original := release.ShareReadOnly() // No elements are copied.
	defer original.Drop()

	dryRun := release.Share()
	defer dryRun.Drop()

	dryRun.Truncate(2) // dryRun gets its own copy here.
	dryRun.Append("report")

	fmt.Println(original.Copy()) // [build test publish]
	fmt.Println(release.Copy())  // [build test publish]
	fmt.Println(dryRun.Copy())   // [build test report]
}
```

Maps work the same way:

```go
stock := cow.FromMap(map[string]int{"tea": 3})
defer stock.Drop()

saved := stock.Snapshot()
stock.Set("tea", 0)
stock.Set("coffee", 2)

fmt.Println(stock.Get("tea")) // 0 true
fmt.Println(saved.Get("tea")) // 3 true
```

## Types

| Slice | Map | What it is | Needs `Drop` |
|---|---|---|---|
| `SliceEditor[T]` | `MapEditor[K, V]` | Writable handle | Yes |
| `ReadOnlySlice[T]` | `ReadOnlyMap[K, V]` | Live handle with no write methods | Yes |
| `Slice[T]` | `Map[K, V]` | Durable snapshot, or a view of borrowed input | No |
| `SliceRead[T]` | `MapRead[K, V]` | View valid only inside a `Read` callback | No |

A read-only handle restricts writes made *through it*. It is not frozen: under `WithMultiAccessCopy` it can see writes made by its siblings. Use `Snapshot` when you need a version that never changes.

### Creating an editor

| Constructor | Copies input | Your obligation |
|---|---|---|
| `FromSlice`, `FromMap` | Yes | None |
| `TakeSlice`, `TakeMap` | No | Never use the input, or anything aliasing it, again |
| `BorrowSlice`, `BorrowMap` | No | Keep the input unmodified while the view is in use. These return a read-only `Slice` or `Map`; call `Edit` for a writer |

To start empty, take a nil collection: `cow.TakeMap[string, int](nil)`. The zero value of an editor or read-only handle is invalid and panics on use.

### Operations

| | Slice | Map |
|---|---|---|
| Read | `Len`, `At` | `Len`, `Get` |
| Write (editors) | `Set`, `Append`, `Truncate` | `Set`, `Delete`, `Clear` |
| Iterate (snapshots and scoped views) | `Range` | `Range` |
| Export a native copy | `Copy` | `Copy` |

Both kinds of handle also have `Share`, `Read`, `Snapshot` and `Drop`. Editors add `ShareReadOnly`. Read-only handles and snapshots have `Edit`, which makes an independent writable copy.

## Copy policies

The policy is chosen when the editor is created. Shares inherit it; `Edit` does not, and uses only the options you pass to it.

| When a handle writes and... | Default | `WithMultiAccessCopy()` |
|---|---|---|
| it is the only holder | Writes in place | Writes in place |
| other holders exist, all idle | Copies first; the others keep the old contents | Writes in place; everyone sees the change |
| another holder is reading | Copies first | Copies first |
| another holder is writing in place | Cannot happen | Waits, then copies unless it is now the only holder |

Only the writer moves to the new copy, and its later writes go straight to that copy until it is shared again. Invalid operations and no-ops, such as deleting a missing key, never cause a copy.

```go
config := cow.TakeMap(map[string]int{"port": 80}, cow.WithMultiAccessCopy())
defer config.Drop()
reader := config.ShareReadOnly()
defer reader.Drop()

config.Set("port", 443) // reader is idle, so it sees this change.

reader.Read(func(view cow.MapRead[string, int]) {
	config.Set("port", 8443)      // reader is active, so config copies first.
	fmt.Println(view.Get("port")) // 443 true
})
```

## Reading and iterating

Each `At`, `Get` or `Len` on a live handle is a separate read. Use `Read` when several lookups must come from the same version. Under `WithMultiAccessCopy` it also avoids paying for a lock on each one:

```go
s.Read(func(view cow.SliceRead[string]) {
	for i, color := range view.Range {
		fmt.Println(i, color)
	}
})
```

Do not keep the view or its iterator after the callback returns, and do not use the originating handle inside it. `view.Copy()` gives you a native copy that can outlive the callback.

### Writing bytes

`WriteBytes` passes a byte collection to an `io.Writer` without copying it. It accepts editors, read-only handles, snapshots and scoped views:

```go
n, err := cow.WriteBytes(os.Stdout, message)
```

## Rules to know

- **Assignment is not sharing.** `b := a` is the same handle. Use `a.Share()` to get another holder.
- **Drop each handle once.** Garbage collection does not unregister a handle, so a forgotten one still counts as a holder. By default that costs one extra copy on the next write. Under `WithMultiAccessCopy` it can also keep the remaining handle on the slower locked path. Dropping a handle invalidates its assignment aliases, not its shares. Using a dropped handle panics.
- **One share per goroutine.** A single handle is not safe for concurrent use, even for reads, but separate shares are. Snapshots can be read from many goroutines at once.
- **Copies are shallow.** Changing something through a pointer, slice or map stored in the collection bypasses copy-on-write. Clone the value, change the clone, then `Set` it.

## Performance

Medians on an Apple M1 Max with Go 1.27.0:

| | Native | `RWMutex` | `cow`, sole holder |
|---|---:|---:|---:|
| Slice read / overwrite | 2.87 / 2.22 ns | 14.8 / 19.8 ns | 5.49 / 4.95 ns |
| Map lookup / overwrite | 2.78 / 4.96 ns | 14.6 / 19.8 ns | 4.64 / 9.52 ns |

By default, reads on a shared handle take no lock, so they scale with the number of readers. With 10 workers, each on its own read-only handle:

| | `RWMutex` | `cow`, shared | `cow`, snapshot |
|---|---:|---:|---:|
| Slice read | 114 ns | 0.66 ns | 0.50 ns |
| Map lookup | 122 ns | 3.42 ns | 4.08 ns |

Some costs to plan for:

- **The first write to a shared version copies the whole collection.** `cow` is a poor fit for large collections that are repeatedly shared and then changed by one entry.
- **Shared reads under `WithMultiAccessCopy` take a lock**, because a sibling may be writing in place: about 28 ns each, and slower than an `RWMutex` under parallel load. Batch lookups with `Read`, or give readers a `Snapshot`, which needs no locking.
- **A heavily pruned map can be expensive to copy**, because the clone may keep its old capacity. Rebuild it into a fresh map before calling `TakeMap`.

The [design document](openspec/changes/generic-cow-collections/design.md#measurements-for-the-portable-implementation) has the full results and method. To run the benchmarks yourself:

```sh
go test -run='^$' -bench=. -benchmem
```

## Development

```sh
go test -race ./...
go test -race -tags=cowtest . # Adds deterministic tests of concurrent access.
```

More detail is in the [runnable examples](example_test.go), the [behavior spec](openspec/changes/generic-cow-collections/specs/cow-collections/spec.md) and the [design](openspec/changes/generic-cow-collections/design.md).

## License

[MIT](LICENSE)
