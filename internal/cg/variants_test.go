package cg

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// flagSetsProject is testdata/witness_flag_sets and the topology of its
// call's witness.
func flagSetsProject(t *testing.T) (Source, Topology, []string) {
	t.Helper()

	dir := filepath.Join("..", "..", "testdata", "witness_flag_sets")

	src, err := ReadSource(filepath.Join(dir, "pipeline.mro"), []string{dir})
	if err != nil {
		t.Fatal(err)
	}

	_, wt, err := src.Witness([]string{dir})
	if err != nil {
		t.Fatal(err)
	}

	return src, wt, []string{dir}
}

// TestWitnessCoversFlagSets: the project runs its call at every set of its
// flags, though a reader of several gated stages drops the sample only once
// all of them are disabled.
func TestWitnessCoversFlagSets(t *testing.T) {
	src, wt, dirs := flagSetsProject(t)

	for set := range 1 << 5 {
		at := func(i int) bool { return set>>i&1 == 1 }

		args, err := json.Marshal(map[string]any{
			"xs": []int{1, 2}, "a": at(0), "b": at(1), "c": at(2), "config": map[string]bool{"a": at(3), "b": at(4)},
		})
		if err != nil {
			t.Fatal(err)
		}

		call := *src.Invocation
		call.Args = nil

		if err := json.Unmarshal(args, &call.Args); err != nil {
			t.Fatal(err)
		}

		launch := src
		launch.Invocation = &call

		if err := launch.CoversLiteral(wt, dirs); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
}

// zippedCountMRO zips the rows of a mapped stage W with the entry's flags,
// which null leave the number of ROW's forks to a stage.
const zippedCountMRO = shapeDecls + `
stage W(
    in  int   n,
    out int[] xs,
    out int   y,
    src py    "stages/w",
)

stage SUM(
    in  int[] ys,
    out int   s,
    src py    "stages/sum",
)

pipeline ROW(
    in int[] xs,
    in bool  off,
)
{
    map call WORK(
        x = split self.xs,
    ) using (
        disabled = self.off,
    )

    return ()
}

pipeline P(
    in  int    n,
    in  bool[] offs,
    out int    s,
)
{
    call LIST(
        n = self.n,
    )

    map call W(
        n = split LIST.xs,
    )

    map call ROW(
        xs  = split W.xs,
        off = split self.offs,
    )

    call SUM(
        ys = W.y,
    )

    return (
        s = SUM.s,
    )
}

call P(
    n    = 2,
    offs = [],
)
`

// TestWitnessReadsOnlyPostedCounts: a map call zipping W's rows with the
// entry's flags gives W's forks their number, but for null flags; only then
// does SUM read W's count, which no stage of the project posts.
func TestWitnessReadsOnlyPostedCounts(t *testing.T) {
	src, err := readSource(zippedCountMRO, "pipeline.mro", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, topo, err := src.Witness(nil)
	if err != nil {
		t.Fatal(err)
	}

	feeders := map[string][]string{}
	for _, r := range topo.Roots {
		feeders[r.Fqid] = r.Producers
	}

	for _, n := range topo.Nodes {
		for _, r := range n.Reads {
			if root, ok := CountRoot(r.Node); ok && len(feeders[root]) == 0 {
				t.Errorf("%s reads the count of %s, whose forks no stage posts", n.Fqid, root)
			}
		}
	}
}

// TestCollapsibleOnlyWhereARootDrops: only the readers of gated stages can
// run on fewer roots, so the stages that read the sample itself take no
// operators for it.
func TestCollapsibleOnlyWhereARootDrops(t *testing.T) {
	_, wt, _ := flagSetsProject(t)

	got := map[string]bool{}
	for _, n := range wt.Nodes {
		got[n.Fqid] = n.Collapsible
	}

	want := map[string]bool{
		"TOP.FLAGS.A": false, "TOP.FLAGS.B": false, "TOP.FLAGS.C": false,
		"TOP.FLAGS.REP": true, "TOP.FLAGS.REP2": true, "TOP.FLAGS.REP3": true,
		"TOP.MEMBERS.A": false, "TOP.MEMBERS.B": false, "TOP.MEMBERS.REP": true,
	}

	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("collapsible nodes (-want +got):\n%s", d)
	}
}
