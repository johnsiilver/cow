package cow

import "maps"

// MapEditor is a writable map handle. Use Share, not assignment, to create another holder.
type MapEditor[K comparable, V any] struct{ liveMap[K, V, writable] }

// ReadOnlyMap is a live read-only map handle, not a frozen snapshot.
type ReadOnlyMap[K comparable, V any] struct{ liveMap[K, V, readOnly] }

type liveMap[K comparable, V, P any] struct{ h *holder[map[K]V] }

// Map is a durable read-only map or a view of explicitly borrowed input. Its zero value represents a nil map.
type Map[K comparable, V any] struct{ data map[K]V }

// MapRead is a stable view valid only inside the Read callback that supplied it.
type MapRead[K comparable, V any] struct{ scoped map[K]V }

// FromMap copies src into a new writer. The caller retains ownership of src.
func FromMap[K comparable, V any](src map[K]V, opts ...Option) MapEditor[K, V] {
	return TakeMap(maps.Clone(src), opts...)
}

// TakeMap creates a writer without copying. The caller relinquishes all native aliases to the map.
func TakeMap[K comparable, V any](src map[K]V, opts ...Option) MapEditor[K, V] {
	return MapEditor[K, V]{liveMap[K, V, writable]{newHolder(src, opts)}}
}

// BorrowMap views src without copying. It must remain unmodified and unrecycled while in use.
func BorrowMap[K comparable, V any](src map[K]V) Map[K, V] { return Map[K, V]{src} }

// Share creates another writable holder on the current version, inheriting its copy policy.
func (m MapEditor[K, V]) Share() MapEditor[K, V] {
	return MapEditor[K, V]{liveMap[K, V, writable]{m.h.share()}}
}

// ShareReadOnly creates a read-only holder on the current version.
func (m MapEditor[K, V]) ShareReadOnly() ReadOnlyMap[K, V] {
	return ReadOnlyMap[K, V]{liveMap[K, V, readOnly]{m.h.share()}}
}

// Share creates another read-only holder on the current version.
func (m ReadOnlyMap[K, V]) Share() ReadOnlyMap[K, V] {
	return ReadOnlyMap[K, V]{liveMap[K, V, readOnly]{m.h.share()}}
}

// Drop unregisters this handle and invalidates its assignment aliases.
func (m liveMap[K, V, P]) Drop() { m.h.drop() }

// Len returns the current number of entries.
func (m liveMap[K, V, P]) Len() int {
	data, pin := m.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	return len(data)
}

// Get looks up key, distinguishing a stored zero from a missing entry.
func (m liveMap[K, V, P]) Get(key K) (V, bool) {
	data, pin := m.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	value, ok := data[key]
	return value, ok
}

// Read keeps a version stable through fn's return or panic. Use the view, not the originating handle, inside fn.
func (m liveMap[K, V, P]) Read(fn func(MapRead[K, V])) {
	data, pin := m.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	fn(MapRead[K, V]{data})
}

// Copy returns an independently writable shallow copy, preserving nil.
func (m liveMap[K, V, P]) Copy() map[K]V {
	data, pin := m.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	return maps.Clone(data)
}

// Snapshot returns an independently backed shallow version that needs no Drop.
func (m liveMap[K, V, P]) Snapshot() Map[K, V] { return Map[K, V]{m.Copy()} }

// Edit makes an independent writer. Its policy is selected by opts, not inherited from the source.
func (m ReadOnlyMap[K, V]) Edit(opts ...Option) MapEditor[K, V] { return TakeMap(m.Copy(), opts...) }

// Set inserts or replaces key. The first successful insert initializes a nil map.
func (m MapEditor[K, V]) Set(key K, value V) {
	valid := func(map[K]V) bool {
		var empty map[K]struct{}
		_ = empty[key] // Native hashability check, without searching the source map a second time.
		return true
	}
	m.h.modify(valid, func(data map[K]V, private bool) map[K]V {
		switch {
		case data == nil || (private && len(data) == 0):
			data = make(map[K]V)
		case private:
			data = maps.Clone(data)
		}
		data[key] = value
		return data
	})
}

// Delete removes key. A missing key does not split a shared version.
func (m MapEditor[K, V]) Delete(key K) {
	found := func(data map[K]V) bool { _, ok := data[key]; return ok }
	m.h.modify(found, func(data map[K]V, private bool) map[K]V {
		if private {
			if len(data) == 1 {
				return make(map[K]V)
			}
			data = maps.Clone(data)
		}
		delete(data, key)
		return data
	})
}

// Clear removes all entries, including non-reflexive keys such as NaN. A nil map stays nil.
func (m MapEditor[K, V]) Clear() {
	m.h.modify(func(data map[K]V) bool { return len(data) != 0 }, func(data map[K]V, private bool) map[K]V {
		if private {
			return make(map[K]V)
		}
		clear(data)
		return data
	})
}

// Len returns the number of entries.
func (m Map[K, V]) Len() int { return len(m.data) }

// Get looks up key in the snapshot.
func (m Map[K, V]) Get(key K) (V, bool) { v, ok := m.data[key]; return v, ok }

// Range yields each entry once in unspecified order, stopping when yield returns false.
func (m Map[K, V]) Range(yield func(K, V) bool) { MapRead[K, V]{m.data}.Range(yield) }

// Copy returns an independently writable shallow copy.
func (m Map[K, V]) Copy() map[K]V { return maps.Clone(m.data) }

// Edit returns an independent writer with the supplied options.
func (m Map[K, V]) Edit(opts ...Option) MapEditor[K, V] { return FromMap(m.data, opts...) }

// Len returns the number of entries in the pinned map.
func (m MapRead[K, V]) Len() int { return len(m.scoped) }

// Get looks up key in the pinned map.
func (m MapRead[K, V]) Get(key K) (V, bool) { v, ok := m.scoped[key]; return v, ok }

// Range yields entries in unspecified order. Consume the iterator inside the Read callback.
func (m MapRead[K, V]) Range(yield func(K, V) bool) {
	for k, value := range m.scoped {
		if !yield(k, value) {
			return
		}
	}
}

// Copy returns an independently writable shallow copy that can outlive the callback.
func (m MapRead[K, V]) Copy() map[K]V { return maps.Clone(m.scoped) }
