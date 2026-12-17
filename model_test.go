package cow_test

import (
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/johnsiilver/cow"
)

func TestSharingAgainstModel(t *testing.T) {
	type handle struct {
		s cow.SliceEditor[int]
		m cow.MapEditor[int, int]
		// In the model each version is just one integer; identity determines which holders see a write.
		want *int
	}
	type snapshot struct {
		s    cow.Slice[int]
		m    cow.Map[int, int]
		want int
	}
	for _, opt := range []cow.Option{{}, cow.WithMultiAccessCopy()} {
		rng := rand.New(rand.NewPCG(1234, 5678))
		live := []handle{{cow.TakeSlice([]int{0}, opt), cow.TakeMap(map[int]int{0: 0}, opt), new(int)}}
		var saved []snapshot
		for step := 1; step <= 1000; step++ {
			i := rng.IntN(len(live))
			h := &live[i]
			switch rng.IntN(5) {
			case 0:
				if len(live) < 16 {
					live = append(live, handle{h.s.Share(), h.m.Share(), h.want})
				}
			case 1:
				if len(live) > 1 {
					h.s.Drop()
					h.m.Drop()
					live = slices.Delete(live, i, i+1)
				}
			case 2:
				saved = append(saved, snapshot{h.s.Snapshot(), h.m.Snapshot(), *h.want})
			default:
				j := rng.IntN(len(live))
				pinned := i != j && rng.IntN(2) == 0
				write := func() { h.s.Set(0, step); h.m.Set(0, step) }
				if pinned {
					live[j].s.Read(func(cow.SliceRead[int]) {
						live[j].m.Read(func(cow.MapRead[int, int]) { write() })
					})
				} else {
					write()
				}
				if opt != cow.WithMultiAccessCopy() || (pinned && live[j].want == h.want) {
					h.want = new(int)
				}
				*h.want = step
			}
			for i, h := range live {
				if v, ok := h.m.Get(0); !ok || v != *h.want || h.s.At(0) != *h.want {
					t.Fatalf("option %v step %d holder %d: slice=%v map=%v want %d", opt, step, i, h.s.Copy(), h.m.Copy(), *h.want)
				}
			}
		}
		for _, h := range live {
			h.s.Drop()
			h.m.Drop()
		}
		for _, snap := range saved {
			if v, ok := snap.m.Get(0); !ok || v != snap.want || snap.s.At(0) != snap.want {
				t.Fatal("snapshot changed after later edits or drops")
			}
		}
	}
}

func TestConcurrentSharesAndSnapshots(t *testing.T) {
	for _, opt := range []cow.Option{{}, cow.WithMultiAccessCopy()} {
		root := cow.TakeMap(map[int]int{0: 0}, opt)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for worker := range 12 {
			owner := root.Share()
			wg.Go(func() {
				defer owner.Drop()
				<-start
				for n := range 100 {
					w := owner.Share()
					r := w.ShareReadOnly()
					w.Set(worker, n)
					frozen := w.Snapshot()
					before := frozen.Copy()
					r.Read(func(v cow.MapRead[int, int]) {
						seen := v.Copy()
						w.Delete(worker)
						if !maps.Equal(seen, maps.Collect(v.Range)) {
							t.Error("pinned version changed during iteration")
						}
					})
					r.Drop()
					w.Drop()
					if !maps.Equal(before, maps.Collect(frozen.Range)) {
						t.Error("snapshot changed after drop")
					}
				}
			})
		}
		root.Drop()
		close(start)
		wg.Wait()
	}
}
