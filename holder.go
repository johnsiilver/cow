package cow

// This package uses the standard sync rather than gostdlib/base's: only Mutex is needed, which base aliases, and linking
// base grows a small program from 2 MB to 55 MB.
import (
	"sync"
	"sync/atomic"
)

// Option configures a new editor. Its zero value selects the default copy-on-shared-ownership policy.
type Option struct{ multi bool }

// WithMultiAccessCopy lets writes update idle siblings in place, detaching the writer only on conflicting access.
func WithMultiAccessCopy() Option { return Option{multi: true} }

// Distinct instantiations of the embedded access types prevent conversion between public handle permissions.
type writable struct{}
type readOnly struct{}

type ownership uint8

const (
	owned ownership = iota
	shared
	dropped
)

// Only the owner accesses the holder. A version, including its slice or map header, is shared between owners.
type holder[S any] struct {
	observer
	local S
	v     *version[S] // An owned holder can reuse its empty version record on the next Share.
	state ownership
	multi bool
}

// Under the default policy data is immutable while holders > 1, so only holders is used. A holder that loads 1 is alone:
// each former holder finished with data before its decrement, and only the survivor could register another. The gate and
// the fields it guards exist for WithMultiAccessCopy, whose writers change data that others still hold.
type version[S any] struct {
	holders atomic.Int64
	mu      sync.Mutex
	readers int
	writing bool
	done    chan struct{} // Broadcast on write completion; allocated only when someone actually waits.
	data    S
}

func newHolder[S any](s S, opts []Option) *holder[S] {
	h := &holder[S]{local: s}
	for _, opt := range opts {
		h.multi = h.multi || opt.multi
	}
	return h
}

func (h *holder[S]) exclusive() bool {
	if h == nil || h.state == dropped {
		panic("cow: zero or dropped handle")
	}
	return h.state == owned
}

func (h *holder[S]) share() *holder[S] {
	if h.exclusive() {
		if h.v == nil {
			h.v = new(version[S])
		}
		h.v.data, h.state = h.local, shared
		h.v.holders.Store(2)
		var zero S
		h.local = zero
	} else {
		h.v.holders.Add(1)
	}
	return &holder[S]{v: h.v, state: shared, multi: h.multi}
}

func (h *holder[S]) drop() {
	if !h.exclusive() {
		h.v.holders.Add(-1)
	}
	*h = holder[S]{state: dropped}
}

// lockStable returns with the gate held. A waiter remembers a conflicting writer even if the writer has since left.
func (v *version[S]) lockStable(h *holder[S]) (waited bool) {
	v.mu.Lock()
	for v.writing {
		waited = true
		if v.done == nil {
			v.done = make(chan struct{})
		}
		done := v.done
		v.mu.Unlock()
		h.observe(waiting)
		<-done
		v.mu.Lock()
	}
	return waited
}

// reclaim runs under the stable version's gate, if the policy has one. Every foreign waiter and copying writer is still a
// registered holder.
func (h *holder[S]) reclaim(v *version[S]) bool {
	if v.holders.Load() != 1 || v.readers != 0 {
		return false
	}
	h.local, h.state = v.data, owned
	var zero S
	v.data = zero
	v.holders.Store(0)
	return true
}

func (h *holder[S]) load() (S, *version[S]) {
	if h.exclusive() {
		return h.local, nil
	}
	v := h.v
	if !h.multi {
		if h.reclaim(v) {
			return h.local, nil
		}
		return v.data, nil
	}
	v.lockStable(h)
	if h.reclaim(v) {
		v.mu.Unlock()
		return h.local, nil
	}
	v.readers++
	v.mu.Unlock()
	h.observe(readPinned)
	return v.data, v
}

func (v *version[S]) unpin() {
	v.mu.Lock()
	v.readers--
	v.mu.Unlock()
}

type admission uint8

const (
	noChange admission = iota
	reclaimed
	inPlace
	detach
)

func (v *version[S]) admit(h *holder[S], changes func(S) bool) admission {
	waited := v.lockStable(h)
	defer v.mu.Unlock() // A precondition such as a map lookup can panic on a dynamically unhashable key.
	if !changes(v.data) {
		return noChange
	}
	if h.reclaim(v) {
		return reclaimed
	}
	if v.readers != 0 || waited {
		v.readers++
		return detach
	}
	v.writing = true
	return inPlace
}

func (v *version[S]) endWrite() {
	v.mu.Lock()
	v.writing = false
	if v.done != nil {
		close(v.done)
		v.done = nil
	}
	v.mu.Unlock()
}

// On shared storage changes must reject invalid inputs and no-ops before anyone can observe a write claim or copy pin.
// edit must also work on unchecked exclusive storage and leave its input untouched when private is true.
func (h *holder[S]) modify(changes func(S) bool, edit func(src S, private bool) S) {
	if h.exclusive() {
		h.local = edit(h.local, false)
		return
	}
	v := h.v
	if !h.multi {
		h.modifyImmutable(v, changes, edit)
		return
	}
	switch v.admit(h, changes) {
	case reclaimed:
		h.local = edit(h.local, false)
	case inPlace:
		defer v.endWrite()
		h.observe(writeClaimed)
		v.data = edit(v.data, false)
	case detach:
		h.editPrivate(v, edit)
	}
}

// modifyImmutable needs no cleanup on panic: until the edit succeeds, h stays registered on an untouched version.
func (h *holder[S]) modifyImmutable(v *version[S], changes func(S) bool, edit func(src S, private bool) S) {
	if !changes(v.data) {
		return
	}
	if h.reclaim(v) {
		h.local = edit(h.local, false)
		return
	}
	h.observe(copyPinned)
	h.local = edit(v.data, true)
	h.v, h.state = nil, owned
	v.holders.Add(-1) // Last, so no sibling can write in place while the copy is being read.
}

func (h *holder[S]) editPrivate(v *version[S], edit func(S, bool) S) {
	var candidate S
	commit := false
	defer func() {
		v.mu.Lock()
		if commit {
			h.local, h.v, h.state = candidate, nil, owned
			v.holders.Add(-1)
		}
		v.readers--
		v.mu.Unlock()
	}()
	h.observe(copyPinned)
	candidate = edit(v.data, true)
	commit = true
}

type event uint8

const (
	waiting event = iota
	readPinned
	writeClaimed
	copyPinned
)
