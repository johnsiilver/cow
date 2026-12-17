//go:build cowtest

package cow

// A per-holder barrier for deterministic admission tests, never present in normal or benchmark builds.
type observer struct{ hook func(event) }

func (o observer) observe(e event) {
	if o.hook != nil {
		o.hook(e)
	}
}
