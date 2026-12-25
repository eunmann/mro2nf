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
