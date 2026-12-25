package cg

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/martian-lang/martian/martian/syntax"
)

// TestPathName: a name a file system takes is kept, so no project's names
// change, and a longer one is shortened to one it takes, apart from every
// other name's.
func TestPathName(t *testing.T) {
	fits := strings.Repeat("a", 255)
	if got := PathName(fits); got != fits {
		t.Errorf("PathName of 255 bytes = %q, want it kept", got)
	}

	long := PathName(fits + "b")
	if len(long) != 255 || !strings.HasPrefix(long, "aaaa") {
		t.Errorf("PathName of 256 bytes = %q (%d bytes), want its start and a hash in 255", long, len(long))
	}

	if other := PathName(fits + "c"); other == long {
		t.Errorf("two names that differ past the limit are both %q", long)
	}
}

// TestPartnerDirFits: the dir of partner elements, named by two stages and an
// output, fits where each fqid is as long as Martian lets it be.
func TestPartnerDirFits(t *testing.T) {
	root, node := strings.Repeat("R", 222), strings.Repeat("N", 222)

	if got := PartnerDir(root, node, "xs", 0); len(got) > 255 {
		t.Errorf("PartnerDir is %d bytes, want at most 255", len(got))
	}

	if PartnerDir(root, node, "xs", 0) == PartnerDir(root, node, "ys", 0) {
		t.Error("the partner dirs of two outputs are one")
	}

	if got, want := PartnerDir("P.R", "P.N", "xs", 0), "P.R@P.N.xs"; got != want {
		t.Errorf("PartnerDir = %q, want %q", got, want)
	}
}

// TestIndexNamesFit: the names of the longest paths of indices a pipeline
// reaches fit: maxDepth map calls, each within the last, over arrays of a
// million elements, and a map key, of which a path has but one
// (TestRowsHoldOneKey). Martian's compiler doubles its time and memory at
// each such call, past a gigabyte at 22.
func TestIndexNamesFit(t *testing.T) {
	const (
		maxDepth = 25
		forks    = 1_000_000
	)

	key := MapKey(strings.Repeat("k", 300))
	arrays := slices.Repeat([]syntax.CollectionIndex{ArrayIndex(forks - 1)}, maxDepth)
	ords := slices.Repeat([]string{ordinal(forks-1, forks)}, maxDepth)

	for what, name := range map[string]string{
		"partner element":            tokens(append(slices.Clone(arrays), key)),
		"absent record under a key":  absentName(append([]syntax.CollectionIndex{key}, arrays[1:]...)),
		"fork element of a map call": elementName(ords, forks-1, forks, key),
		// A row-fed root's names hold a token per outer root (rowLevel), of
		// which one more can be a key's: Martian's compiler refuses a third
		// keyed call around a stage.
		"fork element by row": elementName(append([]string{IndexToken(key)}, slices.Repeat([]string{"999"}, maxDepth-1)...), 999, 1000, key),
	} {
		if len(name) > maxPathName {
			t.Errorf("%s: %d bytes, want at most %d: %s", what, len(name), maxPathName, name)
		}
	}
}

// TestRowsHoldOneKey: Martian's compiler refuses a map call over the map that
// a mapped row's struct holds, whose elements' names would hold a key of
// each, a hash of 64 bytes. Were it to take them, four would pass a file
// name's limit.
func TestRowsHoldOneKey(t *testing.T) {
	err := readSourceText(t, `struct ROW(map<int> m,)
stage MAKE(out map<ROW> rows, src py "stages/make",)
stage USE(in int x, src py "stages/use",)
pipeline INNER(in ROW row,)
{
    map call USE(x = split self.row.m,)
    return ()
}
pipeline TOP()
{
    call MAKE()
    map call INNER(row = split MAKE.rows,)
    return ()
}
call TOP()
`)
	if !errors.Is(err, errCompilerPanic) || !strings.Contains(err.Error(), "map<map> is not allowed") {
		t.Errorf("load = %v, want Martian's refusal of a map of maps", err)
	}
}
