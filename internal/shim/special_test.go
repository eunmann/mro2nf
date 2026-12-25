package shim_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types/typestest"
	"github.com/google/go-cmp/cmp"
	"golang.org/x/sys/unix"
)

// pipesDir makes dir with a file, a named pipe and a socket in it.
func pipesDir(t *testing.T, dir string) string {
	t.Helper()

	writeFileAt(t, filepath.Join(dir, "x.txt"), "x")

	for name, mode := range map[string]uint32{"pipe": unix.S_IFIFO, "sock": unix.S_IFSOCK} {
		if err := unix.Mknod(filepath.Join(dir, name), mode|0o600, 0); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// typesIn is the type of each entry of dir, and a file's content.
func typesIn(t *testing.T, dir string) map[string]string {
	t.Helper()

	out := map[string]string{}

	for _, name := range listDir(t, dir) {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}

		out[name] = info.Mode().Type().String()

		if info.Mode().IsRegular() {
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}

			out[name] = string(raw)
		}
	}

	return out
}

// TestReaderRestoresPipes: a named pipe and a socket in a dir output, the
// stage's own or one it made outside its work dir, reach the dir's reader as
// under mrp, from a shared work dir and from the copy an object store kept,
// though no task opens either, as a read of a pipe nobody writes to does not
// end.
func TestReaderRestoresPipes(t *testing.T) {
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "main"), 0o755); err != nil {
		t.Fatal(err)
	}

	for where, src := range map[string]string{
		"own":     pipesDir(t, filepath.Join(work, "main", "files", "d")),
		"outside": pipesDir(t, filepath.Join(t.TempDir(), "d")),
	} {
		t.Run(where, func(t *testing.T) {
			dir := t.TempDir()

			conf, err := shim.ConfineStage(work, "main", false, shim.Roots{})
			if err != nil {
				t.Fatal(err)
			}

			bundle := filepath.Join(dir, "bundle")
			if err := writeInTime(t, bundle, src, shim.Opts{Confine: conf}); err != nil {
				t.Fatal(err)
			}

			want := map[string]string{"x.txt": "x", "pipe": fs.ModeNamedPipe.String(), "sock": fs.ModeSocket.String()}

			for name, staged := range map[string]string{"object store copy": objectStoreCopy(t, bundle, filepath.Join(dir, "copy")), "shared work dir": bundle} {
				for range 2 {
					if err := mustStaged(t, staged).Restore(); err != nil {
						t.Fatalf("%s: restore: %v", name, err)
					}
				}

				d, _ := readPayload(t, staged)["d"].(string)
				if diff := cmp.Diff(want, typesIn(t, d)); diff != "" {
					t.Errorf("%s: the reader's d (-written +read):\n%s", name, diff)
				}
			}
		})
	}
}

// TestOnlyTheNullDeviceIsCopied: a dir output holding a link to the null
// device, by any name, holds an empty file for its reader. One that reaches
// another device, which no copy can hold, fails the write, naming the link.
func TestOnlyTheNullDeviceIsCopied(t *testing.T) {
	for target, fails := range map[string]bool{"/dev/null": false, "/dev/ptmx": true} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			tree := filepath.Join(dir, "d")
			symlinkAt(t, target, filepath.Join(tree, "none.txt"))

			bundle := filepath.Join(dir, "bundle")
			err := writeInTime(t, bundle, tree, shim.Opts{})

			if fails {
				if want := filepath.Join(tree, "none.txt"); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("a dir output reaching %s: %v, want an error naming %s", target, err, want)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			d, _ := readPayload(t, bundle)["d"].(string)
			if diff := cmp.Diff(map[string]string{"none.txt": ""}, typesIn(t, d)); diff != "" {
				t.Errorf("the reader's d (-want +got):\n%s", diff)
			}
		})
	}
}

// writeInTime writes the bundle of the dir output src, and fails t when the
// write, which must open nothing whose read does not end, does not end.
func writeInTime(t *testing.T, bundle, src string, opts shim.Opts) error {
	t.Helper()

	params, tbl, done := typestest.Fields(t, "d path"), fileTable(t), make(chan error, 1)

	go func() {
		_, err := shim.WriteItem(bundle, map[string]any{"d": src}, params, tbl, opts, shim.Staged{})
		done <- err
	}()

	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatalf("the write of %s reads a file that has no end", src)

		return nil
	}
}
