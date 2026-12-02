package scrapesnap

import "sync/atomic"

// Holder is an atomic pointer to the last published value. Load never blocks.
type Holder[T any] struct {
	p atomic.Pointer[T]
}

// Store publishes v.
func (h *Holder[T]) Store(v T) { h.p.Store(&v) }

// Load returns the last published value, or the zero value and false when
// nothing has been published yet. It never blocks.
func (h *Holder[T]) Load() (T, bool) {
	if p := h.p.Load(); p != nil {
		return *p, true
	}
	var zero T
	return zero, false
}
