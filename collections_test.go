package cow_test

import (
	"iter"
	"maps"
	"math"
	"slices"
	"testing"

	"github.com/johnsiilver/cow"
)

func mustPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Error("expected panic")
		}
	}()
	fn()
}

func TestHandleLifetime(t *testing.T) {
	var zero cow.SliceEditor[int]
	var zeroRO cow.ReadOnlyMap[int, int]
	mustPanic(t, func() { zero.Append() })
	mustPanic(t, zeroRO.Drop)
	mustPanic(t, func() { zeroRO.Edit() })

	a := cow.TakeSlice([]int{7})
	b := a.Share()
	r := b.ShareReadOnly()
	rr := r.Share()
	snap := r.Snapshot()
	alias := r
	r.Drop()
	mustPanic(t, func() { alias.Copy() })
	mustPanic(t, alias.Drop)
	b.Set(0, 8)
	c := b.Share()
	b.Drop()
	a.Drop()
	if rr.At(0) != 7 || c.At(0) != 8 || snap.At(0) != 7 {
		t.Fatalf("wrong surviving versions: %v %v %v", rr.Copy(), c.Copy(), snap.Copy())
	}
	rr.Drop()
	c.Drop()
}

func TestSoleSurvivorCanShareAgain(t *testing.T) {
	for _, readFirst := range []bool{false, true} {
		for _, opt := range []cow.Option{{}, cow.WithMultiAccessCopy()} {
			a := cow.TakeSlice([]int{1}, opt)
			b := a.Share()
			a.Drop()
			if readFirst {
				b.At(0)
			} else {
				b.Set(0, 1)
			}
			r := b.ShareReadOnly()
			b.Set(0, 2)
			want := 1
			if opt == cow.WithMultiAccessCopy() {
				want = 2
			}
			if r.At(0) != want || b.At(0) != 2 {
				t.Fatalf("re-sharing a sole survivor lost its contents or policy: %v / %v", r.Copy(), b.Copy())
			}
			r.Drop()
			b.Drop()
		}
	}
}

func TestSliceOwnershipAndEdits(t *testing.T) {
	src := []int{1, 2, 3}
	a := cow.FromSlice(src)
	src[0] = 9
	original := a.ShareReadOnly()
	a.Truncate(1)
	a.Append(7, 8)
	if !slices.Equal(a.Copy(), []int{1, 7, 8}) || !slices.Equal(original.Copy(), []int{1, 2, 3}) {
		t.Fatalf("wrong contents after truncate/append: %v %v", a.Copy(), original.Copy())
	}
	raw := make([]int, 2, 8)
	b := cow.TakeSlice(raw, cow.WithMultiAccessCopy())
	r := b.ShareReadOnly()
	r.Read(func(cow.SliceRead[int]) {
		mustPanic(t, func() { b.Set(2, 1) })
		mustPanic(t, func() { b.Truncate(4) }) // Within capacity, but outside length.
		mustPanic(t, func() { b.Truncate(-1) })
		b.Truncate(2)
		b.Append()
	})
	b.Truncate(1)
	b.Append(4, 5)
	b.Append(make([]int, 10)...)
	if r.Len() != 13 || r.At(1) != 4 || r.At(2) != 5 {
		t.Fatalf("idle holder missed the shared header: %v", r.Copy())
	}
	r.Read(func(v cow.SliceRead[int]) {
		b.Append(6)
		if v.Len() != 13 || b.Len() != 14 {
			t.Error("append changed the pinned view")
		}
	})
}

func TestRemainingReaderKeepsIdleSiblingsOnSource(t *testing.T) {
	w := cow.TakeSlice([]int{1}, cow.WithMultiAccessCopy())
	first := w.ShareReadOnly()
	second := first.Share()
	idle := second.Share()
	first.Read(func(v cow.SliceRead[int]) {
		second.Read(func(other cow.SliceRead[int]) {
			if other.At(0) != 1 {
				t.Fatal("second reader started on the wrong version")
			}
		})
		w.Set(0, 2)
		if v.At(0) != 1 {
			t.Fatal("finishing one read released another holder's pin")
		}
	})
	if w.At(0) != 2 || second.At(0) != 1 || idle.At(0) != 1 {
		t.Fatal("a write during a read should move only the writer")
	}
}

func TestShallowValues(t *testing.T) {
	old, next := 1, 2
	m := cow.TakeMap(map[int]*int{1: &old})
	snap := m.Snapshot()
	m.Set(1, &next)
	p, _ := snap.Get(1)
	*p = 3
	if old != 3 || m.Copy()[1] != &next {
		t.Fatal("snapshot should isolate slots, not referents")
	}
	s := cow.BorrowSlice([]*int{p}).Edit()
	r := s.ShareReadOnly()
	s.Set(0, &next)
	if r.At(0) != p || s.At(0) != &next {
		t.Fatal("failed to isolate pointer-valued slice slots")
	}
}

func TestEditStartsFresh(t *testing.T) {
	src := map[string]int{"n": 1}
	root := cow.FromMap(src, cow.WithMultiAccessCopy())
	src["n"] = 99
	r := root.ShareReadOnly()
	for _, edit := range []func(...cow.Option) cow.MapEditor[string, int]{r.Edit, r.Snapshot().Edit, cow.BorrowMap(src).Edit} {
		for _, opt := range []cow.Option{{}, cow.WithMultiAccessCopy()} {
			w := edit(opt)
			before, _ := w.Get("n")
			s := w.ShareReadOnly()
			w.Set("n", 2)
			got, _ := s.Get("n")
			if (opt == (cow.Option{}) && got != before) || (opt != (cow.Option{}) && got != 2) {
				t.Errorf("idle sibling saw %d, original %d, option %v", got, before, opt)
			}
			s.Drop()
			w.Drop()
		}
	}
	w := r.Edit()
	s := w.Share()
	w.Set("n", 3)
	if got, _ := s.Get("n"); got != 1 || root.Copy()["n"] != 1 || src["n"] != 99 {
		t.Fatal("plain Edit inherited a policy or modified its input")
	}
}

func TestNilEmptyAndMapKeys(t *testing.T) {
	var s cow.Slice[int]
	a := s.Edit()
	a.Append()
	a.Truncate(0)
	if a.Copy() != nil {
		t.Error("no-op edits initialized a nil slice")
	}
	a.Append(1)
	a.Truncate(0)
	if a.Snapshot().Copy() == nil || cow.BorrowSlice([]int{}).Copy() == nil {
		t.Error("lost initialized-empty slice")
	}

	var m cow.Map[float64, int]
	w := m.Edit()
	w.Delete(0)
	w.Clear()
	if w.Copy() != nil {
		t.Error("no-op edits initialized a nil map")
	}
	w.Set(math.NaN(), 7)
	w.Set(0, 0)
	r := w.ShareReadOnly()
	w.Delete(0)
	if _, ok := w.Get(0); ok {
		t.Error("deleted key is present")
	}
	if v, ok := r.Get(0); !ok || v != 0 {
		t.Error("missing stored zero on old version")
	}
	w.Set(math.NaN(), 8)
	other := w.Share()
	w.Clear()
	if got := w.Copy(); got == nil || len(got) != 0 || other.Len() != 2 {
		t.Fatalf("clear lost nil state or mishandled NaNs: %v / %v", got, other.Copy())
	}
	var sum int
	for k, v := range other.Snapshot().Range {
		if !math.IsNaN(k) {
			t.Errorf("unexpected key %v", k)
		}
		sum += v
	}
	if sum != 15 {
		t.Errorf("NaN values lost during detach: sum=%d", sum)
	}
}

func TestMapDetachFromAndToEmpty(t *testing.T) {
	for _, src := range []map[int]int{nil, {}} {
		wasNil := src == nil
		original := cow.TakeMap(src)
		w := original.Share()
		w.Set(1, 2)
		if got := original.Copy(); (got == nil) != wasNil || len(got) != 0 {
			t.Fatalf("first insert changed source: %#v (originally nil: %t)", got, wasNil)
		}
		r := w.ShareReadOnly()
		w.Delete(1)
		if got := w.Copy(); got == nil || len(got) != 0 {
			t.Fatalf("deleting last key did not yield an initialized empty map: %#v", got)
		}
		if v, ok := r.Get(1); !ok || v != 2 {
			t.Fatalf("deleting last key changed sibling: %v", r.Copy())
		}
	}
}

func TestPanicAndNoOpPreserveMapOwnership(t *testing.T) {
	bad := any([]byte("unhashable"))
	for _, opt := range []cow.Option{{}, cow.WithMultiAccessCopy()} {
		a := cow.TakeMap[any, int](nil, opt)
		mustPanic(t, func() { a.Set(bad, 1) })
		if a.Copy() != nil {
			t.Fatal("failed first insertion initialized a private map")
		}
		b := a.Share()
		r := a.ShareReadOnly()
		fail := func() {
			mustPanic(t, func() { b.Get(bad) })
			mustPanic(t, func() { b.Delete(bad) })
			mustPanic(t, func() { b.Set(bad, 1) })
			b.Delete("missing")
			b.Clear()
			if b.Copy() != nil {
				t.Fatal("failed edit changed nil state")
			}
		}
		fail()
		r.Read(func(cow.MapRead[any, int]) { fail() })
		mustPanic(t, func() { r.Read(func(cow.MapRead[any, int]) { panic("callback") }) })
		b.Set("valid", 1)
		_, seen := a.Get("valid")
		if seen != (opt == cow.WithMultiAccessCopy()) || b.Copy()["valid"] != 1 {
			t.Fatalf("failed operations changed sharing or stranded a pin: %v / %v", a.Copy(), b.Copy())
		}
	}
}

func TestScopedExportsAndIteration(t *testing.T) {
	s := cow.TakeSlice([]int{2, 4, 6}, cow.WithMultiAccessCopy())
	r := s.ShareReadOnly()
	var saved []int
	r.Read(func(v cow.SliceRead[int]) {
		var seq iter.Seq2[int, int] = v.Range
		var got []int
		for i, x := range seq {
			got = append(got, i+x)
		}
		if !slices.Equal(got, []int{2, 5, 8}) {
			t.Errorf("unexpected iteration order: %v", got)
		}
		s.Set(0, 1)
		saved = v.Copy()
	})
	saved[0] = 9
	if s.At(0) != 1 || r.At(0) != 2 {
		t.Fatal("scoped slice export aliases a live version")
	}
	m := cow.TakeMap(map[int]int{1: 2, 3: 4})
	var savedMap map[int]int
	m.Read(func(v cow.MapRead[int, int]) {
		var seq iter.Seq2[int, int] = v.Range
		for range seq {
			break
		}
		savedMap = v.Copy()
	})
	clear(savedMap)
	if m.Len() != 2 {
		t.Fatal("scoped map export aliases the live map")
	}
}

func TestCopyCostMatchesOneNativeClone(t *testing.T) {
	s := cow.TakeSlice(make([]int, 128))
	r := s.ShareReadOnly()
	m := cow.TakeMap(map[int]int{1: 2})
	mr := m.ShareReadOnly()
	check := func(name string, copy, baseline func()) {
		t.Helper()
		if got, want := testing.AllocsPerRun(20, copy), testing.AllocsPerRun(20, baseline); got != want {
			t.Errorf("%s allocs=%g, single clone=%g", name, got, want)
		}
	}
	sraw := s.Copy()
	var ssink []int
	sbase := func() { ssink = slices.Clone(sraw) }
	for _, copy := range []func() []int{s.Copy, r.Copy, s.Snapshot().Copy} {
		check("slice", func() { ssink = copy() }, sbase)
	}
	r.Read(func(v cow.SliceRead[int]) { check("scoped slice", func() { ssink = v.Copy() }, sbase) })
	mraw := m.Copy()
	var msink map[int]int
	mbase := func() { msink = maps.Clone(mraw) }
	for _, copy := range []func() map[int]int{m.Copy, mr.Copy, m.Snapshot().Copy} {
		check("map", func() { msink = copy() }, mbase)
	}
	mr.Read(func(v cow.MapRead[int, int]) { check("scoped map", func() { msink = v.Copy() }, mbase) })
	if len(ssink) != 128 || len(msink) != 1 {
		t.Fatal("incomplete export")
	}
}
