package cow

import (
	"errors"
	"io"
)

// ByteSource is a byte-slice editor, read-only handle, snapshot, or scoped read view.
type ByteSource interface {
	writeTo(sliceWriter[byte]) (int, error)
}

type sliceWriter[T any] interface {
	Write([]T) (int, error)
}

var errInvalidWriteCount = errors.New("cow: invalid io.Writer count")

// WriteBytes passes the visible bytes directly to dst.Write exactly once, including for empty input. As required by
// io.Writer, dst must neither modify nor retain them. An invalid count is reported as zero with a non-nil error.
func WriteBytes(dst io.Writer, src ByteSource) (int, error) {
	return src.writeTo(dst)
}

func (s liveSlice[T, P]) writeTo(dst sliceWriter[T]) (int, error) {
	p, pin := s.h.load()
	if pin != nil {
		defer pin.unpin()
	}
	return writeSlice(dst, p)
}

func (s Slice[T]) writeTo(dst sliceWriter[T]) (int, error)     { return writeSlice(dst, s.data) }
func (s SliceRead[T]) writeTo(dst sliceWriter[T]) (int, error) { return writeSlice(dst, s.scoped) }

func writeSlice[T any](dst sliceWriter[T], p []T) (int, error) {
	n, err := dst.Write(p[:len(p):len(p)])
	if n < 0 || n > len(p) {
		if err == nil {
			err = errInvalidWriteCount
		}
		return 0, err
	}
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}
