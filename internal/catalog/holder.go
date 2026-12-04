package catalog

import "sync/atomic"

// Holder publishes the active catalog. Readers take one snapshot with
// Current() and use it for a whole request or task, so a concurrent Swap
// (remote catalog refresh) never mixes two catalog versions in one operation.
// Swapped-out catalogs stay valid: their directories are kept on disk.
type Holder struct {
	current atomic.Pointer[Catalog]
}

// NewHolder returns a holder serving c (an empty catalog when c is nil).
func NewHolder(c *Catalog) *Holder {
	if c == nil {
		c = Empty()
	}
	h := &Holder{}
	h.current.Store(c)
	return h
}

// Current returns the active catalog. It never returns nil.
func (h *Holder) Current() *Catalog {
	if h == nil {
		return Empty()
	}
	if c := h.current.Load(); c != nil {
		return c
	}
	return Empty()
}

// Swap installs next and returns the previous catalog.
func (h *Holder) Swap(next *Catalog) *Catalog {
	if next == nil {
		next = Empty()
	}
	return h.current.Swap(next)
}
