package cg

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	core "github.com/eunmann/mro2nf/internal/mrcore"
	"github.com/google/go-cmp/cmp"
)

// rowsMRO maps ROW over the rows of ROWS's fss, zipped with those of gss, and
// COLS over the keyed rows of byk; each maps USE over its row and gathers
// USE's s.
const rowsMRO = `filetype txt;

stage ROWS(
    out txt[][]    fss,
    out txt[][]    gss,
    out map<txt>[] byk,
    src py         "stages/rows",
)

stage USE(
    in  txt    f,
    in  txt    g,
    out string s,
    src py     "stages/use",
)

stage TOT(
    in  string[] ss,
    src py       "stages/tot",
)

stage TOT_MAP(
    in  map<string> ss,
    src py          "stages/tot",
)

pipeline ROW(
    in  txt[] fs,
    in  txt[] gs,
)
{
    map call USE(
        f = split self.fs,
        g = split self.gs,
    )

    call TOT(
        ss = USE.s,
    )

    return ()
}

pipeline COLS(
    in  map<txt> fs,
)
{
    map call USE(
        f = split self.fs,
        g = null,
    )

    call TOT_MAP(
        ss = USE.s,
    )

    return ()
}

pipeline P()
{
    call ROWS()

    map call ROW(
        fs = split ROWS.fss,
        gs = split ROWS.gss,
    )

    map call COLS(
        fs = split ROWS.byk,
    )

    return ()
}

call P()
`

// postRows posts ROWS's outs of the rows fss, gss and byk of files named so,
// a null row a nil one.
func postRows(t *testing.T, f *fixture, fss, gss [][]string, byk []map[string]string) string {
	t.Helper()

	src := t.TempDir()
	file := func(name string) string {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}

		return p
	}

	for _, rows := range [][][]string{fss, gss} {
		for _, row := range rows {
			for i, name := range row {
				row[i] = file(name)
			}
		}
	}

	for _, row := range byk {
		for k, name := range row {
			row[k] = file(name)
		}
	}

	raw, err := json.Marshal(map[string]any{"fss": fss, "gss": gss, "byk": byk})
	if err != nil {
		t.Fatal(err)
	}

	return f.post(f.outs("P.ROWS", nil, string(raw)))
}

func itemNames(items []string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = itemName(it)
	}

	return out
}

// itemOf is the one of items named name.
func itemOf(t *testing.T, items []string, name string) string {
	t.Helper()

	i := slices.IndexFunc(items, func(it string) bool { return itemName(it) == name })
	if i < 0 {
		t.Fatalf("no item %s among %q", name, itemNames(items))
	}

	return items[i]
}

// TestPostRowElements: ROWS writes each inner fork its one file of each of
// the rows, each row's fork without the row, and the count of its forks, an
// empty and a null row none.
func TestPostRowElements(t *testing.T) {
	f := loadSource(t, rowsMRO)
	forks := postRows(t, f, [][]string{{"f00", "f01"}, {}, nil, {"f30"}}, [][]string{{"g00"}, {"g10"}}, nil)

	if got := elementItems(t, forks, "P.ROW"); len(got) > 0 {
		t.Errorf("ROWS wrote the rows %q, which no node reads", itemNames(got))
	}

	for dir, want := range map[string][]string{
		BareDir("P.ROW"):       {"0000", "0001", "0002", "0003"},
		"P.ROW.USE":            {"0000.0000", "0000.0001", "0003.0000"},
		BareDir("P.ROW.USE"):   {},
		CountNode("P.ROW.USE"): {"0000.0000", "0001.0000", "0002.0000", "0003.0000"},
	} {
		if d := cmp.Diff(want, itemNames(elementItems(t, forks, dir))); d != "" {
			t.Errorf("%s items (-want +got):\n%s", dir, d)
		}
	}

	use := elementItems(t, forks, "P.ROW.USE")
	for i, want := range []string{"f00", "f01", "f30"} {
		if d := cmp.Diff([]string{want}, stagedLeaves(t, forks, use[i])); d != "" {
			t.Errorf("USE element %d leaves (-want +got):\n%s", i, d)
		}
	}

	gss := elementItems(t, forks, PartnerDir("P.ROW.USE", "P.ROWS", "gss", 1))
	if d := cmp.Diff([]string{"g00"}, stagedLeaves(t, forks, itemOf(t, gss, "0.0"))); d != "" {
		t.Errorf("gss partner element 0.0 leaves (-want +got):\n%s", d)
	}

	for _, absent := range []string{"0." + AbsentName, "1." + AbsentName, AbsentName} {
		if it := itemOf(t, gss, absent); filepath.IsAbs(it) {
			t.Errorf("gss absent record %s is a dir, want a value record", absent)
		}
	}
}

// TestArgsOfRowForks: an inner fork's args are of its own elements, null
// past a shorter or missing row, and a gather's of the inner forks' outs and
// their count, without ROWS's outs: an empty and a null row's gather none. A
// gather given no count fails, and is not one of nothing.
func TestArgsOfRowForks(t *testing.T) {
	f := loadSource(t, rowsMRO)
	forks := postRows(t, f, [][]string{{"f00", "f01"}, {}, nil, {"f30"}}, [][]string{{"g00"}, {"g10"}}, nil)

	bare := elementItems(t, forks, BareDir("P.ROW"))
	use := elementItems(t, forks, "P.ROW.USE")
	gss := elementItems(t, forks, PartnerDir("P.ROW.USE", "P.ROWS", "gss", 1))
	counts := elementItems(t, forks, CountNode("P.ROW.USE"))

	for _, c := range []struct {
		row, use int
		g        string
		want     []string
	}{
		{0, 0, "0.0", []string{"f00", "g00"}},
		{0, 1, "0." + AbsentName, []string{"f01", ""}},
		{3, 2, AbsentName, []string{"f30", ""}},
	} {
		_, raw := f.args("P.ROW.USE", bare[c.row], use[c.use], itemOf(t, gss, c.g))

		var a struct {
			F string `json:"f"`
			G string `json:"g"`
		}
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			t.Fatal(err)
		}

		got := []string{strings.TrimPrefix(filepath.Base(a.F), "."), strings.TrimPrefix(filepath.Base(a.G), ".")}
		if d := cmp.Diff(c.want, got); d != "" {
			t.Errorf("USE args at row %d (-want +got):\n%s", c.row, d)
		}
	}

	ys := func(i int) string {
		at := Fork{f.part("P.ROW", ArrayIndex(0)), f.part("P.ROW.USE", ArrayIndex(i))}

		return f.outs("P.ROW.USE", at, fmt.Sprintf(`{"s":"s%d"}`, i))
	}

	for row, want := range []string{`{"ss":["s0","s1"]}`, `{"ss":[]}`, `{"ss":[]}`} {
		items := []string{bare[row], counts[row]}
		if row == 0 {
			items = append(items, ys(0), ys(1))
		}

		if _, got := f.args("P.ROW.TOT", items...); got != want {
			t.Errorf("TOT args of row %d = %s, want %s", row, got, want)
		}
	}

	_, _, err := f.g.WriteArgs(withItems(ArgsSpec{Node: "P.ROW.TOT", Out: f.next("args")}, bare[0], ys(0), ys(1)))
	if !errors.Is(err, core.ErrNotStaged) {
		t.Errorf("TOT without its count: %v, want ErrNotStaged", err)
	}
}

// TestCountOfManyKeys: a count record of a map with more keys than a value
// record holds is a dir, whose keys a gather reads alike.
func TestCountOfManyKeys(t *testing.T) {
	const (
		width = 100
		n     = MaxValueBytes / width
	)

	row, ss := map[string]string{}, map[string]string{}
	for i := range n {
		row[fmt.Sprintf("%0*d", width, i)] = "m" + strconv.Itoa(i)
	}

	f := loadSource(t, rowsMRO)
	forks := postRows(t, f, nil, nil, []map[string]string{row, {"a": "ma"}})

	counts := elementItems(t, forks, CountNode("P.COLS.USE"))
	if len(counts) != 2 {
		t.Fatalf("ROWS wrote %d counts of COLS's rows, want 2", len(counts))
	}

	big, few := itemOf(t, counts, "0000.0000"), itemOf(t, counts, "0001.0000")
	if !filepath.IsAbs(big) || filepath.IsAbs(few) {
		t.Errorf("count records are dirs %t and %t, want only the first", filepath.IsAbs(big), filepath.IsAbs(few))
	}

	items := append(make([]string, 0, n+2), itemOf(t, elementItems(t, forks, BareDir("P.COLS")), "0000"), big)
	for _, k := range slices.Sorted(maps.Keys(row)) {
		at := Fork{f.part("P.COLS", ArrayIndex(0)), f.part("P.COLS.USE", MapKey(k))}
		ss[k] = "s" + k
		items = append(items, f.outs("P.COLS.USE", at, fmt.Sprintf(`{"s":%q}`, ss[k])))
	}

	want, err := json.Marshal(map[string]any{"ss": ss})
	if err != nil {
		t.Fatal(err)
	}

	if _, got := f.args("P.COLS.TOT_MAP", items...); got != string(want) {
		t.Errorf("TOT_MAP args = %.200s, want the %d keys' s", got, n)
	}
}

// TestPostRowsAnotherStageForks: of rows zipped from two stages' outs, the
// second's post writes the forks of every row it holds, by the row's own
// index, without the first's outs: each an element that carries no count of
// the outer forks, and a count per row, an empty and a null row's too. A
// post of no row still records that it ran.
func TestPostRowsAnotherStageForks(t *testing.T) {
	const use = "ROW_ZIPS.LONGER.USE"

	f := loadFixture(t, "row_zips")
	file := filepath.Join(t.TempDir(), "x")

	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	names := func(outs string) [][]string {
		forks := f.post(f.outs("ROW_ZIPS.LONG", nil, outs))

		return [][]string{itemNames(elementItems(t, forks, use)), itemNames(elementItems(t, forks, CountNode(use)))}
	}

	got := names(fmt.Sprintf(`{"fss":[[%[1]q,%[1]q],[],null,[%[1]q]],"keyed":null,"deep":null,"done":""}`, file))
	if d := cmp.Diff([][]string{{"0.0000", "0.0001", "3.0000"}, {"0.0000", "1.0000", "2.0000", "3.0000", AbsentName}}, got); d != "" {
		t.Errorf("USE's elements and counts (-want +got):\n%s", d)
	}

	if d := cmp.Diff([][]string{{}, {AbsentName}}, names(`{"fss":null,"keyed":null,"deep":null,"done":""}`)); d != "" {
		t.Errorf("USE's elements and counts of a null output (-want +got):\n%s", d)
	}

	forks := f.post(f.outs("ROW_ZIPS.LONG", nil, fmt.Sprintf(`{"fss":[[%q]],"keyed":null,"deep":null,"done":""}`, file)))
	if _, _, err := f.g.WriteArgs(withItems(ArgsSpec{Node: use, Out: f.next("args")}, elementItems(t, forks, use)...)); !errors.Is(err, errNoForkCount) {
		t.Errorf("USE without the outer fork's own record: %v, want errNoForkCount", err)
	}
}

// TestTopologyRowZips: the forks of a call over the second stage's row are
// that stage's alone, joined by the outer forks' index tokens under every
// root those are forked on, and no node waits for the first stage.
func TestTopologyRowZips(t *testing.T) {
	topo := fixtureTopology(t, "row_zips")

	want := map[string]TopoRoot{
		"ROW_ZIPS.ROW.USE":          {Outer: []string{"ROW_ZIPS.ROW"}, Producers: []string{"ROW_ZIPS.B"}, Rows: []string{"ROW_ZIPS.ROW"}},
		"ROW_ZIPS.ROW.FIRST":        {Outer: []string{"ROW_ZIPS.ROW"}, Producers: []string{"ROW_ZIPS.A"}},
		"ROW_ZIPS.TABLE.SECOND.USE": {Outer: []string{"ROW_ZIPS.TABLE", "ROW_ZIPS.TABLE.SECOND"}, Producers: []string{"ROW_ZIPS.LONG"}, Rows: []string{"ROW_ZIPS.TABLE", "ROW_ZIPS.TABLE.SECOND"}},
		"ROW_ZIPS.WITHIN.SECOND.USE": {
			Outer: []string{"ROW_ZIPS.WITHIN", "ROW_ZIPS.WITHIN.SECOND"}, Producers: []string{"ROW_ZIPS.WITHIN.B"}, Rows: []string{"ROW_ZIPS.WITHIN.SECOND"},
		},
	}

	got := map[string]TopoRoot{}

	for _, r := range topo.Roots {
		if _, ok := want[r.Fqid]; ok {
			got[r.Fqid] = TopoRoot{Outer: r.Outer, Producers: r.Producers, Rows: r.Rows}
		}
	}

	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("roots (-want +got):\n%s", d)
	}

	if b := nodeOf(t, topo, "ROW_ZIPS.B"); len(b.Reads) > 0 {
		t.Errorf("B reads %v, want nothing of A", b.Reads)
	}
}

// TestTopologyRowSiblings: the forks of a call mapped over a row zipped with
// a sibling call's outs over that row are fixed by the row's stage, not by the
// sibling, which is forked as it is: by no stage where the row is a literal's.
func TestTopologyRowSiblings(t *testing.T) {
	topo := fixtureTopology(t, "row_siblings")

	for _, r := range topo.Roots {
		want := []string{"ROW_SIBLINGS.ROWS"}

		switch {
		case r.Fqid == "ROW_SIBLINGS.MIXED", strings.HasPrefix(r.Fqid, "ROW_SIBLINGS.KNOWN"):
			want = nil
		case strings.HasPrefix(r.Fqid, "ROW_SIBLINGS.MIXED."):
			want = []string{"ROW_SIBLINGS.NUM"}
		}

		if d := cmp.Diff(want, r.Producers); d != "" {
			t.Errorf("%s's feeders (-want +got):\n%s", r.Fqid, d)
		}
	}

	if two := nodeOf(t, topo, "ROW_SIBLINGS.ROW.TWO"); len(two.Elements) != 1 || len(two.Reads) != 1 || two.Reads[0].Node != "ROW_SIBLINGS.ROW.USE" {
		t.Errorf("TWO reads %v and elements %v, want USE's outs and its own element", two.Reads, two.Elements)
	}
}

// TestTopologyRefusesAChainUnderTwoGates: of a gated sub-pipeline that maps
// over what a gated map call returns, and again over its own outs, the
// second map call is refused though a gate can disable it: with that gate off
// and the other on it would have no forks, where mrp fails.
func TestTopologyRefusesAChainUnderTwoGates(t *testing.T) {
	const mro = `stage SRC(out int[] xs, src py "stages/src",)
stage FLAG(out bool off, src py "stages/flag",)
stage ONE(in int x, out int y, src py "stages/one",)
pipeline CHAIN(in int[] xs, out int[] ys,)
{
    map call ONE as A(x = split self.xs,)
    map call ONE as B(x = split A.y,)
    return (ys = B.y,)
}
pipeline P(out int[] ys,)
{
    call SRC()
    call FLAG as F()
    call FLAG as G()
    call CHAIN as FIRST(xs = SRC.xs,) using (disabled = F.off,)
    call CHAIN as SECOND(xs = FIRST.ys,) using (disabled = G.off,)
    return (ys = SECOND.ys,)
}
call P()
`

	g, err := Compile([]byte(mro), "pipeline.mro", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := g.Topology(); !errors.Is(err, ErrShapeUnsupported) || !strings.Contains(err.Error(), "P.SECOND.B maps over what P.SECOND.A returns") {
		t.Errorf("Topology = %v, want SECOND.B refused", err)
	}
}

// siblingOuts is a pipeline P that maps ROW over the rows of src, whose TWO
// splits the inputs two, unless the entry's off, given as off, disables it.
func siblingOuts(src, two, off string) string {
	return `stage SRC(in int[][] xss, out int[][] xss, src py "stages/src",)
stage ONE(in int x, out int y, src py "stages/one",)
stage TWO(in int x, in int y, out int z, src py "stages/two",)
pipeline ROW(in int[] xs, in bool off, out int[] zs,)
{
    map call ONE(x = split self.xs,)
    map call TWO(` + two + `) using (disabled = self.off,)
    return (zs = TWO.z,)
}
pipeline P(in int[][] xss, in bool off, out ROW[] rows,)
{
    call SRC(xss = self.xss,)
    map call ROW(xs = split ` + src + `, off = self.off,)
    return (rows = ROW,)
}
call P(xss = [[1, 2], [3]], off = ` + off + `,)
`
}

// TestTopologySiblingOuts: a call over rows zipped with a sibling call's outs
// over the same row has its forks from what fixes the row. One over the
// sibling's outs first, or alone, is refused before a stage runs, by the
// transpile over a stage's rows and by PLAN over the entry's of different
// lengths, as mrp gathers nothing from it; but not where the entry's flag
// disables it, until a launch turns that flag off.
func TestTopologySiblingOuts(t *testing.T) {
	const (
		zipped  = "\n        x = split self.xs,\n        y = split ONE.y,\n"
		sibling = "\n        x = split ONE.y,\n        y = split self.xs,\n"
		alone   = "x = split ONE.y, y = 1,"
		literal = "[[1, 2], [3]]"
	)

	for _, tc := range []struct {
		name, src, two, off string
		producers           []string
		// literal, plan and on are what the transpile's check of its own
		// invocation, PLAN of that one, and PLAN with TWO on give.
		literal, plan, on error
	}{
		{name: "zipped", src: "SRC.xss", two: zipped, off: "false", producers: []string{"P.SRC"}},
		{name: "zipped literal", src: literal, two: zipped, off: "false"},
		{name: "sibling first", src: "SRC.xss", two: sibling, off: "false", producers: []string{"P.SRC"}, literal: ErrShapeUnsupported, plan: ErrShapeUnsupported, on: ErrShapeUnsupported},
		{name: "alone", src: "SRC.xss", two: alone, off: "false", producers: []string{"P.SRC"}, literal: ErrShapeUnsupported, plan: ErrShapeUnsupported, on: ErrShapeUnsupported},
		{name: "alone, disabled", src: "SRC.xss", two: alone, off: "true", producers: []string{"P.SRC"}, on: ErrShapeUnsupported},
		{name: "alone over the entry's rows", src: "self.xss", two: alone, off: "false", plan: ErrShapeUnsupported, on: ErrShapeUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, err := readSource(siblingOuts(tc.src, tc.two, tc.off), "pipeline.mro", nil)
			if err != nil {
				t.Fatal(err)
			}

			_, topo, err := src.Witness(nil)
			if err != nil {
				t.Fatal(err)
			}

			if err := src.CoversLiteral(topo, nil); !errors.Is(err, tc.literal) {
				t.Errorf("literal: %v, want %v", err, tc.literal)
			}

			for _, r := range topo.Roots {
				if r.Fqid != "P.ROW.TWO" {
					continue
				}

				if d := cmp.Diff(tc.producers, r.Producers); d != "" {
					t.Errorf("TWO's feeders (-want +got):\n%s", d)
				}
			}

			if _, err := MakePlan(src, src.Invocation, nil, t.TempDir(), ReadInPlace{Host: true}); !errors.Is(err, tc.plan) {
				t.Errorf("plan: %v, want %v", err, tc.plan)
			}

			on := *src.Invocation
			on.Args = maps.Clone(on.Args)
			on.Args["off"] = json.RawMessage("false")

			if _, err := MakePlan(src, &on, nil, t.TempDir(), ReadInPlace{Host: true}); !errors.Is(err, tc.on) {
				t.Errorf("plan with TWO on: %v, want %v", err, tc.on)
			}
		})
	}
}

// TestTopologyRowLiteral: a fork of a call over the rows of a literal of
// stage outputs reads its own element of the output its outermost fork takes.
func TestTopologyRowLiteral(t *testing.T) {
	const root = "ROW_LITERAL.TABLE.ROW.TWO"

	at := func(ord int) []ReadPattern {
		return []ReadPattern{{When: map[string][]int{"ROW_LITERAL.TABLE": {ord}}}}
	}
	want := []Zip{
		{Root: root, Outer: []string{"ROW_LITERAL.TABLE.ROW"}, Node: "ROW_LITERAL.A", Output: "fss", Patterns: at(1)},
		{Root: root, Outer: []string{"ROW_LITERAL.TABLE.ROW"}, Node: "ROW_LITERAL.B", Output: "fss", Patterns: at(0)},
	}

	two := nodeOf(t, fixtureTopology(t, "row_literal"), root)
	if d := cmp.Diff(want, two.Zips); d != "" || len(two.Reads) > 0 {
		t.Errorf("TWO's zips (-want +got):\n%s\nreads %v, want none", d, two.Reads)
	}
}

// TestTopologyRows: an inner fork's node reads only its own elements, and a
// gather's the count and the gathered outs; of a deep row the partner names
// both calls that chose it.
func TestTopologyRows(t *testing.T) {
	topo := fixtureTopology(t, "row_reads")

	use := nodeOf(t, topo, "P.ROW.USE")
	if d := cmp.Diff([]Elements{{Of: "P.ROW.USE"}}, use.Elements); d != "" || len(use.Reads)+len(use.Zips) > 0 {
		t.Errorf("USE elements (-want +got):\n%s\nreads %v, zips %v; want none", d, use.Reads, use.Zips)
	}

	tot := nodeOf(t, topo, "P.ROW.TOT").Reads

	read := make([]string, len(tot))
	for i, r := range tot {
		read[i] = r.Node
	}

	slices.Sort(read)

	if d := cmp.Diff([]string{"P.ROW.USE", CountNode("P.ROW.USE")}, read); d != "" {
		t.Errorf("TOT reads (-want +got):\n%s", d)
	}

	if d := cmp.Diff([]Elements{{Of: "P.READ_ROW"}, {Of: "P.READ_ROW.EACH"}}, nodeOf(t, topo, "P.READ_ROW.EACH").Elements); d != "" {
		t.Errorf("EACH, which reads its row, elements (-want +got):\n%s", d)
	}

	const deep = "P.DEEP_ZIP.ZIP_ROW.TWO"

	zips := nodeOf(t, topo, deep).Zips
	if len(zips) != 1 || zips[0].Dir() != PartnerDir(deep, "P.ROWS", "under", 2) {
		t.Fatalf("DEEP_ZIP's TWO zips %v, want one of under at depth 2", zips)
	}

	if d := cmp.Diff([]string{"P.DEEP_ZIP", "P.DEEP_ZIP.ZIP_ROW", deep}, zips[0].Path()); d != "" {
		t.Errorf("DEEP_ZIP's TWO path (-want +got):\n%s", d)
	}

	// A literal of two stages' collections zipped with ROWS's rows.
	literal := nodeOf(t, topo, "P.LITERAL.TWO")
	if len(literal.Reads) > 0 || len(literal.Zips) != 1 || literal.Zips[0].Dir() != PartnerDir("P.LITERAL.TWO", "P.ROWS", "gss", 1) {
		t.Errorf("LITERAL's TWO reads %v and zips %v, want only its element of gss", literal.Reads, literal.Zips)
	}
}
