//go:build !cowtest

package cow_test

import (
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/johnsiilver/cow"
)

func BenchmarkSliceAccess(b *testing.B) {
	raw := make([]int, 1024)
	for i := range raw {
		raw[i] = (i + 1) % len(raw)
	}
	b.Run("native/read", func(b *testing.B) {
		i := 0
		for b.Loop() {
			i = raw[i]
		}
	})
	b.Run("native/write", func(b *testing.B) {
		i := 0
		for b.Loop() {
			raw[0] = i
			i++
		}
	})
	raw[0] = 1
	var mu sync.RWMutex
	b.Run("locked/read", func(b *testing.B) {
		i := 0
		for b.Loop() {
			mu.RLock()
			i = raw[i]
			mu.RUnlock()
		}
	})
	b.Run("locked/write", func(b *testing.B) {
		i := 0
		for b.Loop() {
			mu.Lock()
			raw[0] = i
			mu.Unlock()
			i++
		}
	})
	raw[0] = 1
	for _, mode := range []string{"never-shared", "formerly-shared"} {
		w := cow.FromSlice(raw)
		if mode == "formerly-shared" {
			w.Share().Drop()
		}
		b.Run(mode+"/read", func(b *testing.B) {
			i := 0
			for b.Loop() {
				i = w.At(i)
			}
		})
		b.Run(mode+"/write", func(b *testing.B) {
			i := 0
			for b.Loop() {
				w.Set(0, i)
				i++
			}
		})
	}
}

func BenchmarkMapAccess(b *testing.B) {
	raw := map[int]int{0: 0}
	b.Run("native/read", func(b *testing.B) {
		i := 0
		for b.Loop() {
			i = raw[i]
		}
	})
	b.Run("native/write", func(b *testing.B) {
		i := 0
		for b.Loop() {
			raw[0] = i
			i++
		}
	})
	raw[0] = 0
	var mu sync.RWMutex
	b.Run("locked/read", func(b *testing.B) {
		i := 0
		for b.Loop() {
			mu.RLock()
			i = raw[i]
			mu.RUnlock()
		}
	})
	b.Run("locked/write", func(b *testing.B) {
		i := 0
		for b.Loop() {
			mu.Lock()
			raw[0] = i
			mu.Unlock()
			i++
		}
	})
	raw[0] = 0
	for _, mode := range []string{"never-shared", "formerly-shared"} {
		w := cow.FromMap(raw)
		if mode == "formerly-shared" {
			w.Share().Drop()
		}
		b.Run(mode+"/read", func(b *testing.B) {
			i := 0
			for b.Loop() {
				i, _ = w.Get(i)
			}
		})
		b.Run(mode+"/write", func(b *testing.B) {
			i := 0
			for b.Loop() {
				w.Set(0, i)
				i++
			}
		})
	}
}

func BenchmarkSharing(b *testing.B) {
	raw := make([]byte, 1024)
	b.Run("eager", func(b *testing.B) {
		var dst []byte
		for b.Loop() {
			dst = slices.Clone(raw)
			dst[0] = 1
		}
	})
	for _, workload := range []string{"default-idle", "multi-idle", "multi-reader", "split-then-100-private"} {
		opt := cow.Option{}
		if workload == "multi-idle" || workload == "multi-reader" {
			opt = cow.WithMultiAccessCopy()
		}
		root := cow.FromSlice(raw, opt)
		r := root.ShareReadOnly()
		b.Run(workload, func(b *testing.B) {
			run := func() {
				for b.Loop() {
					w := root.Share()
					w.Set(0, 1)
					if workload == "split-then-100-private" {
						for i := range 100 {
							w.Set(i, byte(i))
						}
					}
					w.Drop()
				}
			}
			if workload == "multi-reader" {
				r.Read(func(cow.SliceRead[byte]) { run() })
			} else {
				run()
			}
		})
		r.Drop()
		root.Drop()
	}
	for _, fanout := range []int{1, 16, 1024} {
		b.Run(fmt.Sprintf("share-drop/%d", fanout), func(b *testing.B) {
			root := cow.FromSlice(raw)
			others := make([]cow.ReadOnlySlice[byte], fanout-1)
			for i := range others {
				others[i] = root.ShareReadOnly()
			}
			for b.Loop() {
				root.Share().Drop()
			}
			for _, h := range others {
				h.Drop()
			}
		})
	}
}

func BenchmarkContended(b *testing.B) {
	for _, workload := range []string{"competing-writers", "point-read-and-write"} {
		b.Run(workload, func(b *testing.B) {
			root := cow.TakeSlice(make([]byte, 1024), cow.WithMultiAccessCopy())
			var mu sync.Mutex
			b.RunParallel(func(pb *testing.PB) {
				mu.Lock()
				owner := root.Share()
				mu.Unlock()
				defer owner.Drop()
				read := false
				for pb.Next() {
					if workload == "point-read-and-write" && read {
						owner.At(0)
					} else {
						w := owner.Share()
						w.Set(0, 1)
						w.Drop()
					}
					read = !read
				}
			})
		})
	}
}

func benchSliceVersions[T any](b *testing.B, src []T, value T) {
	root := cow.TakeSlice(src)
	b.Run("split-append", func(b *testing.B) {
		for b.Loop() {
			w := root.Share()
			w.Append(value)
			w.Drop()
		}
	})
	b.Run("snapshot", func(b *testing.B) {
		var keep [8]cow.Slice[T]
		i := 0
		for b.Loop() {
			keep[i%len(keep)] = root.Snapshot()
			i++
		}
	})
}

func benchMapVersions[K comparable, V any](b *testing.B, src map[K]V, newKey, oldKey K, value V) {
	_, hasOldKey := src[oldKey]
	b.Run("eager", func(b *testing.B) {
		for b.Loop() {
			m := maps.Clone(src)
			m[newKey] = value
			delete(m, oldKey)
		}
	})
	if hasOldKey {
		b.Run("eager-delete", func(b *testing.B) {
			for b.Loop() {
				delete(maps.Clone(src), oldKey)
			}
		})
	}
	root := cow.TakeMap(src)
	defer root.Drop()
	b.Run("split-insert-delete", func(b *testing.B) {
		for b.Loop() {
			w := root.Share()
			w.Set(newKey, value)
			w.Delete(oldKey)
			w.Drop()
		}
	})
	if hasOldKey {
		b.Run("split-delete", func(b *testing.B) {
			for b.Loop() {
				w := root.Share()
				w.Delete(oldKey)
				w.Drop()
			}
		})
	}
	b.Run("snapshot", func(b *testing.B) {
		var keep [8]cow.Map[K, V]
		i := 0
		for b.Loop() {
			keep[i%len(keep)] = root.Snapshot()
			i++
		}
	})
}

func BenchmarkVersions(b *testing.B) {
	for _, n := range []int{0, 1, 16, 1024, 65536} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			values := make([]int, n+1)
			ptrs := make([]*int, n, n+1)
			nums := make(map[int]int, n)
			strs := make(map[string]*int, n)
			for i := range n {
				values[i] = i
				ptrs[i] = &values[i]
				nums[i] = i
				strs[strconv.Itoa(i)] = ptrs[i]
			}
			b.Run("bytes", func(b *testing.B) { benchSliceVersions(b, make([]byte, n, n+1), byte(1)) })
			b.Run("ints", func(b *testing.B) { benchSliceVersions(b, slices.Clone(values[:n]), 1) })
			b.Run("pointers", func(b *testing.B) { benchSliceVersions(b, ptrs, &values[n]) })
			b.Run("int-map", func(b *testing.B) { benchMapVersions(b, nums, -1, 0, 1) })
			b.Run("string-map", func(b *testing.B) { benchMapVersions(b, strs, "new", "0", &values[n]) })
		})
	}
}

func BenchmarkSparseMapVersions(b *testing.B) {
	const peak, live = 65536, 1024
	src := make(map[int]int, peak)
	for i := range peak {
		src[i] = i
	}
	for i := range peak {
		if i%(peak/live) != 0 {
			delete(src, i)
		}
	}
	benchMapVersions(b, src, -1, 0, 1)
}

func BenchmarkParallelReads(b *testing.B) {
	const n = 1024
	values, entries := make([]int, n), make(map[int]int, n)
	for i := range n {
		values[i] = (i + 1) % n
		entries[i] = values[i]
	}
	run := func(pb *testing.PB, next func(int) int) {
		i := 0
		for pb.Next() {
			i = next(i)
		}
		runtime.KeepAlive(i)
	}
	compare := func(b *testing.B, native, snapshot func(int) int, share func() (next func(int) int, drop func())) {
		b.Run("rwmutex", func(b *testing.B) {
			var mu sync.RWMutex
			b.RunParallel(func(pb *testing.PB) {
				run(pb, func(i int) int {
					mu.RLock()
					n := native(i)
					mu.RUnlock()
					return n
				})
			})
		})
		b.Run("snapshot", func(b *testing.B) {
			b.RunParallel(func(pb *testing.PB) { run(pb, snapshot) })
		})
		b.Run("shared", func(b *testing.B) {
			var mu sync.Mutex
			b.RunParallel(func(pb *testing.PB) {
				mu.Lock()
				next, drop := share()
				mu.Unlock()
				defer drop()
				run(pb, next)
			})
		})
	}
	b.Run("slice", func(b *testing.B) {
		root := cow.FromSlice(values)
		defer root.Drop()
		compare(b, func(i int) int { return values[i] }, root.Snapshot().At, func() (func(int) int, func()) {
			r := root.ShareReadOnly()
			return r.At, r.Drop
		})
	})
	b.Run("map", func(b *testing.B) {
		root := cow.FromMap(entries)
		defer root.Drop()
		snap := root.Snapshot()
		native := func(i int) int { return entries[i] }
		snapshot := func(i int) int { v, _ := snap.Get(i); return v }
		compare(b, native, snapshot, func() (func(int) int, func()) {
			r := root.ShareReadOnly()
			return func(i int) int { v, _ := r.Get(i); return v }, r.Drop
		})
	})
}

type byteConsumer struct{ v byte }

func (c *byteConsumer) Write(p []byte) (int, error) {
	c.v ^= p[0]
	return len(p), nil
}

func BenchmarkWriteBytes(b *testing.B) {
	raw := make([]byte, 1024)
	dst := new(byteConsumer)
	b.Run("native", func(b *testing.B) {
		for b.Loop() {
			dst.Write(raw)
		}
	})
	w := cow.FromSlice(raw)
	b.Run("editor", func(b *testing.B) {
		for b.Loop() {
			cow.WriteBytes(dst, w)
		}
	})
	r := w.ShareReadOnly()
	b.Run("read-only", func(b *testing.B) {
		for b.Loop() {
			cow.WriteBytes(dst, r)
		}
	})
	s := w.Snapshot()
	b.Run("snapshot", func(b *testing.B) {
		for b.Loop() {
			cow.WriteBytes(dst, s)
		}
	})
	b.Run("scoped", func(b *testing.B) {
		r.Read(func(v cow.SliceRead[byte]) {
			for b.Loop() {
				cow.WriteBytes(dst, v)
			}
		})
	})
}
