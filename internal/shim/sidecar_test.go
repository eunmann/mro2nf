package shim_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types/typestest"
	"github.com/google/go-cmp/cmp"
)

// copyItem stages a bundle as an object store does, by a copy.
func copyItem(src, dst string) error { return shim.CopyTree(src, dst) }

// ranTask is a refTask whose job wrote as write does, its staged files
// settled after it.
func ranTask(t *testing.T, stage func(src, dst string) error, write func(r refTask)) (refTask, shim.Staged) {
	t.Helper()

	r := newRefTask(t, t.TempDir(), stage)

	staged, err := shim.NewStaged("in")
	if err != nil {
		t.Fatal(err)
	}

	if staged, err = staged.Watch("args"); err != nil {
		t.Fatal(err)
	}

	write(r)

	if err := staged.Settle(); err != nil {
		t.Fatal(err)
	}

	return r, staged
}

// writeOut writes the stage output path as the task's bundle outs/x and
// returns it read back with the references it holds.
func writeOut(t *testing.T, path string, staged shim.Staged) (string, []shim.Ref) {
	t.Helper()

	conf, err := shim.ConfineStage(".", "main", true, shim.Roots{})
	if err != nil {
		t.Fatal(err)
	}

	out := filepath.Join("outs", "x")

	refs, err := shim.WriteItem(out, map[string]any{"o": path}, typestest.Fields(t, "o path"), fileTable(t), shim.Opts{Confine: conf}, staged)
	if err != nil {
		t.Fatal(err)
	}

	return readStaged(t, out, "in")["o"], refs
}

func content(t *testing.T, path string) string {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

func overwrite(t *testing.T, path, body string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestFileBesideAnInputIsTheStagesOwn: a file or dir a stage writes beside
// a staged input and returns, as an index beside its BAM, is the stage's
// own output, with its own bytes and origin, not the input's, however the
// input was staged and whether the stage names it by its args' path or the
// real one. mrp moves it into outs/, as it lies in the pipestance.
func TestFileBesideAnInputIsTheStagesOwn(t *testing.T) {
	for how, stage := range map[string]func(src, dst string) error{"linked": os.Symlink, "copied": copyItem} {
		for spelled, resolve := range map[string]func(string) (string, error){
			"args path": func(p string) (string, error) { return p, nil },
			"real path": filepath.EvalSymlinks,
		} {
			t.Run(how+" "+spelled, func(t *testing.T) {
				var index, inDir string

				_, staged := ranTask(t, stage, func(r refTask) {
					input, err := resolve(r.file)
					if err != nil {
						t.Fatal(err)
					}

					index, inDir = input+".bai", filepath.Join(filepath.Dir(input), "tmp", "i.txt")

					overwrite(t, index, "INDEX")
					writeSelfNamed(t, inDir)
				})

				for path, want := range map[string]string{index: "INDEX", inDir: inDir} {
					got, refs := writeOut(t, path, staged)
					if len(refs) != 0 || content(t, got) != want {
						t.Errorf("%s reads %q with references %v, want its own bytes %q", path, content(t, got), refs, want)
					}

					o, ok, err := shim.ReadOrigin(got)
					if d := cmp.Diff(shim.Origin{Path: path}, o); d != "" || !ok || err != nil {
						t.Errorf("origin recorded %v, %v (-want +got):\n%s", ok, err, d)
					}

					if err := os.RemoveAll("outs"); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

// TestInputTheStageChanged: a stage that writes to its input, in place or
// by replacing it, and returns it hands on the changed file, as under mrp.
// Where the task holds a copy of the input, its producer's bundle does not
// have the change, so the output is the stage's own file; where it holds a
// link, the producer's bundle has it, and the output stays a reference. An
// input it left alone stays a reference too.
func TestInputTheStageChanged(t *testing.T) {
	replace := func(t *testing.T, path string) {
		t.Helper()
		overwrite(t, path+".tmp", "CHANGED")

		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}

	writes := map[string]func(t *testing.T, r refTask) (string, string){
		"written in place": func(t *testing.T, r refTask) (string, string) {
			t.Helper()
			overwrite(t, r.file, "CHANGED")

			return r.file, r.file
		},
		"replaced": func(t *testing.T, r refTask) (string, string) {
			t.Helper()
			replace(t, r.file)

			return r.file, r.file
		},
		"file in a dir": func(t *testing.T, r refTask) (string, string) {
			t.Helper()
			replace(t, r.inner)

			return filepath.Dir(r.inner), r.inner
		},
		"file added to a dir": func(t *testing.T, r refTask) (string, string) {
			t.Helper()

			added := filepath.Join(filepath.Dir(r.inner), "added.txt")
			overwrite(t, added, "CHANGED")

			return filepath.Dir(r.inner), added
		},
	}

	for name, write := range writes {
		for how, stage := range map[string]func(src, dst string) error{"linked": os.Symlink, "copied": copyItem} {
			t.Run(name+" "+how, func(t *testing.T) {
				var out, wrote string

				r, staged := ranTask(t, stage, func(r refTask) { out, wrote = write(t, r) })

				got, refs := writeOut(t, out, staged)
				if wantRefs := map[string]int{"linked": 1, "copied": 0}[how]; len(refs) != wantRefs {
					t.Errorf("references %v, want %d", refs, wantRefs)
				}

				rel, err := filepath.Rel(out, wrote)
				if err != nil {
					t.Fatal(err)
				}

				if c := content(t, filepath.Join(got, rel)); c != "CHANGED" {
					t.Errorf("the output reads %q, want what the stage wrote", c)
				}

				other := r.file
				if out == r.file {
					other = filepath.Dir(r.inner)
				}

				if err := os.RemoveAll("outs"); err != nil {
					t.Fatal(err)
				}

				if _, refs := writeOut(t, other, staged); len(refs) != 1 {
					t.Errorf("the untouched input %s is no reference", other)
				}
			})
		}
	}
}

// TestReplacedLinkIsTheStagesOwn: a stage that replaces the link its args
// name an entry file by, rather than write through it, returns its own
// file, which shares no origin with the entry file, so a reader of both
// does not take one for the other.
func TestReplacedLinkIsTheStagesOwn(t *testing.T) {
	host := writeSelfNamed(t, filepath.Join(t.TempDir(), "in.txt"))
	t.Chdir(t.TempDir())

	args := linkLeaves(t, "args", map[string]any{"f": host}, typestest.Fields(t, "f file"), shim.Roots{})
	arg, _ := args["f"].(string)

	if err := os.MkdirAll("main", 0o755); err != nil {
		t.Fatal(err)
	}

	staged, err := shim.Staged{}.Watch("args")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(arg); err != nil {
		t.Fatal(err)
	}

	overwrite(t, arg, "SORTED")

	if err := staged.Settle(); err != nil {
		t.Fatal(err)
	}

	got, _ := writeOut(t, arg, staged)

	o, _, err := shim.ReadOrigin(got)
	if err != nil {
		t.Fatal(err)
	}

	if d := cmp.Diff(shim.Origin{Path: arg}, o); d != "" {
		t.Errorf("origin (-want +got):\n%s", d)
	}

	if c := content(t, got); c != "SORTED" {
		t.Errorf("reads %q, want the stage's file", c)
	}
}
