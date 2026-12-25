package cg

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// gateNodes are the stages that gate node fqid in topo.
func gateNodes(t *testing.T, topo Topology, fqid string) []string {
	t.Helper()

	gates := nodeOf(t, topo, fqid).Gates
	out := make([]string, len(gates))

	for i, gate := range gates {
		out[i] = gate.Node
	}

	return out
}

// TestTopologyGateOverRoot: a map call over the outs of a call FLAG gates
// forks as LIST's collection does, whose post alone writes the forks, and
// FLAG disables every stage forked on it: each further map call over those
// outs, with its own gate too, and the stages of a mapped sub-pipeline. A
// call over the collection itself has no gate. LIST also posts the forks of a
// call over what a mapped sub-pipeline returns from a stage of its own.
func TestTopologyGateOverRoot(t *testing.T) {
	const top = "GATED_MAP_CHAIN."

	topo := fixtureTopology(t, "gated_map_chain")

	for fqid, want := range map[string][]string{
		top + "OPEN.FIRST":            {top + "OPEN.FLAG"},
		top + "OPEN.SECOND":           {top + "OPEN.FLAG"},
		top + "OPEN.BESIDE":           {},
		top + "ROWS.SECOND":           {top + "ROWS.FLAG"},
		top + "BOTH_OPEN.SECOND":      {top + "BOTH_OPEN.FLAG", top + "BOTH_OPEN.OTHER"},
		top + "BOTH_OPEN.THIRD":       {top + "BOTH_OPEN.FLAG", top + "BOTH_OPEN.OTHER"},
		top + "DEEP_OPEN.TWICE.ONCE":  {top + "DEEP_OPEN.FLAG"},
		top + "DEEP_OPEN.TWICE.AGAIN": {top + "DEEP_OPEN.FLAG"},
	} {
		if d := cmp.Diff(want, gateNodes(t, topo, fqid)); d != "" {
			t.Errorf("%s's gates (-want +got):\n%s", fqid, d)
		}
	}

	for root, want := range map[string]string{
		top + "OPEN.SECOND": top + "OPEN.LIST", top + "ROWS.SECOND": top + "ROWS.LIST",
		top + "BOTH_OPEN.THIRD": top + "BOTH_OPEN.LIST", top + "DEEP_OPEN.TWICE": top + "DEEP_OPEN.LIST",
		top + "WRAPPED.LATER.WORK": top + "WRAPPED.LIST", top + "WRAPPED_ROWS.LATER.KEYED_WORK": top + "WRAPPED_ROWS.KEYED_LIST",
	} {
		i := slices.IndexFunc(topo.Roots, func(r TopoRoot) bool { return r.Fqid == root })
		if d := cmp.Diff([]string{want}, topo.Roots[i].Producers); d != "" {
			t.Errorf("%s's producers (-want +got):\n%s", root, d)
		}
	}
}

// TestPostUnderAGateItDoesNotHold: LIST posts SECOND's forks and their count
// without FLAG's outs, FLAG's post disables SECOND, and TOTAL, given the
// count, gathers as many forks as mrp does: none where FLAG is on.
func TestPostUnderAGateItDoesNotHold(t *testing.T) {
	const top = "GATED_MAP_CHAIN.OPEN."

	f := loadFixture(t, "gated_map_chain")
	forks := f.post(f.outs(top+"LIST", nil, `{"xs":[1,2]}`))

	if got := elementItems(t, forks, BareDir(top+"SECOND")); len(got) != 2 {
		t.Fatalf("LIST's post wrote %d forks of SECOND, want 2", len(got))
	}

	items := elementItems(t, forks, CountNode(top+"SECOND"))
	for i, y := range []string{`{"y":100}`, `{"y":200}`} {
		items = append(items, f.outs(top+"SECOND", Fork{f.part(top+"SECOND", ArrayIndex(i))}, y))
	}

	for _, tc := range []struct{ flag, gates, args string }{
		{`{"off":false}`, "", `{"ys":[100,200]}`},
		{`{"off":true}`, top + "FIRST@@ " + top + "READ@@ " + top + "SECOND@@", `{"ys":[]}`},
	} {
		flag := f.outs(top+"FLAG", nil, tc.flag)
		if got := f.postFields(flag).gates; got != tc.gates {
			t.Errorf("FLAG outs %s: gates %q, want %q", tc.flag, got, tc.gates)
		}

		_, got := f.args(top+"TOTAL", append(slices.Clip(items), flag)...)
		wantArgs(t, "TOTAL under "+tc.flag, got, tc.args)
	}

	// Without FLAG's outs the count alone does not say whether they hold.
	if _, _, err := f.g.WriteArgs(withItems(ArgsSpec{Node: top + "TOTAL", Out: f.next("args")}, items...)); err == nil {
		t.Error("TOTAL's args resolved without the gate's outs")
	}
}

// TestPostOfAFlagPerRow: of a call over what a call gated by its row's flag
// returns, each instance of the mapped stage that gives the flags writes the
// forks of its own row alone, none where its flag is on.
func TestPostOfAFlagPerRow(t *testing.T) {
	const flags, after = "GATED_MAP_CHAIN.FLAGS", "GATED_MAP_CHAIN.FLAGGED.AFTER"

	f := loadFixture(t, "gated_map_chain")

	wrote := make([][]string, 3)
	for i, off := range []string{"false", "true", "false"} {
		outs := f.outs(flags, Fork{f.part(flags, ArrayIndex(i))}, `{"off":`+off+`}`)
		wrote[i] = itemNames(elementItems(t, f.post(outs), BareDir(after)))
	}

	want := [][]string{{"0000.0000", "0000.0001"}, {}, {"0002.0000", "0002.0001"}}
	if d := cmp.Diff(want, wrote); d != "" {
		t.Errorf("AFTER's forks each instance of FLAGS writes (-want +got):\n%s", d)
	}
}

// TestTopologyRefusesGatesOverRoots: where mrp fails unless the gate is on,
// over a sub-pipeline's own input, the rows of a gated map call or an element
// of what another map call returned, and where the gate is about one element
// of a literal, no post tells the forks.
func TestTopologyRefusesGatesOverRoots(t *testing.T) {
	const flagged = `
pipeline P()
{
    call FLAG(
        x = 1,
    )

    call LIST(
        n = 2,
    )
`

	for name, src := range map[string]string{
		"sibling fork": `
pipeline ROW(
    in  int   n,
    out int[] ys,
)
{
    call FLAG(
        x = self.n,
    )

    call LIST(
        n = self.n,
    ) using (
        disabled = FLAG.off,
    )

    map call WORK(
        x = split LIST.xs,
    ) using (
        disabled = FLAG.off,
    )

    return (
        ys = WORK.y,
    )
}

pipeline OVER(
    in int[] xs,
    in int   n,
)
{
    call FLAG as OFF(
        x = self.n,
    )

    map call WORK as FIRST(
        x = split self.xs,
    ) using (
        disabled = OFF.off,
    )

    map call WORK as SECOND(
        x = split FIRST.y,
    )

    return ()
}

pipeline P()
{
    map call ROW(
        n = split [1, 2],
    )

    map call OVER(
        xs = split ROW.ys,
        n  = split [1, 2],
    )

    return ()
}
`,
		"input": flagged + `
    call PASS(
        in_xs = LIST.xs,
    ) using (
        disabled = FLAG.off,
    )

    map call WORK(
        x = split PASS.xs,
    )

    return ()
}
`,
		"rows": flagged + `
    map call LIST as ROWS(
        n = split LIST.xs,
    ) using (
        disabled = FLAG.off,
    )

    map call EACH(
        xs = split ROWS.xs,
    )

    return ()
}
`,
		"element": flagged + `
    map call WORK as GATED(
        x = split LIST.xs,
    ) using (
        disabled = FLAG.off,
    )

    map call EACH(
        xs = split [
            GATED.y,
            LIST.xs,
        ],
    )

    return ()
}
`,
	} {
		g, err := Compile([]byte(shapeDecls+src+"\ncall P()\n"), "pipeline.mro", []string{t.TempDir()})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if _, err := g.Topology(); !errors.Is(err, ErrShapeUnsupported) || !strings.Contains(err.Error(), "the count of one fork reads several of them") {
			t.Errorf("%s: Topology = %v, want the refusal of a count several stages fix", name, err)
		}
	}
}
