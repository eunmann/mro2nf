package shim_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types/typestest"
	"github.com/google/go-cmp/cmp"
)

// TestOwnLeavesItsReceiver: Own adds a bundle's leaves to what it returns
// alone: the Staged it was called on, and another one made from that, name
// by reference only the files of the bundles they were given.
func TestOwnLeavesItsReceiver(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	files := map[string]any{}

	for _, name := range []string{"a", "b", "c"} {
		p := filepath.Join(dir, name+".txt")
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}

		files[name] = p

		if _, err := shim.WriteItem(name, map[string]any{"o": p}, typestest.Fields(t, "o file"), fileTable(t), shim.Opts{}, shim.Staged{}); err != nil {
			t.Fatal(err)
		}
	}

	own := func(s shim.Staged, bundle string) shim.Staged {
		t.Helper()

		s, err := s.Own(bundle)
		if err != nil {
			t.Fatal(err)
		}

		return s
	}

	a := own(shim.Staged{}, "a")
	ab := own(a, "b")
	ac := own(a, "c")
	abc := own(ab, "c")
	acb := own(ac, "b")

	got := map[string][]string{}

	for name, s := range map[string]shim.Staged{"a": a, "ab": ab, "ac": ac, "abc": abc, "acb": acb} {
		refs, err := shim.WriteItem("read_"+name, files, typestest.Fields(t, "a file", "b file", "c file"), fileTable(t), shim.Opts{}, s)
		if err != nil {
			t.Fatal(err)
		}

		for _, r := range refs {
			got[name] = append(got[name], r.Item)
		}
	}

	if d := cmp.Diff(map[string][]string{"a": {"a"}, "ab": {"a", "b"}, "ac": {"a", "c"}, "abc": {"a", "b", "c"}, "acb": {"a", "b", "c"}}, got); d != "" {
		t.Errorf("the bundles each names files of (-want +got):\n%s", d)
	}
}
