package cg

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eunmann/mro2nf/internal/mrcore"
	"github.com/google/go-cmp/cmp"
)

// nestedPlan is map_pipe_nested's call over n outer forks of one or two
// inner forks, alternately, compiled, and its witness's topology. The inner
// fork sets differ in length, so each outer fork has its own.
func nestedPlan(tb testing.TB, n int) (*Graph, Topology) {
	tb.Helper()

	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "map_pipe_nested", "pipeline.mro"))
	if err != nil {
		tb.Fatal(err)
	}

	decls, _, _ := strings.Cut(string(raw), "call OUTER(")

	sets := make([]string, n)
	for i := range sets {
		sets[i] = "[" + strconv.Itoa(2*i) + "]"
		if i%2 == 1 {
			sets[i] = "[" + strconv.Itoa(2*i) + ", " + strconv.Itoa(2*i+1) + "]"
		}
	}

	mro := filepath.Join(tb.TempDir(), "pipeline.mro")
	if err := os.WriteFile(mro, []byte(decls+"call OUTER(\n    sets = ["+strings.Join(sets, ", ")+"],\n)\n"), 0o644); err != nil {
		tb.Fatal(err)
	}

	src, err := ReadSource(mro, nil)
	if err != nil {
		tb.Fatal(err)
	}

	_, wt, err := src.Witness(nil)
	if err != nil {
		tb.Fatal(err)
	}

	g, err := Load(mro, "", nil)
	if err != nil {
		tb.Fatal(err)
	}

	return g, wt
}

// nestedOwn is the entry fork elements of nestedPlan's roots.
func nestedOwn(tb testing.TB, g *Graph, wt Topology) map[string][]Element {
	tb.Helper()

	dir := tb.TempDir()
	if err := g.PostEntry(dir); err != nil {
		tb.Fatal(err)
	}

	own := map[string][]Element{}

	for _, r := range wt.Roots {
		els, err := g.readElements(filepath.Join(dir, r.Fqid))
		if err != nil {
			tb.Fatal(err)
		}

		own[r.Fqid] = els
	}

	return own
}

// TestAgreeIndexMatchesScan: the index finds, in order, exactly the items a
// scan finds agreeing with each query, over items and queries that name
// different roots, by part and by ordinal.
func TestAgreeIndexMatchesScan(t *testing.T) {
	g, _ := nestedPlan(t, 4)

	inner, err := g.forkRoot("OUTER.INNER")
	if err != nil {
		t.Fatal(err)
	}

	dbl, err := g.forkRoot("OUTER.INNER.DBL")
	if err != nil {
		t.Fatal(err)
	}

	items := make([]agreeItem, 0, 21)

	for i := range 3 {
		items = append(items, agreeItem{fork: Fork{{Root: inner, Index: ArrayIndex(i)}}})

		for j := range 2 {
			items = append(items,
				agreeItem{fork: Fork{{Root: inner, Index: ArrayIndex(i)}, {Root: dbl, Index: ArrayIndex(j)}}},
				agreeItem{ords: map[string]int{inner.Fqid: i, dbl.Fqid: j}, fork: Fork{{Root: dbl, Index: ArrayIndex(j)}}},
				agreeItem{ords: map[string]int{inner.Fqid: i}})
		}
	}

	x := newAgreeIndex(items)

	for _, q := range append(slices.Clone(items), agreeItem{}, agreeItem{fork: Fork{{Root: dbl, Index: ArrayIndex(5)}}}) {
		var want []int

		for i, it := range items {
			if agrees(it.fork, q.fork) && ordsMatch(it.ords, q.ords) {
				want = append(want, i)
			}
		}

		if diff := cmp.Diff(want, x.agreeing(q.ords, q.fork)); diff != "" {
			t.Errorf("agreeing %v %s (-scan +index):\n%s", q.ords, q.fork, diff)
		}
	}
}

// TestPlanEntryLinear: planning a nested map call's entry forks costs about
// the same per fork at two outer widths 8-fold apart. Planning that scans
// the forks of a root under each fork of its outer roots costs 5x more per
// fork at the wider; the bound leaves room for timing noise, and each
// width's time is the fastest of interleaved runs. It measures time, so only
// make test-timing, in the nightly, runs it.
func TestPlanEntryLinear(t *testing.T) {
	if os.Getenv("MRO2NF_TIMING") == "" {
		t.Skip("measures time: make test-timing runs it")
	}

	widths := []int{512, 4096}
	owns := make([]map[string][]Element, len(widths))
	roots := make([][]TopoRoot, len(widths))
	best := make([]float64, len(widths))

	for i, n := range widths {
		g, wt := nestedPlan(t, n)
		owns[i], roots[i], best[i] = nestedOwn(t, g, wt), wt.Roots, math.Inf(1)
	}

	for range 5 {
		for i := range widths {
			start := time.Now()
			if _, _, err := planEntry(roots[i], owns[i]); err != nil {
				t.Fatal(err)
			}

			best[i] = min(best[i], float64(time.Since(start).Nanoseconds())/float64(forkCount(owns[i])))
		}
	}

	if best[1] > 2.5*best[0] {
		t.Errorf("plan: %.0f ns/fork at %d outer forks, %.0f at %d, want about the same", best[0], widths[0], best[1], widths[1])
	}
}

func forkCount(own map[string][]Element) int {
	n := 0
	for _, els := range own {
		n += len(els)
	}

	return n
}

func ordsMatch(a, b map[string]int) bool {
	for k, v := range a {
		if w, ok := b[k]; ok && w != v {
			return false
		}
	}

	return true
}

// BenchmarkPlanEntry plans the entry forks of a nested map call at two
// outer widths, 8-fold apart; ns/fork, the time per planned fork, stays
// flat with the width when planning is linear in the forks.
func BenchmarkPlanEntry(b *testing.B) {
	for _, n := range []int{1024, 8192} {
		b.Run("outer="+strconv.Itoa(n), func(b *testing.B) {
			g, wt := nestedPlan(b, n)
			own := nestedOwn(b, g, wt)

			for b.Loop() {
				if _, _, err := planEntry(wt.Roots, own); err != nil {
					b.Fatal(err)
				}
			}

			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*forkCount(own)), "ns/fork")
		})
	}
}

// TestPlanDisablesOnTheRootsTheBindingVariesWith (#666): PLAN decides a
// disable binding that reads no stage on the roots it is forked on, which
// the entry fixes, though its node is forked on a root whose forks a stage
// fixes too: disabled_fed_root's WORK_INT, by its fork of TOP.INNER, at the
// literal; the Martian test's DELAY and WORK_INT, by their fork of TOP.MID,
// at its witness, as mrp resolves the binding at each fork
// (core/stage.go:883 Fork.disabled).
func TestPlanDisablesOnTheRootsTheBindingVariesWith(t *testing.T) {
	type off struct {
		At    []string
		Roots []int
	}

	cases := []struct {
		mro     string
		witness bool
		want    map[string]off
	}{
		{
			mro:  filepath.Join("..", "..", "testdata", "disabled_fed_root", "pipeline.mro"),
			want: map[string]off{"TOP.INNER.WORK_INT": {At: []string{"0", "2"}, Roots: []int{0}}},
		},
		{
			mro:     filepath.Join("..", "..", "testdata", "corpus", "martian", "martian", "core", "testdata", "map_call_disabled_by_split.mro"),
			witness: true,
			want: map[string]off{
				"TOP.MID.INNER.DELAY":    {At: []string{"0"}, Roots: []int{0}},
				"TOP.MID.INNER.WORK_INT": {At: []string{"0"}, Roots: []int{0}},
			},
		},
	}

	for _, tc := range cases {
		paths := []string{filepath.Dir(tc.mro)}

		src, err := ReadSource(tc.mro, paths)
		if err != nil {
			t.Fatal(err)
		}

		inv := src.Invocation

		if tc.witness {
			w, _, err := src.Witness(paths)
			if err != nil {
				t.Fatal(err)
			}

			if inv, err = w.Invocation(); err != nil {
				t.Fatal(err)
			}
		}

		p, err := MakePlan(src, inv, paths, t.TempDir(), ReadInPlace{Host: true})
		if err != nil {
			t.Fatalf("%s: %v", tc.mro, err)
		}

		got := map[string]off{}

		for _, n := range p.Nodes {
			if n.OffAt != nil || n.OffRoots != nil {
				got[n.Fqid] = off{At: n.OffAt, Roots: n.OffRoots}
			}
		}

		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("%s: instances PLAN disables (-want +plan):\n%s", tc.mro, diff)
		}
	}
}

// readersMRO maps PAIR over A.xs beside a second SRC, B, with PAIR's input b
// bound to b and its disable binding to gate.
func readersMRO(b, gate string) string {
	return `stage SRC(in int n, out int[] xs, out int[] ys, out bool off, src py "stages/src",)
stage PAIR(in int a, in int b, out string s, src py "stages/pair",)
pipeline R(in bool skip, out string[] s,)
{
    call SRC as A(n = 1,)
    call SRC as B(n = 2,) using (disabled = self.skip,)
    map call PAIR(a = split A.xs, b = ` + b + `,) using (disabled = ` + gate + `,)
    return (s = PAIR.s,)
}
call R(skip = false,)
`
}

// TestPlanDigestKeysOnThePostsReaders (#499): a node's digest changes with
// what its post writes for the nodes that read it, the outputs its fork
// elements zip, its partner elements and the gates it posts, and with
// nothing else of theirs, so a -resume re-runs a producer whose post would
// write for other readers, and only such a producer.
func TestPlanDigestKeysOnThePostsReaders(t *testing.T) {
	digests := func(b, gate string) map[string]string {
		out := map[string]string{}
		for _, n := range planOf(t, readersMRO(b, gate)).Nodes {
			out[n.Fqid] = n.Digest
		}

		return out
	}

	base := digests("0", "self.skip")

	for _, tc := range []struct {
		name, b, gate string
		changed       []string
	}{
		{name: "a plain binding", b: "1", gate: "self.skip", changed: []string{"R.PAIR"}},
		{name: "a zipped output", b: "split A.ys", gate: "self.skip", changed: []string{"R.A", "R.PAIR"}},
		{name: "a partner", b: "split B.ys", gate: "self.skip", changed: []string{"R.B", "R.PAIR"}},
		{name: "a gate", b: "0", gate: "B.off", changed: []string{"R.B", "R.PAIR"}},
	} {
		got := digests(tc.b, tc.gate)

		var changed []string

		for _, n := range slices.Sorted(maps.Keys(base)) {
			if got[n] != base[n] {
				changed = append(changed, n)
			}
		}

		if diff := cmp.Diff(tc.changed, changed); diff != "" {
			t.Errorf("%s: nodes whose digest changed (-want +got):\n%s", tc.name, diff)
		}
	}
}

// TestPlanDigestKeysOnTheTypesElementsAreReadAs: a node's digest changes
// with the types its elements' readers take them as, which decide the files
// each element holds, so a -resume re-runs a producer whose cached elements
// lack a file a reader now reads. A stage within a mapped pipeline is such
// a reader, though the pipeline's own input type is unchanged.
func TestPlanDigestKeysOnTheTypesElementsAreReadAs(t *testing.T) {
	digests := func(own, other string, drop ...string) map[string]string {
		mro := elementReadsMRO(own, other, "Narrow")
		for _, call := range drop {
			mro = regexp.MustCompile(`(?ms)^    map call `+call+`\(.*?^    \)\n`).ReplaceAllString(mro, "")
		}

		out := map[string]string{}
		for _, n := range planOf(t, mro).Nodes {
			out[n.Fqid] = n.Digest
		}

		return out
	}

	// Without USE and SWAPPED, only a call within WITHIN takes a new type.
	others := []string{"USE", "USE as SWAPPED"}
	base, inner := digests("Narrow", "Narrow"), digests("Narrow", "Narrow", others...)

	for _, tc := range []struct {
		name      string
		got, base map[string]string
		producers []string
	}{
		{"a partner's reader", digests("Narrow", "One"), base, []string{"P.B"}},
		{"a fork element's inner reader", digests("One", "Narrow", others...), inner, []string{"P.A"}},
		{"a partner's inner reader", digests("Narrow", "One", others...), inner, []string{"P.B"}},
	} {
		var changed []string

		for _, n := range []string{"P.A", "P.B"} {
			if tc.got[n] != tc.base[n] {
				changed = append(changed, n)
			}
		}

		if diff := cmp.Diff(tc.producers, changed); diff != "" {
			t.Errorf("%s: producers whose digest changed (-want +got):\n%s", tc.name, diff)
		}
	}
}

// TestPlanCorePanic: core drops C from TWO's fork roots where the flag leaves
// every x it splits null, and panics looking for C's index when it expands
// TWO's forks over rows of different keys, as mrp does over arrays. PLAN fails
// with that as its error.
func TestPlanCorePanic(t *testing.T) {
	const mro = `stage ONE(in int x, out int y, src py "stages/one",)
pipeline P1(in int x, in bool off, out int y,)
{
    call ONE(x = self.x,) using (disabled = self.off,)
    return (y = ONE.y,)
}
pipeline ROW(in map<int> xs, in bool off, out map<int> ys,)
{
    map call P1(x = split self.xs, off = self.off,)
    map call ONE as TWO(x = split P1.y,)
    return (ys = TWO.y,)
}
pipeline P(in map<int>[] xss, in bool off, out map<int>[] ys,)
{
    map call ROW as C(xs = split self.xss, off = self.off,)
    return (ys = C.ys,)
}
call P(xss = [{"a": 1}, {"b": 2, "c": 3}], off = true,)
`

	src, err := readSource(mro, "pipeline.mro", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = MakePlan(src, src.Invocation, nil, t.TempDir(), ReadInPlace{Host: true})
	if !errors.Is(err, mrcore.ErrPanic) || !strings.Contains(err.Error(), "P.C.TWO") {
		t.Errorf("plan: %v, want %v at P.C.TWO", err, mrcore.ErrPanic)
	}
}

// TestPlanNamesTheInput: PLAN's refusal of a launch the project does not
// hold names each input whose value is a cause, and no other that differs
// from the transpiled call's.
func TestPlanNamesTheInput(t *testing.T) {
	decls, _, _ := strings.Cut(zippedCountMRO, "call P(")
	twice := decls + `
pipeline TWICE(
    in  int    n,
    in  bool[] a,
    in  bool[] b,
    out int    s,
    out int    t,
)
{
    call P as A(
        n    = self.n,
        offs = self.a,
    )

    call P as B(
        n    = self.n,
        offs = self.b,
    )

    return (
        s = A.s,
        t = B.s,
    )
}

call TWICE(
    n = 2,
    a = [],
    b = [],
)
`

	for _, tc := range []struct {
		name, mro, want string
		args            map[string]string
	}{
		{"one input", zippedCountMRO, "the value of offs;", map[string]string{"n": "3", "offs": "null"}},
		{"one of two", twice, "the value of b;", map[string]string{"n": "3", "a": "[true]", "b": "null"}},
		{"each of two", twice, "the values of a and b;", map[string]string{"n": "3", "a": "null", "b": "null"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, err := readSource(tc.mro, "pipeline.mro", nil)
			if err != nil {
				t.Fatal(err)
			}

			inv := *src.Invocation
			inv.Args = maps.Clone(inv.Args)

			for k, v := range tc.args {
				inv.Args[k] = json.RawMessage(v)
			}

			_, err = MakePlan(src, &inv, nil, t.TempDir(), ReadInPlace{Host: true})
			if !errors.Is(err, errUncovered) || !strings.Contains(err.Error(), "cannot run with "+tc.want) {
				t.Errorf("plan: %v, want %v for %s", err, errUncovered, tc.want)
			}
		})
	}
}
