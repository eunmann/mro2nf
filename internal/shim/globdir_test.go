package shim_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types/typestest"
)

// TestStagedLeavesInAPathWithGlobCharacters: a task whose work dir's path
// holds a character a glob reads finds the leaves it staged and those of
// the bundles it wrote, as under any other path.
func TestStagedLeavesInAPathWithGlobCharacters(t *testing.T) {
	for _, name := range []string{"run[1]", "run[", "a*b?", "{x,y}", `back\slash`} {
		t.Run(name, func(t *testing.T) {
			r := newRefTask(t, filepath.Join(t.TempDir(), name), os.Symlink)

			staged, err := shim.NewStaged("in")
			if err != nil {
				t.Fatal(err)
			}

			got, refs := writeOut(t, r.file, staged)
			if len(refs) != 1 || content(t, got) != r.own {
				t.Errorf("the staged leaf reads %q with references %v, want the producer's file by one reference", content(t, got), refs)
			}

			ownRefs := mustOwn(t, r, filepath.Join(r.dir, "own"))
			if len(ownRefs) != 1 {
				t.Errorf("a second bundle of the task's own file holds references %v, want one to the first", ownRefs)
			}
		})
	}
}

// mustOwn writes the task's own file into a bundle in dir and then into
// another, which may name it by reference to the first, and returns the
// second's references.
func mustOwn(t *testing.T, r refTask, dir string) []shim.Ref {
	t.Helper()

	write := func(at string, staged shim.Staged) []shim.Ref {
		conf, err := shim.ConfineStage(r.dir, "main", true, shim.Roots{})
		if err != nil {
			t.Fatal(err)
		}

		refs, err := shim.WriteItem(at, map[string]any{"o": r.ownLeaf}, typestest.Fields(t, "o path"), fileTable(t), shim.Opts{Confine: conf}, staged)
		if err != nil {
			t.Fatal(err)
		}

		return refs
	}

	write(filepath.Join(dir, "first"), shim.Staged{})

	staged, err := shim.Staged{}.Own(filepath.Join(dir, "first"))
	if err != nil {
		t.Fatal(err)
	}

	return write(filepath.Join(r.dir, "second"), staged)
}
