package cow_test

import (
	"errors"
	"io"
	"testing"

	"github.com/johnsiilver/cow"
)

type writerFunc func([]byte) (int, error)

func (fn writerFunc) Write(p []byte) (int, error) { return fn(p) }

func TestWriteBytesPassesBorrowedStorage(t *testing.T) {
	raw := make([]byte, 3, 32)
	copy(raw, "cat")
	n, err := cow.WriteBytes(writerFunc(func(p []byte) (int, error) {
		if &p[0] != &raw[0] || len(p) != cap(p) {
			t.Error("expected original byte storage with clipped capacity")
		}
		return len(p), nil
	}), cow.BorrowSlice(raw))
	if n != 3 || err != nil {
		t.Fatalf("WriteBytes = %d, %v", n, err)
	}
}

func TestWriteBytesPinsThroughWrite(t *testing.T) {
	a := cow.TakeSlice([]byte("cat"), cow.WithMultiAccessCopy())
	r := a.ShareReadOnly()
	started, resume := make(chan struct{}), make(chan struct{})
	type result struct {
		n   int
		err error
	}
	done := make(chan result)
	go func() {
		n, err := cow.WriteBytes(writerFunc(func(p []byte) (int, error) {
			close(started)
			<-resume
			if string(p) != "cat" {
				t.Errorf("bytes changed during Write: %q", p)
			}
			return len(p), nil
		}), r)
		done <- result{n, err}
	}()
	<-started
	a.Set(0, 'b')
	close(resume)
	if got := <-done; got != (result{3, nil}) || string(a.Copy()) != "bat" || string(r.Copy()) != "cat" {
		t.Fatalf("WriteBytes = %v, A=%q R=%q", got, a.Copy(), r.Copy())
	}
}

func TestWriteBytesCountsAndCleanup(t *testing.T) {
	fail := errors.New("destination failed")
	for _, tc := range []struct {
		name      string
		length, n int
		err       error
		want      int
		wantErr   error
		invalid   bool
	}{
		{name: "empty", n: 0},
		{name: "full", length: 3, n: 3, want: 3},
		{name: "short", length: 3, n: 1, want: 1, wantErr: io.ErrShortWrite},
		{name: "partial error", length: 3, n: 2, err: fail, want: 2, wantErr: fail},
		{name: "full with error", length: 3, n: 3, err: fail, want: 3, wantErr: fail},
		{name: "negative", length: 3, n: -1, invalid: true},
		{name: "negative with error", length: 3, n: -1, err: fail, wantErr: fail},
		{name: "oversized", length: 3, n: 4, invalid: true},
		{name: "oversized with error", length: 3, n: 4, err: fail, wantErr: fail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := cow.TakeSlice(make([]byte, tc.length), cow.WithMultiAccessCopy())
			b := a.Share()
			calls := 0
			n, err := cow.WriteBytes(writerFunc(func(p []byte) (int, error) {
				calls++
				if len(p) != tc.length {
					t.Errorf("got %d bytes, want %d", len(p), tc.length)
				}
				return tc.n, tc.err
			}), a)
			if calls != 1 || n != tc.want || (tc.invalid && err == nil) || (!tc.invalid && err != tc.wantErr) {
				t.Errorf("got %d, %v in %d calls", n, err, calls)
			}
			b.Append('!')
			if a.Len() != tc.length+1 {
				t.Error("WriteBytes left a live pin")
			}
		})
	}
}

func TestWriteBytesPanicPreservesEnclosingRead(t *testing.T) {
	a := cow.TakeSlice([]byte("a"), cow.WithMultiAccessCopy())
	b := a.Share()
	throw := writerFunc(func([]byte) (int, error) { panic("destination") })
	mustPanic(t, func() { cow.WriteBytes(throw, a) })
	b.Set(0, 'b')
	if a.At(0) != 'b' {
		t.Fatal("WriteBytes kept its own read pinned on panic")
	}
	a.Read(func(view cow.SliceRead[byte]) {
		mustPanic(t, func() { cow.WriteBytes(throw, view) })
		b.Set(0, 'c')
		if view.At(0) != 'b' {
			t.Fatal("WriteBytes released its caller's pin")
		}
	})
}
