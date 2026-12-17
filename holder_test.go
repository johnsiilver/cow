package cow

import (
	"runtime"
	"sync"
	"testing"
)

func TestSet(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		release     func(ReadOnlySlice[int])
		wantInPlace bool
	}{
		{name: "Success: a dropped sibling costs no copy", release: func(r ReadOnlySlice[int]) { r.Drop() }, wantInPlace: true},
		{name: "Success: a forgotten sibling costs one copy", release: func(ReadOnlySlice[int]) {}},
	}

	for _, test := range tests {
		w := FromSlice([]int{1, 2})
		original := &w.h.local[0]
		test.release(w.ShareReadOnly())

		w.Set(0, 3)
		first := &w.h.local[0]
		if inPlace := first == original; inPlace != test.wantInPlace {
			t.Errorf("TestSet(%s): first write: got in place == %t, want %t", test.name, inPlace, test.wantInPlace)
		}

		w.Set(1, 4)
		if &w.h.local[0] != first {
			t.Errorf("TestSet(%s): second write: got a copy, want in place", test.name)
		}
	}
}

// TestDrop races siblings' reads, copies and drops against a writer that reuses their storage as soon as it is alone.
func TestDrop(t *testing.T) {
	t.Parallel()

	w := FromSlice(make([]int, 64))
	inPlace, copied := 0, 0
	for i := 1; i <= 20000; i++ {
		reader, editor := w.ShareReadOnly(), w.Share()
		var wg sync.WaitGroup
		wg.Go(func() {
			defer reader.Drop()
			reader.Read(func(v SliceRead[int]) {
				for j, got := range v.Range {
					if got != i-1 {
						t.Errorf("TestDrop: round %d: reader got [%d] == %d, want %d", i, j, got, i-1)
						return
					}
				}
			})
		})
		wg.Go(func() {
			defer editor.Drop()
			editor.Set(0, -i)
			if first, second := editor.At(0), editor.At(1); first != -i || second != i-1 {
				t.Errorf("TestDrop: round %d: editor got [%d %d], want [%d %d]", i, first, second, -i, i-1)
			}
		})

		// Only the holder count may order the siblings' reads before our write here; waiting on wg would hide a race.
		for i%2 == 0 && w.h.v.holders.Load() != 1 {
			runtime.Gosched()
		}
		original := &w.h.v.data[0]
		for j := range 64 {
			w.Set(j, i)
		}
		if &w.h.local[0] == original {
			inPlace++
		} else {
			copied++
		}
		wg.Wait()
		if t.Failed() {
			return
		}
	}
	if inPlace == 0 || copied == 0 {
		t.Errorf("TestDrop: got %d writes in place and %d copied, want both above zero", inPlace, copied)
	}
}
