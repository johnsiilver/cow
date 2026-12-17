package cow

// SliceEditor is a writable slice handle. Use Share, not assignment, to create another holder.
type SliceEditor[T any] struct{ liveSlice[T, writable] }

// ReadOnlySlice is a live read-only handle. With multi-access copying it can see changes made while it is idle.
type ReadOnlySlice[T any] struct{ liveSlice[T, readOnly] }

type liveSlice[T, P any] struct{ h *holder[[]T] }

// Slice is a durable read-only slice or a view of explicitly borrowed input. Its zero value represents a nil slice.
type Slice[T any] struct{ data []T }

// SliceRead is a stable view valid only inside the Read callback that supplied it.
type SliceRead[T any] struct{ scoped []T }

// FromSlice copies src into a new writer. The caller retains ownership of src.
func FromSlice[T any](src []T, opts ...Option) SliceEditor[T] {
	return TakeSlice(cloneSlice(src), opts...)
}

// TakeSlice creates a writer without copying. The caller relinquishes the backing array, including its spare capacity.
func TakeSlice[T any](src []T, opts ...Option) SliceEditor[T] {
	return SliceEditor[T]{liveSlice[T, writable]{newHolder(src, opts)}}
}

// BorrowSlice views src without copying. Its backing storage must remain unmodified and unrecycled while in use.
func BorrowSlice[T any](src []T) Slice[T] { return Slice[T]{src} }

func cloneSlice[T any](src []T) []T {
	if src == nil {
		return nil
	}
	dst := make([]T, len(src))
	copy(dst, src)
	return dst
}

// Share creates another writable holder on the current version, inheriting its copy policy.
func (s SliceEditor[T]) Share() SliceEditor[T] {
	return SliceEditor[T]{liveSlice[T, writable]{s.h.share()}}
}

// ShareReadOnly creates a read-only holder on the current version.
func (s SliceEditor[T]) ShareReadOnly() ReadOnlySlice[T] {
	return ReadOnlySlice[T]{liveSlice[T, readOnly]{s.h.share()}}
}

// Share creates another read-only holder on the current version.
func (s ReadOnlySlice[T]) Share() ReadOnlySlice[T] {
	return ReadOnlySlice[T]{liveSlice[T, readOnly]{s.h.share()}}
}

// Drop unregisters this handle and invalidates its assignment aliases.
func (s liveSlice[T, P]) Drop() { s.h.drop() }

// Len returns the current length.
func (s liveSlice[T, P]) Len() int {
	data, pin := s.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	return len(data)
}

// At returns the element at i. It panics if i is out of bounds.
func (s liveSlice[T, P]) At(i int) T {
	data, pin := s.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	return data[i]
}

// Read keeps a version stable through fn's return or panic. Use the view, not the originating handle, inside fn.
func (s liveSlice[T, P]) Read(fn func(SliceRead[T])) {
	data, pin := s.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	fn(SliceRead[T]{data})
}

// Copy returns an independently writable shallow copy, preserving nil.
func (s liveSlice[T, P]) Copy() []T {
	data, pin := s.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	return cloneSlice(data)
}

// Snapshot returns an independently backed shallow version that needs no Drop.
func (s liveSlice[T, P]) Snapshot() Slice[T] { return Slice[T]{s.Copy()} }

// Edit makes an independent writer. Its policy is selected by opts, not inherited from the source.
func (s ReadOnlySlice[T]) Edit(opts ...Option) SliceEditor[T] { return TakeSlice(s.Copy(), opts...) }

// Set replaces the element at i. It panics if i is out of bounds.
func (s SliceEditor[T]) Set(i int, value T) {
	valid := func(data []T) bool {
		_ = data[i]
		return true
	}
	s.h.modify(valid, func(data []T, private bool) []T {
		if private {
			data = cloneSlice(data)
		}
		data[i] = value
		return data
	})
}

// Append appends values. An empty append does not split a shared version.
func (s SliceEditor[T]) Append(values ...T) {
	changes := func(data []T) bool {
		if len(data)+len(values) < len(data) {
			panic("cow: slice length overflow")
		}
		return len(values) != 0
	}
	s.h.modify(changes, func(data []T, private bool) []T {
		if !private {
			return append(data, values...)
		}
		dst := make([]T, len(data)+len(values))
		copy(dst, data)
		copy(dst[len(data):], values)
		return dst
	})
}

// Truncate shortens the slice to n. It panics if n is outside [0, Len()].
func (s SliceEditor[T]) Truncate(n int) {
	changes := func(data []T) bool {
		_ = data[n:] // Check against length, not capacity.
		return n != len(data)
	}
	s.h.modify(changes, func(data []T, private bool) []T {
		if private {
			return cloneSlice(data[:n])
		}
		clear(data[n:])
		return data[:n]
	})
}

// Len returns the snapshot's length.
func (s Slice[T]) Len() int { return len(s.data) }

// At returns the element at i.
func (s Slice[T]) At(i int) T { return s.data[i] }

// Range yields index/element pairs in order, stopping when yield returns false.
func (s Slice[T]) Range(yield func(int, T) bool) { SliceRead[T]{s.data}.Range(yield) }

// Copy returns an independently writable shallow copy.
func (s Slice[T]) Copy() []T { return cloneSlice(s.data) }

// Edit returns an independent writer with the supplied options.
func (s Slice[T]) Edit(opts ...Option) SliceEditor[T] { return FromSlice(s.data, opts...) }

// Len returns the pinned slice's length.
func (s SliceRead[T]) Len() int { return len(s.scoped) }

// At returns the element at i.
func (s SliceRead[T]) At(i int) T { return s.scoped[i] }

// Range yields index/element pairs in order. Consume the iterator inside the Read callback.
func (s SliceRead[T]) Range(yield func(int, T) bool) {
	for i, value := range s.scoped {
		if !yield(i, value) {
			return
		}
	}
}

// Copy returns an independently writable shallow copy that can outlive the callback.
func (s SliceRead[T]) Copy() []T { return cloneSlice(s.scoped) }
