//go:build !cowtest

package cow

type observer struct{}

func (observer) observe(event) {}
