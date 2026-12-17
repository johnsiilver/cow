// Package cow provides copy-on-write slices and maps. A writer normally detaches before changing a version held by
// another handle. WithMultiAccessCopy instead lets idle handles see the change. A writer detaches if a sibling is
// reading; if a sibling is writing in place, it waits, then detaches unless it has become the sole holder.
//
// Share or ShareReadOnly registers a new handle without copying the collection. Assignment aliases the same handle.
// Serialize operations on a handle and its assignment aliases; give each concurrent user its own share. Drop a handle
// when finished: garbage collection does not unregister abandoned handles. Forgetting costs an unnecessary copy on a
// later write, never correctness. Dropping a handle invalidates its assignment aliases, but not its shares. Zero and
// dropped handles panic on use.
//
// Read provides a stable view for the duration of a callback. Do not re-enter that handle from the callback, or use the
// view or its iterator after returning. Snapshot makes a durable read-only copy; Copy exports independent native storage.
// All copies are shallow: mutating through an element, key, or value that contains a reference bypasses copy-on-write.
package cow
