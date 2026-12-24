package shim_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types/typestest"
	"github.com/google/go-cmp/cmp"
)

// TestReaderRestoresOddLinks: a link in a dir output that a copy of the dir
// cannot hold reaches the dir's reader as the stage wrote it, from the
// producer's bundle and from an object store's copy of it: one to itself,
// one through a file, one to a dir that holds it, and one in a dir the stage
// made read-only. A reader's own write of the dir keeps them.
func TestReaderRestoresOddLinks(t *testing.T) {
	dir := t.TempDir()
	tree := filepath.Join(dir, "work", "d")
	writeFileAt(t, filepath.Join(tree, "x.txt"), "x")
	writeFileAt(t, filepath.Join(tree, "sub", "y.txt"), "y")
	symlinkAt(t, "self", filepath.Join(tree, "self"))
	symlinkAt(t, "x.txt/z", filepath.Join(tree, "thru"))
	symlinkAt(t, ".", filepath.Join(tree, "latest"))
	symlinkAt(t, "../../d", filepath.Join(tree, "sub", "top"))
	symlinkAt(t, "/nonexistent", filepath.Join(tree, "ro", "gone"))

	ro := filepath.Join(tree, "ro")
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })

	want := map[string]string{
		"x.txt": "x", "sub/": "", "sub/y.txt": "y", "self": "-> self", "thru": "-> x.txt/z",
		"latest": "-> .", "sub/top": "-> ../../d", "ro/": "", "ro/gone": "-> /nonexistent",
	}
	params := typestest.Fields(t, "d path")

	bundle := filepath.Join(dir, "bundle")
	writeBundle(t, bundle, map[string]any{"d": tree}, params, shim.Opts{})

	if links := linksBelow(t, bundle); len(links) != 0 {
		t.Errorf("the bundle holds links %v, which its upload would refuse", links)
	}

	for name, staged := range map[string]string{"object store copy": objectStoreCopy(t, bundle, filepath.Join(dir, "copy")), "shared work dir": bundle} {
		if err := mustStaged(t, staged).Restore(); err != nil {
			t.Fatalf("%s: restore: %v", name, err)
		}

		read, _ := readPayload(t, staged)["d"].(string)
		if d := cmp.Diff(want, pathsOf(t, read)); d != "" {
			t.Errorf("%s: the reader's dir (-written +read):\n%s", name, d)
		}

		again := filepath.Join(dir, "again "+name)
		writeBundle(t, again, map[string]any{"d": read}, params, shim.Opts{})

		if err := mustStaged(t, again).Restore(); err != nil {
			t.Fatalf("%s: restore the reader's own: %v", name, err)
		}

		read, _ = readPayload(t, again)["d"].(string)
		if d := cmp.Diff(want, pathsOf(t, read)); d != "" {
			t.Errorf("%s: the dir the reader wrote on (-written +read):\n%s", name, d)
		}
	}
}

// TestCycleACopyWouldRedirectFails: a link to a dir that holds it, whose
// target text would reach another dir from the copy, such as an absolute
// path in its writer's task, fails the write rather than hand the reader a
// link to somewhere else.
func TestCycleACopyWouldRedirectFails(t *testing.T) {
	dir := t.TempDir()
	tree := filepath.Join(dir, "work", "d")
	symlinkAt(t, tree, filepath.Join(tree, "latest"))

	_, err := shim.WriteItem(filepath.Join(dir, "bundle"), map[string]any{"d": tree}, typestest.Fields(t, "d path"), fileTable(t), shim.Opts{}, shim.Staged{})
	if err == nil {
		t.Error("wrote a dir holding an absolute link to itself, want an error")
	}
}

// TestBundleOfItsOwnDirFails: an output naming the dir its bundle is written
// to, or one that holds it, has no end to copy, so the write fails.
func TestBundleOfItsOwnDirFails(t *testing.T) {
	for _, above := range []bool{false, true} {
		dir := t.TempDir()
		bundle := filepath.Join(dir, "outs")
		writeFileAt(t, filepath.Join(bundle, "x.txt"), "x")

		leaf := bundle
		if above {
			leaf = dir
		}

		if _, err := shim.WriteItem(bundle, map[string]any{"d": leaf}, typestest.Fields(t, "d path"), fileTable(t), shim.Opts{}, shim.Staged{}); err == nil {
			t.Errorf("wrote a bundle in %s holding %s, want an error; its record is %q", bundle, leaf, readPayload(t, bundle))
		}
	}
}

// TestOutputLinkThroughAFileNamesNothing: an output that is a link to
// itself or through a file, or a path through a file, names no file, so it
// stays the path it is, as one that reaches nothing does.
func TestOutputLinkThroughAFileNamesNothing(t *testing.T) {
	dir := t.TempDir()
	file := writeFileAt(t, filepath.Join(dir, "x.txt"), "x")
	self, thru := filepath.Join(dir, "self"), filepath.Join(dir, "thru")
	symlinkAt(t, "self", self)
	symlinkAt(t, "x.txt/z", thru)

	for _, p := range []string{self, thru, filepath.Join(file, "z")} {
		bundle := t.TempDir()
		writeBundle(t, bundle, map[string]any{"d": p}, typestest.Fields(t, "d path"), shim.Opts{})

		if got := readPayload(t, bundle)["d"]; got != p {
			t.Errorf("%s reads %v, want itself", p, got)
		}
	}
}
