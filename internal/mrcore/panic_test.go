package mrcore

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

// TestGuarded: a check core panics on is an error that says what failed; a
// runtime error, a bug, still panics.
func TestGuarded(t *testing.T) {
	if err := guarded(func() error { return ErrNoElement }); !errors.Is(err, ErrNoElement) {
		t.Errorf("no panic: %v, want %v", err, ErrNoElement)
	}

	if err := guarded(func() error { panic("no such call") }); !errors.Is(err, ErrPanic) || !strings.Contains(err.Error(), "no such call") {
		t.Errorf("a check's panic: %v, want %v", err, ErrPanic)
	}

	defer func() {
		if _, bug := recover().(runtime.Error); !bug {
			t.Error("a runtime error did not panic")
		}
	}()

	var none map[string]int

	err := guarded(func() error {
		none["a"] = 1

		return nil
	})
	t.Errorf("a runtime error returned %v", err)
}
