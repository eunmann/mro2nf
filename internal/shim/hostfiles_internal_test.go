package shim

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eunmann/mro2nf/internal/types"
	"github.com/eunmann/mro2nf/internal/types/typestest"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/syntax"
)

// leaveHost is e's confinement of a main phase that began at start, in a run
// whose tasks all see the host.
func (e confineEnv) leaveHost(t *testing.T, strict bool, start time.Time) *Confinement {
	t.Helper()

	conf, err := ConfineStage(e.work, "main", strict, Roots{})
	if err != nil {
		t.Fatal(err)
	}

	return conf.LeaveHostFiles(start)
}

// writeOut writes an output "out" holding value as the bundle dir.
func writeOut(t *testing.T, dir string, conf *Confinement, value string) error {
	t.Helper()

	_, err := WriteItem(dir, map[string]any{"out": value}, typestest.Fields(t, "out path"), types.NewTable(syntax.NewTypeLookup()), Opts{Confine: conf}, Staged{})

	return err
}

// written is what WriteItem stores of an output "out" holding value.
func written(t *testing.T, conf *Confinement, value string) (string, error) {
	t.Helper()

	bundle := t.TempDir()
	if err := writeOut(t, bundle, conf, value); err != nil {
		return "", err
	}

	raw, err := os.ReadFile(filepath.Join(bundle, bundleData))
	if err != nil {
		t.Fatal(err)
	}

	var stored map[string]string
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}

	return stored["out"], nil
}

// TestHostFilesStay: where every task sees the host, an output naming a host
// file or dir its job did not write is posted as that path, with no copy,
// through a link the job did not make too; one the job wrote, or reaches by
// a link it made, is copied, as its own and staged files are.
func TestHostFilesStay(t *testing.T) {
	e := newConfineEnv(t)
	own := filepath.Join(e.files, "own.txt")
	old := filepath.Join(filepath.Dir(e.host), "old_link")
	writeTestFile(t, own, "own")
	symlink(t, old, e.hostDir)

	// Each file above is older than a job that began after the slack.
	before, after := time.Now().Add(2*clockSlack), time.Now().Add(-time.Hour)

	for _, tc := range []struct {
		name, value string
		start       time.Time
		stays       bool
	}{
		{"file", e.host, before, true},
		{"dir", e.hostDir, before, true},
		{"through an older link", old, before, true},
		{"below an older link", filepath.Join(old, "x.txt"), before, true},
		{"written by the job", e.host, after, false},
		{"own file", own, before, false},
		{"staged file", e.stagedFile, before, false},
		{"staged file's own path", e.upstream, before, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := written(t, e.leaveHost(t, false, tc.start), tc.value)
			if err != nil {
				t.Fatal(err)
			}

			if stays := got == tc.value; stays != tc.stays {
				t.Errorf("posted as %q; stays its path: %t, want %t", got, stays, tc.stays)
			}
		})
	}
}

// TestHostFilesStayThroughOldLinksOnly: a link the job made to an older file
// may not outlive the job, so what it reaches is copied.
func TestHostFilesStayThroughOldLinksOnly(t *testing.T) {
	e := newConfineEnv(t)

	time.Sleep(20 * time.Millisecond)

	start := time.Now()

	time.Sleep(20 * time.Millisecond)

	fresh := filepath.Join(filepath.Dir(e.host), "fresh_link")
	symlink(t, fresh, e.hostDir)

	conf := e.leaveHost(t, false, start)
	conf.shared = start

	for value, stays := range map[string]bool{e.hostDir: true, fresh: false, filepath.Join(fresh, "x.txt"): false} {
		if got, err := conf.leaves(value); err != nil || got != stays {
			t.Errorf("%s stays its path: %t (%v), want %t", value, got, err, stays)
		}
	}
}

// TestHostDirChangedDeepInside: a host dir a job wrote deep inside of is
// copied, though its own change time is old, and one no job touched stays.
func TestHostDirChangedDeepInside(t *testing.T) {
	e := newConfineEnv(t)
	deep := filepath.Join(e.hostDir, "a", "b")
	mkdirs(t, deep)

	time.Sleep(20 * time.Millisecond)

	start := time.Now()

	conf := e.leaveHost(t, false, start)
	conf.shared = start

	if stays, err := conf.leaves(e.hostDir); err != nil || !stays {
		t.Errorf("an old host dir stays its path: %t (%v), want true", stays, err)
	}

	time.Sleep(20 * time.Millisecond)
	writeTestFile(t, filepath.Join(deep, "new.txt"), "new")

	conf = e.leaveHost(t, false, start)
	conf.shared = start

	if stays, err := conf.leaves(e.hostDir); err != nil || stays {
		t.Errorf("a host dir the job wrote in stays its path: %t (%v), want false", stays, err)
	}
}

// TestHostFilesStrictStillRefused: a strict confinement refuses a host file
// whatever the job did to it, and one of a run whose tasks share the host
// copies a file of the run's own work dir, which another task wrote.
func TestHostFilesStrictStillRefused(t *testing.T) {
	e := newConfineEnv(t)
	start := time.Now().Add(2 * clockSlack)

	for _, value := range []string{e.host, e.hostDir} {
		if got, err := written(t, e.leaveHost(t, true, start), value); !errors.Is(err, errOutsideWork) {
			t.Errorf("strict: %s posted as %q (%v), want %v", value, got, err, errOutsideWork)
		}
	}

	conf, err := ConfineStage(e.work, "main", false, Roots{except: []string{filepath.Dir(e.host)}})
	if err != nil {
		t.Fatal(err)
	}

	if got, err := conf.LeaveHostFiles(start).leaves(e.host); err != nil || got {
		t.Errorf("a file of the run's work dir stays its path: %t (%v)", got, err)
	}
}

// TestRootsWithHost: the roots of a run whose tasks all see the host hold
// every absolute path but those of the dirs they except.
func TestRootsWithHost(t *testing.T) {
	r := Roots{except: []string{"/run/work"}}.WithHost()

	for p, want := range map[string]bool{"/data/ref": true, "/run/work/ab/cd/f": false, "/run/work/../ref": true, "rel": false} {
		if got, err := r.Holds(p); err != nil || got != want {
			t.Errorf("Holds(%s) = %t (%v), want %t", p, got, err, want)
		}
	}
}

// TestParseInputRoots: a list of input roots holds absolute dirs alone, each
// cleaned, and never the whole file system.
func TestParseInputRoots(t *testing.T) {
	for list, want := range map[string][]Mount{"": nil, "/data": {"/data"}, "/data/ref/:/mnt//in": {"/data/ref", "/mnt/in"}} {
		if got, err := ParseInputRoots(list); err != nil || !cmp.Equal(got, want) {
			t.Errorf("ParseInputRoots(%q) = %v, %v; want %v", list, got, err, want)
		}
	}

	for _, list := range []string{"/", "/data:/", "/data/..", "data", "/data:", ":/data", "/data::/ref", "s3://b/ref"} {
		if got, err := ParseInputRoots(list); !errors.Is(err, errInputRoot) {
			t.Errorf("ParseInputRoots(%q) = %v, %v; want %v", list, got, err, errInputRoot)
		}
	}
}
