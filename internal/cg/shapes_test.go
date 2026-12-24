package cg

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// fixtureTopology is the topology of a fixture's own invocation.
func fixtureTopology(t *testing.T, name string) Topology {
	t.Helper()

	topo, err := loadFixture(t, name).g.Topology()
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}

	return topo
}

func nodeOf(t *testing.T, topo Topology, fqid string) TopoNode {
	t.Helper()

	i := slices.IndexFunc(topo.Nodes, func(n TopoNode) bool { return n.Fqid == fqid })
	if i < 0 {
		t.Fatalf("no node %s", fqid)
	}

	return topo.Nodes[i]
}

// TestTopologyAlignedGate: a call gated by a map call's flags, split at its
// own index, names the root each of the flag stage's is its counterpart to,
// and one gated by a literal of flags each stage the literal names, over
// the map call's own forks.
func TestTopologyAlignedGate(t *testing.T) {
	mapped, literal := fixtureTopology(t, "gate_mapped"), fixtureTopology(t, "gate_literal")

	for fqid, tc := range map[string]struct {
		topo Topology
		want []Gate
	}{
		"GATE_MAPPED.OVER.GATED.WORK": {mapped, []Gate{
			{Node: "GATE_MAPPED.OVER.FLAG", Roots: []string{}, Align: map[string]string{"GATE_MAPPED.OVER.FLAG": "GATE_MAPPED.OVER.GATED"}},
		}},
		"GATE_MAPPED.ROW.TWICE.GATED.WORK": {mapped, []Gate{
			{Node: "GATE_MAPPED.ROW.FLAG", Roots: []string{}, Align: map[string]string{"GATE_MAPPED.ROW.FLAG": "GATE_MAPPED.ROW.TWICE"}},
			{Node: "GATE_MAPPED.ROW.OUTER", Roots: []string{}},
		}},
		"GATE_LITERAL.ROW.GATED.WORK": {literal, []Gate{
			{Node: "GATE_LITERAL.ROW.FA", Roots: []string{"GATE_LITERAL.ROW.GATED"}},
			{Node: "GATE_LITERAL.ROW.FB", Roots: []string{"GATE_LITERAL.ROW.GATED"}},
		}},
	} {
		if d := cmp.Diff(tc.want, nodeOf(t, tc.topo, fqid).Gates, cmp.Transformer("empty", func(rs []string) string { return strings.Join(rs, ",") })); d != "" {
			t.Errorf("%s's gates (-want +got):\n%s", fqid, d)
		}
	}
}

// TestTopologyFeeders: a map call within one over a literal of stages'
// collections is fed by each, and by PLAN too where an element names none.
func TestTopologyFeeders(t *testing.T) {
	topo := fixtureTopology(t, "fork_feeders")

	type feeders struct {
		Producers []string
		Entry     bool
	}

	want := map[string]feeders{
		"FORK_FEEDERS.EACH.WORK":    {[]string{"FORK_FEEDERS.LA", "FORK_FEEDERS.LB", "FORK_FEEDERS.LNONE", "FORK_FEEDERS.LNULL"}, true},
		"FORK_FEEDERS.SIZES.SIZE":   {[]string{"FORK_FEEDERS.FA", "FORK_FEEDERS.FB"}, false},
		"FORK_FEEDERS.ONE_OFF.WORK": {[]string{"FORK_FEEDERS.OFF.LIST"}, true},
	}

	got := map[string]feeders{}

	for _, r := range topo.Roots {
		if _, ok := want[r.Fqid]; ok {
			got[r.Fqid] = feeders{r.Producers, r.Entry}
		}
	}

	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("feeders (-want +got):\n%s", d)
	}

	// Its fork element carries each instance its element of A's or B's files.
	if r := nodeOf(t, topo, "FORK_FEEDERS.SIZES.SIZE").Reads; len(r) != 0 {
		t.Errorf("SIZE reads %v, want only its fork elements", r)
	}

	// Of the literal it zips with that one, each instance gets its element of
	// the files of the stage its own fork names.
	pair := nodeOf(t, topo, "FORK_FEEDERS.PAIRS.PAIR")
	zip := func(node string, ord int) Zip {
		return Zip{Root: pair.Fqid, Node: "FORK_FEEDERS." + node, Output: "fs", Patterns: []ReadPattern{{When: map[string][]int{"FORK_FEEDERS.PAIRS": {ord}}}}}
	}

	if d := cmp.Diff([]Zip{zip("FA", 1), zip("FB", 0), zip("FOFF.FILES", 2)}, pair.Zips); d != "" {
		t.Errorf("PAIR's zips (-want +got):\n%s", d)
	}

	for _, r := range pair.Reads {
		if r.Node != "FORK_FEEDERS.FOFF.FLAG" {
			t.Errorf("PAIR reads %v, want only the gate of FOFF's files", r)
		}
	}
}

// TestPostAlignedGates: a gating stage posts what its own instance decides:
// a literal's flags at the elements that name it, and, as every stage the
// literal names does, the elements that name none.
func TestPostAlignedGates(t *testing.T) {
	const lit = "GATE_LITERAL.ONE."

	for _, tc := range []struct {
		node, outs string
		want       []string
	}{
		{lit + "FA", `{"off":true}`, []string{"GATED@0", "GATED@1", "GATED@2", "GATED@4", "KEYED@1"}},
		{lit + "FB", `{"off":true}`, []string{"GATED@1", "GATED@2", "GATED@3", "KEYED@0"}},
		{lit + "FB", `{"off":false}`, []string{"GATED@1", "GATED@2"}},
	} {
		f := loadFixture(t, "gate_literal")

		want := make([]string, 0, len(tc.want))

		for _, w := range tc.want {
			call, _, _ := strings.Cut(w, "@")
			want = append(want, lit+call+".WORK@"+lit+w)
		}

		if got := strings.Fields(f.postFields(f.outs(tc.node, nil, tc.outs)).gates); !slices.Equal(got, want) {
			t.Errorf("%s outs %s: gates %q, want %q", tc.node, tc.outs, got, want)
		}
	}
}

const shapeDecls = `
stage LIST(
    in  int   n,
    out int[] xs,
    src py    "stages/list",
)

stage FLAG(
    in  int  x,
    out bool off,
    src py   "stages/flag",
)

stage WORK(
    in  int x,
    out int y,
    src py  "stages/work",
)

pipeline EACH(
    in  int[] xs,
)
{
    map call WORK(
        x = split self.xs,
    )

    return ()
}

pipeline PASS(
    in  int[] in_xs,
    out int[] xs,
    out int   y,
)
{
    call WORK(
        x = 1,
    )

    return (
        xs = self.in_xs,
        y  = WORK.y,
    )
}
`

// TestTopologyRefusesSharedForks: a fork whose count two stages decide
// between them, one whose rows would each stage a collection, and one of a
// stage not forked on the map call whose forks another fixes, which no post
// enumerates, are refused by name.
func TestTopologyRefusesSharedForks(t *testing.T) {
	for want, src := range map[string]string{
		"the count of one fork reads several of them": `
pipeline P()
{
    call FLAG(
        x = 1,
    )

    call LIST(
        n = 2,
    )

    call PASS(
        in_xs = LIST.xs,
    ) using (
        disabled = FLAG.off,
    )

    map call EACH(
        xs = split [PASS.xs, [1]],
    )

    return ()
}

call P()
`,
		"would stage the whole of another collection": `
stage ROWS(
    out int[][] xss,
    src py      "stages/rows",
)

stage ADD(
    in  int x,
    in  int z,
    src py  "stages/add",
)

pipeline ZIP(
    in int[] xs,
    in int[] zs,
)
{
    map call ADD(
        x = split self.xs,
        z = split self.zs,
    )

    return ()
}

pipeline P()
{
    call LIST as A(
        n = 2,
    )

    call LIST as B(
        n = 2,
    )

    call ROWS()

    map call ZIP(
        xs = split [A.xs, B.xs],
        zs = split ROWS.xss,
    )

    return ()
}

call P()
`,
		"P.A is not forked on P.ROW": `
pipeline ROW(
    in int[] xs,
    in int   n,
)
{
    call LIST(
        n = self.n,
    )

    map call EACH(
        xs = split [self.xs, LIST.xs, [self.n]],
    )

    return ()
}

pipeline P()
{
    call LIST as A(
        n = 2,
    )

    call LIST as B(
        n = 2,
    )

    map call ROW(
        xs = A.xs,
        n  = split B.xs,
    )

    return ()
}

call P()
`,
	} {
		g, err := Compile([]byte(shapeDecls+src), "pipeline.mro", []string{t.TempDir()})
		if err != nil {
			t.Fatalf("%s: %v", want, err)
		}

		if _, err := g.Topology(); !errors.Is(err, ErrShapeUnsupported) || !strings.Contains(err.Error(), want) {
			t.Errorf("Topology = %v, want ErrShapeUnsupported naming %q", err, want)
		}
	}
}

// TestTopologyGatedFeeders: the forks a literal's values fix have a writer
// that runs wherever they do: PLAN, or the stage that fixes the map call
// around them.
func TestTopologyGatedFeeders(t *testing.T) {
	topo := fixtureTopology(t, "gated_feeders")

	type feeders struct {
		Producers []string
		Entry     bool
	}

	const top = "GATED_FEEDERS."

	want := map[string]feeders{
		top + "ROW.SAME.WORK":  {[]string{top + "ROW.OFF.LIST"}, false},
		top + "ROW.MIXED.WORK": {[]string{top + "ROW.OFF.LIST", top + "ROW.LIST"}, true},
		top + "FED.MIXED.WORK": {[]string{top + "FED.OFF.LIST", top + "FED.LIST", top + "LIST"}, false},
		top + "DEEP.SUM":       {[]string{top + "NONE.LIST"}, true},
		top + "DEEP.SUM.WORK":  {[]string{top + "NONE.LIST"}, true},
	}

	got := map[string]feeders{}

	for _, r := range topo.Roots {
		if _, ok := want[r.Fqid]; ok {
			got[r.Fqid] = feeders{r.Producers, r.Entry}
		}
	}

	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("feeders (-want +got):\n%s", d)
	}
}

// TestPostWritesTheForksValuesFix: LIST, which fixes FED's rows, writes the
// forks each row's values fix, which no other post writes.
func TestPostWritesTheForksValuesFix(t *testing.T) {
	f := loadFixture(t, "gated_feeders")

	const root = "GATED_FEEDERS.FED.MIXED.WORK"

	forks := f.post(f.outs("GATED_FEEDERS.LIST", nil, `{"xs":[0,1,2],"xss":[]}`))

	items := elementItems(t, forks, root)
	got := make([]string, len(items))

	for i, it := range items {
		got[i] = itemName(it)
	}

	if d := cmp.Diff([]string{"0000.0002.0000", "0000.0002.0001", "0001.0002.0000", "0001.0002.0001", "0002.0002.0000", "0002.0002.0001"}, got); d != "" {
		t.Errorf("LIST's forks of %s (-want +got):\n%s", root, d)
	}
}

// TestTopologyNamesTheFirstBadStage: of several stages of unsupported
// shape, every transpile refuses the same one.
func TestTopologyNamesTheFirstBadStage(t *testing.T) {
	const src = gateDecls + `
stage OTHER(
    out int[] xs,
    src py    "stages/other",
)

pipeline P()
{
    call SRC()

    call OTHER()

    map call INNER as B(
        x    = split OTHER.xs,
        skip = split SRC.skips,
    )

    map call INNER as A(
        x    = split OTHER.xs,
        skip = split SRC.skips,
    )

    map call INNER as C(
        x    = split OTHER.xs,
        skip = split SRC.skips,
    )

    return ()
}

call P()
`

	g, err := Compile([]byte(src), "pipeline.mro", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	for range 20 {
		if _, err := g.Topology(); err == nil || !strings.Contains(err.Error(), "P.A.WORK") {
			t.Fatalf("Topology = %v, want it to name P.A.WORK", err)
		}
	}
}
