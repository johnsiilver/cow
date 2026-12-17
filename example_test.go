package cow_test

import (
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/johnsiilver/cow"
)

// Fork a release checklist without changing the version an existing reader sees.
func Example() {
	release := cow.TakeSlice([]string{"build", "test", "publish"})
	defer release.Drop()
	original := release.ShareReadOnly()
	defer original.Drop()
	dryRun := release.Share()
	defer dryRun.Drop()

	dryRun.Truncate(2)
	dryRun.Append("report")
	alias := release // Assignment is the same handle, not another share. Drop it only once.
	alias.Set(0, "compile")

	fmt.Println("original:", original.Copy())
	fmt.Println("release:", release.Copy())
	fmt.Println("dry run:", dryRun.Copy())
	// Output:
	// original: [build test publish]
	// release: [compile test publish]
	// dry run: [build test report]
}

// Use FromSlice if the caller will reuse its input, and Copy if a consumer needs writable native storage.
func ExampleFromSlice() {
	servers := []string{"primary", "backup"}
	active := cow.FromSlice(servers)
	defer active.Drop()

	servers[0] = "retired"
	exported := active.Copy()
	exported[0] = "candidate"
	fmt.Println("input:", servers[0])
	fmt.Println("editor:", active.At(0))
	fmt.Println("export:", exported[0])
	// Output:
	// input: retired
	// editor: primary
	// export: candidate
}

// TakeSlice takes ownership of the entire backing array, including spare capacity. Give each goroutine its own share.
func ExampleTakeSlice() {
	steps := make([]string, 1, 2)
	steps[0] = "build"
	release := cow.TakeSlice(steps) // Do not use steps or its subslices again.
	defer release.Drop()
	preview := release.Share()
	defer preview.Drop()

	done := make(chan struct{})
	go func() {
		defer close(done)
		preview.Append("preview")
	}()
	release.Append("publish")
	<-done // The worker is finished with preview; this goroutine can use it again.

	fmt.Println(release.Copy())
	fmt.Println(preview.Copy())
	// Output:
	// [build publish]
	// [build preview]
}

// BorrowSlice needs no Drop, but the input must stay unmodified and unrecycled while the view is in use.
func ExampleBorrowSlice() {
	input := []byte("hello\n")
	template := cow.BorrowSlice(input)
	message := template.Edit()
	message.Set(0, 'H')
	saved := message.Snapshot()
	message.Drop()

	// Both a borrowed slice and a durable snapshot can go straight to an io.Writer.
	for _, text := range []cow.Slice[byte]{template, saved} {
		if _, err := cow.WriteBytes(os.Stdout, text); err != nil {
			panic(err)
		}
	}
	// Output:
	// hello
	// Hello
}

// Consume a scoped iterator inside Read. A break stops iteration without copying the slice.
func ExampleSliceRead_Range() {
	s := cow.TakeSlice([]string{"red", "green", "blue"})
	defer s.Drop()
	s.Read(func(view cow.SliceRead[string]) {
		for i, color := range view.Range {
			fmt.Println(i, color)
			if color == "green" {
				break
			}
		}
	})
	// Output:
	// 0 red
	// 1 green
}

// Inspect a message without copying. If it needs saving, keep a native copy, not the scoped view or its iterator.
func ExampleSliceRead_Copy() {
	message := cow.TakeSlice([]byte("!retry"))
	var alert []byte
	message.Read(func(view cow.SliceRead[byte]) {
		if view.Len() > 0 && view.At(0) == '!' {
			alert = view.Copy()
		}
	})
	message.Set(0, '?')
	message.Drop()

	fmt.Printf("saved: %s\n", alert)
	// Output: saved: !retry
}

// A snapshot can outlive the editor. Its iterator needs neither a live handle nor a Read callback.
func ExampleFromMap() {
	input := map[string]int{"tea": 3, "coffee": 2}
	stock := cow.FromMap(input)
	input["tea"] = 10
	saved := stock.Snapshot()
	stock.Set("coffee", 0)
	stock.Drop()

	total := 0
	for _, count := range saved.Range {
		total += count
	}
	fmt.Println("input tea:", input["tea"])
	fmt.Println("saved total:", total)
	// Output:
	// input tea: 10
	// saved total: 5
}

// To start empty, pass a nil native map to TakeMap rather than using a zero MapEditor.
func ExampleTakeMap() {
	stock := cow.TakeMap[string, int](nil)
	defer stock.Drop()
	stock.Set("tea", 0) // The first insertion initializes the map.
	stock.Set("coffee", 2)
	stock.Delete("coffee")

	fmt.Println(stock.Get("tea"))    // A stored zero.
	fmt.Println(stock.Get("coffee")) // A missing entry.
	stock.Clear()
	fmt.Println("entries:", stock.Len())
	// Output:
	// 0 true
	// 0 false
	// entries: 0
}

// Borrow a map of fixed defaults, then edit an independent copy for one deployment.
func ExampleBorrowMap() {
	input := map[string]int{"web": 2, "worker": 1}
	defaults := cow.BorrowMap(input) // No caller may change input while defaults is in use.
	deployment := defaults.Edit()
	defer deployment.Drop()
	deployment.Set("worker", 4)

	for name, base := range defaults.Range {
		configured, _ := deployment.Get(name)
		fmt.Printf("%s: default=%d configured=%d\n", name, base, configured)
	}
	// Unordered output:
	// web: default=2 configured=2
	// worker: default=1 configured=4
}

// Share on a read-only handle gives another reader. Edit gives an independent writer with its own choice of policy.
func ExampleReadOnlyMap_Edit() {
	service := cow.TakeMap(map[string]int{"port": 80}, cow.WithMultiAccessCopy())
	defer service.Drop()
	published := service.ShareReadOnly()
	listener := published.Share()
	defer listener.Drop()
	local := published.Edit() // Defaults to copy-on-write, not the service's multi-access policy.
	defer local.Drop()
	published.Drop() // Neither listener nor local depends on this handle staying alive.

	service.Set("port", 443)
	local.Set("port", 8080)
	fmt.Println(listener.Get("port"))
	fmt.Println(local.Get("port"))
	// Output:
	// 443 true
	// 8080 true
}

// When a once-large map has been pruned, Copy may retain its large backing table. Reinsert live entries to compact it.
func ExampleMapRead_Range() {
	cache := cow.TakeMap(map[string]int{"keep": 42, "expired": 7})
	defer cache.Drop()
	cache.Delete("expired")

	var fresh map[string]int
	cache.Read(func(view cow.MapRead[string, int]) {
		fresh = make(map[string]int, view.Len())
		for key, value := range view.Range {
			fresh[key] = value
		}
	})
	compacted := cow.TakeMap(fresh)
	defer compacted.Drop()
	cache.Clear()
	fmt.Println(compacted.Get("keep"))
	// Output: 42 true
}

// Compare the same two writes under each policy: one while the reader is idle, one while its Read is active.
func ExampleWithMultiAccessCopy() {
	show := func(policy string, opts ...cow.Option) {
		config := cow.TakeMap(map[string]int{"port": 80}, opts...)
		defer config.Drop()
		reader := config.ShareReadOnly()
		defer reader.Drop()

		config.Set("port", 443)
		idle, _ := reader.Get("port")
		reader.Read(func(view cow.MapRead[string, int]) {
			config.Set("port", 8443) // Use a sibling handle; never re-enter reader from its callback.
			pinned, _ := view.Get("port")
			fmt.Printf("%s: idle=%d reading=%d\n", policy, idle, pinned)
		})
		seen, _ := reader.Get("port")
		current, _ := config.Get("port")
		fmt.Printf("after: reader=%d writer=%d\n", seen, current)
	}
	show("default")
	show("multi-access", cow.WithMultiAccessCopy())
	// Output:
	// default: idle=80 reading=80
	// after: reader=80 writer=8443
	// multi-access: idle=443 reading=443
	// after: reader=443 writer=8443
}

// Copies isolate slots, not the objects they point to. Clone the parts you intend to change before calling Set.
func Example_shallowCopy() {
	type release struct{ tags []string }
	builds := cow.TakeSlice([]*release{{tags: []string{"stable"}}})
	defer builds.Drop()
	saved := builds.Snapshot()

	builds.At(0).tags[0] = "hotfix" // This changes the shared object, bypassing copy-on-write.
	fmt.Println("snapshot after direct mutation:", saved.At(0).tags)

	next := *builds.At(0)
	next.tags = slices.Clone(next.tags)
	next.tags[0] = "preview"
	builds.Set(0, &next)
	fmt.Println("snapshot after replacement:", saved.At(0).tags)
	fmt.Println("editor:", builds.At(0).tags)
	// Output:
	// snapshot after direct mutation: [hotfix]
	// snapshot after replacement: [hotfix]
	// editor: [preview]
}

// WriteBytes lends the visible bytes to dst for one Write call. As with any io.Writer, dst must not modify or retain them.
func ExampleWriteBytes() {
	send := func(dst io.Writer) error {
		b := cow.TakeSlice([]byte("cat\n"))
		defer b.Drop()
		original := b.ShareReadOnly()
		defer original.Drop()
		b.Set(0, 'b')
		if _, err := cow.WriteBytes(dst, original); err != nil {
			return err
		}
		_, err := cow.WriteBytes(dst, b)
		return err
	}
	if err := send(os.Stdout); err != nil {
		panic(err)
	}
	// Output:
	// cat
	// bat
}

// Use a single Read when a frame's length prefix and its payload must come from the same version.
func ExampleWriteBytes_scoped() {
	writeFrame := func(dst io.Writer, body cow.SliceRead[byte]) error {
		if _, err := fmt.Fprintf(dst, "%d:", body.Len()); err != nil {
			return err
		}
		_, err := cow.WriteBytes(dst, body)
		return err
	}

	message := cow.TakeSlice([]byte("ready"))
	defer message.Drop()
	message.Read(func(body cow.SliceRead[byte]) {
		if err := writeFrame(os.Stdout, body); err != nil {
			panic(err)
		}
	})
	// Output: 5:ready
}
