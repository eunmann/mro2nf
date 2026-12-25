package shim

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// scratchEnv is a stage task's work dir in a scratch dir, as Nextflow names
// one, beside another task's.
func scratchEnv(t *testing.T) (string, string) {
	t.Helper()

	root := t.TempDir()
	work, other := filepath.Join(root, "nxf.aaaaaaaaaa"), filepath.Join(root, "nxf.bbbbbbbbbb")
	mkdirs(t, filepath.Join(work, "main", "files"), filepath.Join(work, "in"))

	return work, other
}

// TestUnwrittenLeaves: a leaf that names nothing stays null where mrp nulls
// it and the task sees that no file is there, and fails where a strict
// confinement cannot see, or a scratch dir ended with the task that had it.
func TestUnwrittenLeaves(t *testing.T) {
	work, other := scratchEnv(t)
	host := t.TempDir()
	bundle := filepath.Join(work, "in", "u1", "out")
	passed := filepath.Join(other, "main", "files", "never.txt")

	mkdirs(t, bundle, filepath.Join(host, "given"))

	if err := writeUnwritten(bundle, []string{passed, passed}); err != nil {
		t.Fatal(err)
	}

	own := filepath.Join(work, "main", "files")
	symlink(t, filepath.Join(own, "away"), filepath.Join(host, "gone.txt"))
	symlink(t, filepath.Join(own, "near"), "none.txt")
	symlink(t, filepath.Join(own, "loop"), "loop")
	symlink(t, filepath.Join(work, "in", "given"), filepath.Join(host, "given"))
	symlink(t, filepath.Join(work, "in", "dangling"), filepath.Join(host, "never"))
	symlink(t, filepath.Join(own, "through"), filepath.Join(work, "in", "dangling"))

	staged, err := NewStaged(filepath.Join(work, "in", "u1"))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, path   string
		loose, tight error
	}{
		{"in its own dir", filepath.Join(own, "none.txt"), nil, nil},
		{"its own link to nothing in its dir", filepath.Join(own, "near"), nil, nil},
		{"a link to itself", filepath.Join(own, "loop"), nil, nil},
		{"a link it was given", filepath.Join(own, "through"), nil, nil},
		{"in a dir it was given", filepath.Join(host, "given", "none.txt"), nil, nil},
		{"under a root", "/data/ref/none.txt", nil, nil},
		{"one an input never wrote", passed, nil, nil},
		{"a host path", filepath.Join(host, "gone.txt"), nil, errUnseen},
		{"its own link to a host path", filepath.Join(own, "away"), nil, errUnseen},
		{"below a file", filepath.Join("/etc/hostname", "x"), nil, errUnseen},
		{"in another task's scratch", filepath.Join(other, "main", "files", "gone.txt"), errEnded, errEnded},
	} {
		for strict, want := range map[bool]error{false: tc.loose, true: tc.tight} {
			roots := NewRoots("/data/ref")

			conf, err := ConfineStage(work, "main", strict, roots)
			if err != nil {
				t.Fatal(err)
			}

			err = leafMarker{conf: conf.Given(staged), roots: roots}.unwritten(tc.path)
			if !errors.Is(err, want) {
				t.Errorf("%s (strict %t): %v, want %v", tc.name, strict, err, want)
			}
		}
	}
}

// TestUnwrittenIsPassedOn: a bundle lists its leaves that name nothing, so a
// task that stages it may return one of them as mrp's stages may.
func TestUnwrittenIsPassedOn(t *testing.T) {
	work, _ := scratchEnv(t)
	none := filepath.Join(work, "main", "files", "none.txt")

	conf, err := ConfineStage(work, "main", true, Roots{})
	if err != nil {
		t.Fatal(err)
	}

	bundle := filepath.Join(t.TempDir(), "outs", "out")
	if err := writeOut(t, bundle, conf, none); err != nil {
		t.Fatal(err)
	}

	for _, given := range []string{bundle, filepath.Dir(bundle)} {
		staged, err := NewStaged(given)
		if err != nil {
			t.Fatal(err)
		}

		if got, err := staged.unwritten(); err != nil || !cmp.Equal(got, []string{none}) {
			t.Errorf("staged as %s: unwritten %v (%v), want %s", given, got, err, none)
		}
	}
}
