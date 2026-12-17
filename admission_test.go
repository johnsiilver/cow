//go:build cowtest

package cow

import (
	"maps"
	"math"
	"testing"
	"testing/synctest"
)

type barrier struct {
	reached chan struct{}
	release chan struct{}
	copies  int
}

func pauseAt[S any](h *holder[S], at event) *barrier {
	b := &barrier{reached: make(chan struct{}), release: make(chan struct{})}
	paused := false
	h.hook = func(e event) {
		if e == copyPinned {
			b.copies++
		}
		if e == at && !paused {
			paused = true
			close(b.reached)
			<-b.release
		}
	}
	return b
}

func TestPointReadAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := TakeMap(map[int]int{0: 1}, WithMultiAccessCopy())
		b := a.Share()
		pin := pauseAt(a.h, readPinned)
		copies := 0
		b.h.hook = func(e event) {
			if e == copyPinned {
				copies++
			}
		}
		read := make(chan int)
		go func() { v, _ := a.Get(0); read <- v }()
		<-pin.reached
		b.Set(0, 2)
		b.Set(0, 3)
		close(pin.release)
		if v := <-read; v != 1 || copies != 1 || b.Copy()[0] != 3 || a.Copy()[0] != 1 {
			t.Fatalf("read=%d splits=%d A=%v B=%v", v, copies, a.Copy(), b.Copy())
		}
	})
}

func TestReadAfterInPlaceAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := TakeMap(map[int]int{0: 1}, WithMultiAccessCopy())
		b := a.ShareReadOnly()
		write, read := pauseAt(a.h, writeClaimed), pauseAt(b.h, waiting)
		go a.Set(0, 2)
		<-write.reached
		result := make(chan int)
		go func() { v, _ := b.Get(0); result <- v }()
		<-read.reached
		close(read.release)
		synctest.Wait()
		close(write.release)
		if got := <-result; got != 2 || write.copies != 0 {
			t.Fatalf("read %d after write, splits=%d", got, write.copies)
		}
	})
}

func TestWaitingWriterRechecksOwnership(t *testing.T) {
	for _, name := range []string{"still-shared", "now-sole"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := TakeMap(map[string]int{}, WithMultiAccessCopy())
				b := a.Share()
				first, second := pauseAt(a.h, writeClaimed), pauseAt(b.h, waiting)
				doneA, doneB := make(chan struct{}), make(chan struct{})
				go func() { a.Set("a", 1); close(doneA) }()
				<-first.reached
				go func() { b.Set("b", 2); close(doneB) }()
				<-second.reached
				close(first.release)
				<-doneA
				wantCopies := 1
				if name == "now-sole" {
					a.Drop()
					wantCopies = 0
				}
				close(second.release)
				<-doneB
				if second.copies != wantCopies || !maps.Equal(b.Copy(), map[string]int{"a": 1, "b": 2}) {
					t.Fatalf("B=%v, splits=%d want %d", b.Copy(), second.copies, wantCopies)
				}
				if wantCopies == 1 && !maps.Equal(a.Copy(), map[string]int{"a": 1}) {
					t.Fatalf("B's edit was published to A: %v", a.Copy())
				}
			})
		})
	}
}

func TestPrivateWriterPinsSourceUntilCommit(t *testing.T) {
	for _, multi := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			a := TakeMap(map[string]int{"original": 1}, Option{multi: multi})
			b := a.Share()
			copyB := pauseAt(b.h, copyPinned)
			copiesA := 0
			a.h.hook = func(e event) {
				if e == copyPinned {
					copiesA++
				}
			}
			done := make(chan struct{})
			start := func() {
				go func() { b.Set("b", 2); close(done) }()
				<-copyB.reached
			}
			if multi {
				a.Read(func(MapRead[string, int]) { start() })
			} else {
				start()
			}
			// Only B's copy pin and registration still protect the original here.
			a.Set("a", 3)
			close(copyB.release)
			<-done
			if copiesA != 1 || copyB.copies != 1 ||
				!maps.Equal(a.Copy(), map[string]int{"original": 1, "a": 3}) ||
				!maps.Equal(b.Copy(), map[string]int{"original": 1, "b": 2}) {
				t.Fatalf("multi=%t: splits A=%d B=%d, A=%v B=%v", multi, copiesA, copyB.copies, a.Copy(), b.Copy())
			}
		})
	}
}

func TestDropDoesNotCopyStorage(t *testing.T) {
	for _, multi := range []bool{false, true} {
		a := TakeSlice([]int{1}, Option{multi: multi})
		addr := &a.h.local[0]
		b := a.Share()
		c := b.ShareReadOnly()
		d := c.Share()
		a.Drop()
		c.Drop()
		d.Drop()
		b.h.hook = func(e event) {
			if e == copyPinned {
				t.Error("sole survivor started a private copy")
			}
		}
		b.Set(0, 2)
		b.Read(func(v SliceRead[int]) {
			if &v.scoped[0] != addr || v.At(0) != 2 {
				t.Error("share/drop did not preserve the survivor's storage")
			}
		})
		b.Drop()
	}
}

func checkRejectedWrite[S any](t *testing.T, a, b *holder[S], invalid, valid func(), visible func() bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		admitted := false
		a.hook = func(e event) {
			if e == writeClaimed || e == copyPinned {
				admitted = true
				<-release
			}
		}
		copies := 0
		b.hook = func(e event) {
			if e == copyPinned {
				copies++
			}
		}
		thrown := make(chan any, 1)
		go func() {
			defer func() { thrown <- recover() }()
			invalid()
		}()
		synctest.Wait() // The invalid operation has either panicked or stopped at an erroneous admission.
		done := make(chan struct{})
		go func() { valid(); close(done) }()
		synctest.Wait()
		close(release)
		p := <-thrown
		<-done
		if seen := visible(); p == nil || admitted || copies != 0 || !seen {
			t.Errorf("panic=%v, invalid write admitted=%t, sibling copies=%d, sibling edit visible=%t", p, admitted, copies, seen)
		}
	})
}

func TestRejectedWriteDoesNotCauseConflict(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(SliceEditor[int])
	}{
		{"set", func(s SliceEditor[int]) { s.Set(1, 0) }},
		{"negative truncate", func(s SliceEditor[int]) { s.Truncate(-1) }},
		{"truncate into spare capacity", func(s SliceEditor[int]) { s.Truncate(2) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := TakeSlice(make([]int, 1, 2), WithMultiAccessCopy())
			b := a.Share()
			checkRejectedWrite(t, a.h, b.h, func() { tc.edit(a) }, func() { b.Set(0, 7) }, func() bool { return a.At(0) == 7 })
		})
	}
	t.Run("append length overflow", func(t *testing.T) {
		a := TakeSlice(make([]struct{}, math.MaxInt), WithMultiAccessCopy())
		b := a.Share()
		checkRejectedWrite(t, a.h, b.h, func() { a.Append(struct{}{}) }, func() { b.Truncate(0) }, func() bool { return a.Len() == 0 })
	})
	t.Run("unhashable map key", func(t *testing.T) {
		a := TakeMap[any, int](nil, WithMultiAccessCopy())
		b := a.Share()
		checkRejectedWrite(t, a.h, b.h, func() { a.Set([]byte{}, 1) }, func() { b.Set("ok", 7) }, func() bool {
			value, ok := a.Get("ok")
			return ok && value == 7
		})
	})
}

func TestPanickingWriterWakesWaitingReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := TakeMap[string, int](nil, WithMultiAccessCopy())
		b := a.Share()
		write, read := pauseAt(a.h, writeClaimed), pauseAt(b.h, waiting)
		thrown := make(chan any)
		go func() {
			defer func() { thrown <- recover() }()
			a.h.modify(func(map[string]int) bool { return true }, func(map[string]int, bool) map[string]int {
				panic("after admission")
			})
		}()
		<-write.reached
		result := make(chan map[string]int)
		go func() { result <- b.Copy() }()
		<-read.reached
		close(read.release)
		synctest.Wait()
		close(write.release)
		if <-thrown != "after admission" || <-result != nil {
			t.Fatal("an admitted edit that panics must wake the reader without changing its nil map")
		}
		b.Set("valid", 1)
		if a.Copy()["valid"] != 1 {
			t.Fatal("writer failed to release its claim or lost its registration")
		}
	})
}
