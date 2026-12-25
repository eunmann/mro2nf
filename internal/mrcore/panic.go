package mrcore

import (
	"fmt"
	"runtime"
)

// guarded is the error of f, a run of core's fork expansion or resolution,
// or ErrPanic with what it panicked with. Core panics by design on a call
// graph its compiler accepts and it cannot run. A runtime error is a bug,
// not one of those checks, and keeps its trace.
func guarded(f func() error) error {
	var err error

	func() {
		defer func() {
			p := recover()
			if _, bug := p.(runtime.Error); bug {
				panic(p)
			}

			if p != nil {
				err = fmt.Errorf("%w: %v", ErrPanic, p)
			}
		}()

		err = f()
	}()

	return err
}
