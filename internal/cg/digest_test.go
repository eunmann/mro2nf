package cg

import (
	"maps"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// digestMRO passes SRC's struct through a stage that reads all of it, one
// that reads a narrower struct, one that reads its nested member and one
// that reads no struct, with inner the members of the nested struct, made
// those of the struct, and file SRC's file output.
func digestMRO(made, inner, file string) string {
	return `filetype txt;
struct Inner(` + inner + `)
struct Made(int a, Inner i, ` + made + `)
struct Narrow(int a,)
stage SRC(out Made m, out int n, ` + file + ` src py "stages/src",)
stage ALL(in Made[] m, out int n, src py "stages/all",)
stage NARROW(in Narrow m, out int n, src py "stages/narrow",)
stage INNER(in Inner i, out int n, src py "stages/inner",)
stage PLAIN(in int n, out int n, src py "stages/plain",)
pipeline P(out int n,)
{
    call SRC()
    call ALL(m = [SRC.m],)
    call NARROW(m = SRC.m,)
    call INNER(i = SRC.m.i,)
    call PLAIN(n = SRC.n,)
    return (n = PLAIN.n,)
}
call P()
`
}

// TestPlanDigestKeysOnTypeDefinitions: a node's digest changes with the
// members of every struct its types name, at any depth and in a collection,
// and with the file name an output is written under, so a -resume after a
// re-transpile re-runs the stages that would now read or write other values,
// and no stage that names none of what changed.
func TestPlanDigestKeysOnTypeDefinitions(t *testing.T) {
	digests := func(mro string) map[string]string {
		out := map[string]string{}
		for _, n := range planOf(t, mro).Nodes {
			out[n.Fqid] = n.Digest
		}

		return out
	}

	base := digests(digestMRO("", "int x,", `out txt f,`))
	if d := cmp.Diff(base, digests(digestMRO("", "int x,", `out txt f,`))); d != "" {
		t.Errorf("digests of one source differ:\n%s", d)
	}

	for name, tc := range map[string]struct {
		mro     string
		changed []string
	}{
		"a member":            {digestMRO("int b,", "int x,", "out txt f,"), []string{"P.ALL", "P.SRC"}},
		"a nested member":     {digestMRO("", "int x, int y,", "out txt f,"), []string{"P.ALL", "P.INNER", "P.SRC"}},
		"a member's type":     {digestMRO("", "float x,", "out txt f,"), []string{"P.ALL", "P.INNER", "P.SRC"}},
		"an output file name": {digestMRO("", "int x,", `out txt f "help" "g.txt",`), []string{"P.SRC"}},
		"an output's help":    {digestMRO("", "int x,", `out txt f "help",`), nil},
	} {
		got := digests(tc.mro)

		var changed []string

		for _, n := range slices.Sorted(maps.Keys(base)) {
			if got[n] != base[n] {
				changed = append(changed, n)
			}
		}

		if d := cmp.Diff(tc.changed, changed); d != "" {
			t.Errorf("%s: nodes whose digest changed (-want +got):\n%s", name, d)
		}
	}
}
