package cg

import (
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestPlanForksACallNoStageIsForkedOn: PLAN writes the forks of a map call
// around a stage that runs though the invocation leaves none forked on it, as
// it is the call's first fork the stage runs at (PlanNode.Collapse): of
// pruned_map_pipe's EMPTY, OFF and DEEP, whose inner map calls the compiler
// prunes, and none of DEEP's ROW, which has none.
func TestPlanForksACallNoStageIsForkedOn(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "pruned_map_pipe")

	src, err := ReadSource(filepath.Join(dir, "pipeline.mro"), nil)
	if err != nil {
		t.Fatal(err)
	}

	p, err := MakePlan(src, src.Invocation, nil, t.TempDir(), ReadInPlace{Host: true})
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]int{}

	for root, forks := range p.Roots {
		if len(forks) > 0 {
			got[root] = len(forks)
		}
	}

	if d := cmp.Diff(map[string]int{"TOP.EMPTY": 2, "TOP.OFF": 2, "TOP.DEEP": 2}, got); d != "" {
		t.Errorf("forks PLAN writes (-want +got):\n%s", d)
	}

	collapse := map[string][]int{}

	for _, n := range p.Nodes {
		if !n.Off {
			collapse[n.Fqid] = n.Collapse
		}
	}

	want := map[string][]int{
		"TOP.EMPTY.TOTAL": {0}, "TOP.EMPTY.JOIN": {0}, "TOP.OFF.TOTAL": {0}, "TOP.OFF.JOIN": {0}, "TOP.DEEP.TOTAL": {0},
	}
	if d := cmp.Diff(want, collapse); d != "" {
		t.Errorf("roots the stages that run collapse on (-want +got):\n%s", d)
	}
}

// fedIdleMRO maps SCALED over NUMS's outs. With no xs the compiler prunes
// SCALE, and TOTAL, which reads its outs, is forked on no call.
const fedIdleMRO = `stage NUMS(in int n, out int[] ns, src py "stages/nums",)
stage SCALE(in int x, in int by, out int y, src py "stages/scale",)
stage TOTAL(in int[] ys, out int s, src py "stages/total",)
pipeline TIMES(in int x, in int by, out int y,)
{
    call SCALE(x = self.x, by = self.by,)
    return (y = SCALE.y,)
}
pipeline SCALED(in int by, in int[] xs, out int s,)
{
    map call TIMES(x = split self.xs, by = self.by,)
    call TOTAL(ys = TIMES.y,)
    return (s = TOTAL.s,)
}
pipeline TOP(in int n, in int[] xs, out int[] s,)
{
    call NUMS(n = self.n,)
    map call SCALED(by = split NUMS.ns, xs = self.xs,)
    return (s = SCALED.s,)
}
call TOP(n = 2, xs = [],)
`

// TestPostForksACallNoStageIsForkedOn: the post of the stage whose outs fix
// the forks of such a call writes them, as mrp's run has TOTAL's one job
// serve both forks of SCALED.
func TestPostForksACallNoStageIsForkedOn(t *testing.T) {
	mro := filepath.Join(writeMROs(t, map[string]string{"pipeline.mro": fedIdleMRO}), "pipeline.mro")

	g, err := Load(mro, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{t: t, g: g, mro: mro, dir: t.TempDir()}

	forks := f.post(f.outs("TOP.NUMS", nil, `{"ns":[4,5]}`))
	if got := len(elementItems(t, forks, "TOP.SCALED")) + len(elementItems(t, forks, BareDir("TOP.SCALED"))); got != 2 {
		t.Errorf("NUMS's post wrote %d forks of SCALED, want 2", got)
	}
}
