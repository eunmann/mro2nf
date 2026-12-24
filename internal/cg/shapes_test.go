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
// between them, and an entry-fixed element within a map call a stage feeds,
// which neither a post nor PLAN enumerates, are refused by name.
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
		"some elements read none of them": `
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
