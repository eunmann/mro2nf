package cg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/syntax"
)

// TestForkElementKeys: GEN's post writes one fork element per map key, the
// ordinals in mrp's fork order, each key, whatever its characters, round
// tripping to its instance. The keys, the order and every fork's _args are
// those of a real mrp run of map_fork_upstream with GEN's map replaced by
// these keys (DBL's forks in _finalstate order, each fork's split/_args).
func TestForkElementKeys(t *testing.T) {
	f := loadFixture(t, "map_fork_upstream")

	gen := f.outs("MFU.GEN", nil, `{"m":{"a\tb":1,"line\nbreak":2,"x,y":3,"q\"uote":4,"ünï😀":5,"'single'":6,"Z":7,"a/b":8}}`)
	forks := f.post(gen)

	mrp := []struct {
		key string
		v   int
	}{
		{"'single'", 6},
		{"Z", 7},
		{"a\tb", 1},
		{"a/b", 8},
		{"line\nbreak", 2},
		{"q\"uote", 4},
		{"x,y", 3},
		{"ünï😀", 5},
	}

	elems := elementItems(t, forks, "MFU.DBL")
	if len(elems) != len(mrp) {
		t.Fatalf("GEN posted %d forks of DBL, mrp ran %d", len(elems), len(mrp))
	}

	for i, want := range mrp {
		if name, want := itemName(elems[i]), ordinal(i, len(mrp))+"@"+IndexToken(MapKey(want.key)); name != want {
			t.Errorf("fork %d is named %q, want %q", i, name, want)
		}

		if el := itemElement(t, f.g, elems[i]); el.Fork[0].Index.MapKey() != want.key || el.Position != i {
			t.Errorf("fork %d is key %q at position %d, mrp's is %q", i, el.Fork[0].Index.MapKey(), el.Position, want.key)
		}

		inst, got := f.args("MFU.DBL", elems[i])
		if inst.Fork[0].Index.MapKey() != want.key {
			t.Errorf("fork %d: instance key %q, want %q", i, inst.Fork[0].Index.MapKey(), want.key)
		}

		wantArgs(t, "MFU.DBL "+strconv.Quote(want.key), got, `{"v":`+strconv.Itoa(want.v)+`}`)
	}
}

// TestForkElementLeaves: each fork element of a split over GEN's file
// array holds that element's file and no other, and a PROC instance
// staging only its element reads the file mrp gives that fork
// (map_file_split: mrp's FBS/PROC/fork<i> reads g<i>.txt, i+1 bytes).
func TestForkElementLeaves(t *testing.T) {
	const n = 3

	f := loadFixture(t, "map_file_split")

	gen := stageFileOuts(t, f, n)

	forks := f.post(gen)

	elems := elementItems(t, forks, "FBS.PROC")
	if len(elems) != n {
		t.Fatalf("GEN posted %d forks of PROC, mrp ran %d", len(elems), n)
	}

	for i, dir := range elems {
		want := "g" + strconv.Itoa(i) + ".txt"
		if d := cmp.Diff([]string{want}, stagedLeaves(t, forks, dir)); d != "" {
			t.Errorf("fork %d element leaves (-want +got):\n%s", i, d)
		}

		path := procInput(t, f, forks, dir)
		if b, err := os.ReadFile(path); err != nil || filepath.Base(path) != want || len(b) != i+1 {
			t.Errorf("fork %d reads %s (%d bytes, %v), want %s of %d bytes", i, path, len(b), err, want, i+1)
		}
	}
}

// TestForkElementLeaves2D (#553): an element of a txt[][] is a txt[], so
// each fork element of a split over MAKE.rows holds the files of its row,
// one of a split over the map<txt[]> MAKE.byk those of its key, and each
// partner element of MAKE.cols, which PAIR zips, those of its column, each
// staged, not left as a path into MAKE's task.
func TestForkElementLeaves2D(t *testing.T) {
	f := loadFixture(t, "map_file_2d")

	src := t.TempDir()
	file := func(name string) string {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}

		return p
	}

	raw, err := json.Marshal(map[string]any{
		"rows": [][]string{{file("r0_0.txt"), file("r0_1.txt")}, {file("r1_0.txt")}},
		"cols": [][]string{{file("c0_0.txt"), file("c0_1.txt")}},
		"byk":  map[string][]string{"k0": {file("k0_0.txt"), file("k0_1.txt")}, "k1": {file("k1_0.txt")}},
	})
	if err != nil {
		t.Fatal(err)
	}

	mk := f.outs("MAP_FILE_2D.MAKE", nil, string(raw))
	forks := f.post(mk)

	for root, want := range map[string][][]string{
		"MAP_FILE_2D.ROWS": {{"r0_0.txt", "r0_1.txt"}, {"r1_0.txt"}},
		"MAP_FILE_2D.BYK":  {{"k0_0.txt", "k0_1.txt"}, {"k1_0.txt"}},
		"MAP_FILE_2D.PAIR": {{"r0_0.txt", "r0_1.txt"}, {"r1_0.txt"}},
	} {
		elems := elementItems(t, forks, root)
		if len(elems) != len(want) {
			t.Fatalf("MAKE posted %d forks of %s, mrp ran %d", len(elems), root, len(want))
		}

		for i, dir := range elems {
			if d := cmp.Diff(want[i], stagedLeaves(t, forks, dir)); d != "" {
				t.Errorf("%s fork %d element leaves (-want +got):\n%s", root, i, d)
			}
		}
	}

	cols := partnerItems(t, forks, "MAP_FILE_2D.PAIR", "MAP_FILE_2D.MAKE", "cols")
	if d := cmp.Diff([]string{"c0_0.txt", "c0_1.txt"}, stagedLeaves(t, forks, cols["0"])); d != "" {
		t.Errorf("MAKE.cols partner element 0 leaves (-want +got):\n%s", d)
	}
}

// postBothMRO maps PROC over GEN's files and returns them too, so GEN's
// post writes its outs bundle of them and an element of each.
const postBothMRO = `filetype txt;

stage GEN(
    in  int   n,
    out txt[] files,
    src py    "stages/gen",
)

stage PROC(
    in  txt f,
    out int size,
    src py  "stages/proc",
)

pipeline FBS(
    in  int   n,
    out txt[] files,
    out int[] sizes,
)
{
    call GEN(
        n = self.n,
    )

    map call PROC(
        f = split GEN.files,
    )

    return (
        files = GEN.files,
        sizes = PROC.size,
    )
}

call FBS(
    n = 3,
)
`

// TestForkElementNamesItsOutsFile (#623): a file of an output that GEN's
// post writes as an outs bundle and that its fork elements hold lies in
// the outs bundle alone, each element naming its file by reference there,
// so an object-store work dir uploads it once; a PROC instance staging its
// element and the file it names reads the file mrp gives its fork.
func TestForkElementNamesItsOutsFile(t *testing.T) {
	const n = 3

	mro := filepath.Join(t.TempDir(), "pipeline.mro")
	if err := os.WriteFile(mro, []byte(postBothMRO), 0o644); err != nil {
		t.Fatal(err)
	}

	g, err := Load(mro, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{t: t, g: g, mro: mro, dir: t.TempDir()}
	forks := f.post(stageFileOuts(t, f, n))

	if d := cmp.Diff([]string{"g0.txt", "g1.txt", "g2.txt"}, stagedLeaves(t, forks, filepath.Join(filepath.Dir(forks), "outs", "files"))); d != "" {
		t.Errorf("GEN's outs bundle of files (-want +got):\n%s", d)
	}

	for i, dir := range elementItems(t, forks, "FBS.PROC") {
		if _, err := os.Lstat(filepath.Join(dir, "f")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("fork %d element holds files (%v), want its file named in GEN's outs", i, err)
		}

		if refs := elementRefs(t, forks, dir); len(refs) != 1 || filepath.Dir(filepath.Dir(refs[0])) != filepath.Join(filepath.Dir(forks), "outs", "files") {
			t.Errorf("fork %d element names %v, want one file of GEN's outs bundle of files", i, refs)
		}

		want := "g" + strconv.Itoa(i) + ".txt"
		if path := procInput(t, f, forks, dir); filepath.Base(path) != want {
			t.Errorf("fork %d reads %s, want %s", i, path, want)
		}
	}
}

// elementRefs are the ordinal dirs of the files the element dir, an item
// a post wrote below forks, names by reference, as the post's fork refs
// record them and the driver resolves them: here, where the post wrote
// them.
func elementRefs(t *testing.T, forks, dir string) []string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(filepath.Dir(forks), "fork_refs"))
	if err != nil {
		t.Fatal(err)
	}

	item := filepath.Base(filepath.Dir(dir)) + "/" + filepath.Base(dir)

	var out []string

	for rec := range strings.SplitSeq(string(raw), " ") {
		if f := strings.Split(rec, "\t"); len(f) == 3 && f[0] == item {
			out = append(out, filepath.Join(f[1], f[2]))
		}
	}

	return out
}

// stagedLeaves are the names of the files the bundle at dir, written into
// forks or beside it, holds or names by reference, sorted.
func stagedLeaves(t *testing.T, forks, dir string) []string {
	t.Helper()

	got := leafNames(t, dir)

	for _, ordinal := range elementRefs(t, forks, dir) {
		got = append(got, leafNames(t, filepath.Dir(filepath.Dir(ordinal)), filepath.Base(ordinal))...)
	}

	got = slices.DeleteFunc(got, func(n string) bool { return n == ".mre-origin" })
	slices.Sort(got)

	return got
}

// stageFileOuts stages FBS.GEN's outs as mrp's GEN writes them: n files,
// g<i>.txt of i+1 bytes.
func stageFileOuts(t *testing.T, f *fixture, n int) string {
	t.Helper()

	src := t.TempDir()
	files := make([]string, 0, n)

	for i := range n {
		p := filepath.Join(src, "g"+strconv.Itoa(i)+".txt")
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), i+1), 0o644); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	raw, err := json.Marshal(map[string][]string{"files": files})
	if err != nil {
		t.Fatal(err)
	}

	gen := f.next("outs")
	if err := writeOuts(gen, json.RawMessage(raw), f.g, "GEN"); err != nil {
		t.Fatal(err)
	}

	if err := writeInstance(gen, Instance{Node: "FBS.GEN"}, ""); err != nil {
		t.Fatal(err)
	}

	return gen
}

// procInput is the file a PROC instance staging only the fork element at
// dir, which a post wrote into forks, and the files it names by reference
// is given.
func procInput(t *testing.T, f *fixture, forks, dir string) string {
	t.Helper()

	ordinals := elementRefs(t, forks, dir)

	bundles := make([]string, 0, 1+len(ordinals))
	bundles = append(bundles, dir)

	for _, ordinal := range ordinals {
		bundles = append(bundles, filepath.Dir(filepath.Dir(ordinal)))
	}

	staged, err := shim.NewStaged(bundles...)
	if err != nil {
		t.Fatal(err)
	}

	refs, err := staged.Leaves()
	if err != nil {
		t.Fatal(err)
	}

	_, args, err := f.g.WriteArgs(ArgsSpec{Node: "FBS.PROC", In: []string{dir}, Refs: refs, Out: f.next("args")})
	if err != nil {
		t.Fatal(err)
	}

	var path string
	if err := json.Unmarshal(args["f"], &path); err != nil {
		t.Fatal(err)
	}

	return path
}

// leafNames lists the files staged below a bundle's files dir, or only
// below its ordinal dirs ordinals, none where it has none.
func leafNames(t *testing.T, dir string, ordinals ...string) []string {
	t.Helper()

	if len(ordinals) == 0 {
		ordinals = []string{""}
	}

	var out []string

	for _, d := range ordinals {
		err := filepath.WalkDir(filepath.Join(dir, "f", d), func(_ string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				out = append(out, e.Name())
			}

			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}

	return out
}

// TestEntryForks: the entry posts the forks the call graph fixes, a map
// call over a literal array, and an instance staging one resolves its
// split from the graph (struct_proj: mrp's PP/MAKE/fork1 gets n = 2).
func TestEntryForks(t *testing.T) {
	f := loadFixture(t, "struct_proj")

	forks := f.next("forks")
	if err := f.g.PostEntry(forks); err != nil {
		t.Fatal(err)
	}

	elems := elementItems(t, forks, "PP.MAKE")
	if len(elems) != 3 {
		t.Fatalf("entry posted %d forks of MAKE, mrp ran 3", len(elems))
	}

	if shim.IsBundle(elems[1]) {
		t.Error("an entry fork element carries a value")
	}

	_, got := f.args("PP.MAKE", elems[1])
	wantArgs(t, "PP.MAKE fork1", got, `{"n":2}`)
}

// TestNestedEntryForkNames: a fork nested in an outer map call the entry
// also fixes is named by the outer fork's ordinal, then its own
// (fork_indep_call: SUB maps over [[1,2],[3]] inside OUTER, so mrp runs
// SUB's forks 0 and 1 under OUTER's fork 0 and fork 0 under OUTER's 1).
func TestNestedEntryForkNames(t *testing.T) {
	f := loadFixture(t, "fork_indep_call")

	forks := f.next("forks")
	if err := f.g.PostEntry(forks); err != nil {
		t.Fatal(err)
	}

	dirs := elementItems(t, forks, "TOP.OUTER.SUB")

	names := make([]string, 0, len(dirs))
	for _, d := range dirs {
		names = append(names, filepath.Base(d))
	}

	if d := cmp.Diff([]string{"0000.0000", "0000.0001", "0001.0000"}, names); d != "" {
		t.Errorf("SUB fork names (-want +got):\n%s", d)
	}
}

// TestForkRecordRoundTrip: a fork record keeps every key byte, so no key
// needs escaping on the way to the instance.
func TestForkRecordRoundTrip(t *testing.T) {
	f := loadFixture(t, "map_fork_upstream")

	for _, key := range []string{"a\tb", "line\nbreak", "x,y", `q"uote`, `back\slash`, "ünï😀", "", "\x00nul"} {
		dir := f.next("fork")

		want := Element{Fork: Fork{f.part("MFU.DBL", MapKey(key))}, Lens: []int{4}, Position: 3}
		if err := fileio.WriteJSON(filepath.Join(dir, elementFile), want.encode()); err != nil {
			t.Fatal(err)
		}

		got, err := f.g.ReadElement(dir)
		if err != nil {
			t.Fatal(err)
		}

		if got.Fork.String() != want.Fork.String() || got.Position != want.Position || got.Fork[0].Index.MapKey() != key ||
			!slices.Equal(got.Lens, want.Lens) {
			t.Errorf("key %q round-trips to %s of %v at %d", key, got.Fork, got.Lens, got.Position)
		}
	}
}

// TestPostCountsForksFromTheSource: a post writes the forks of each root
// its stage's outs size, counted from the root's compiled source as mrp
// counts them (#595). MAKE sizes B, which maps over A's outs, from its own
// xs and m, and writes them as records only, since A's outs hold their
// elements (map_chain_runtime). A gate sizes a split of a gated literal
// under an outer map call, two forks per outer fork with the gate off and
// none with it on (rt_gate_split_nested's O_LIT).
func TestPostCountsForksFromTheSource(t *testing.T) {
	chain := loadFixture(t, "map_chain_runtime")
	forks := chain.post(chain.outs("MCR.MAKE", nil, `{"xs":[10,20,30],"m":{"b":2,"a":1}}`))

	for dir, want := range map[string]int{
		"MCR.A": 3, "MCR.MA": 2, BareDir("MCR.B"): 3, BareDir("MCR.MB"): 2,
		"MCR.B": 0, "MCR.MB": 0, BareDir("MCR.A"): 0, BareDir("MCR.MA"): 0,
	} {
		if got := len(elementItems(t, forks, dir)); got != want {
			t.Errorf("MAKE's post wrote %d forks in %s, want %d", got, dir, want)
		}
	}

	nested := loadFixture(t, "rt_gate_split_nested")

	for off, want := range map[string]int{"false": 4, "true": 0} {
		forks := nested.post(nested.outs("TOP.G_ON", nil, `{"off":`+off+`}`))
		if got := len(elementItems(t, forks, BareDir("TOP.O_LIT.USE"))); got != want {
			t.Errorf("gate off=%s: G_ON's post wrote %d forks of TOP.O_LIT.USE, want %d", off, got, want)
		}
	}
}

// TestPostReadsTheGateItsCountsEvaluate (#661): KEYS's post writes the
// forks of CONSUME_RUN, which splits the return of RUN, a sub-pipeline
// ON.off gates. Counting them evaluates the gate, as mrp's
// getDisabledSource does (core/fork.go:1356), so the post reads ON's outs
// from what its task staged, and no other node's. A CONSUME_RUN instance
// staging the gate and only its own WORK fork's outs resolves the element
// of the gated merge mrp gives it (TOP/CONSUME_RUN/fork1: x = 20).
func TestPostReadsTheGateItsCountsEvaluate(t *testing.T) {
	f := loadFixture(t, "gated_sub_map")

	on := f.outs("TOP.ON", nil, `{"off":false}`)
	spec := postedSpec(t, f.g, f.outs("TOP.RUN.KEYS", nil, `{"xs":[1,2]}`), f.next("forks"))
	spec.Args = ArgsSpec{In: []string{on}}

	if err := f.g.Post(spec); err != nil {
		t.Fatal(err)
	}

	elems := elementItems(t, spec.Forks, BareDir("TOP.CONSUME_RUN"))
	if len(elems) != 2 {
		t.Fatalf("KEYS's post wrote %d forks of CONSUME_RUN, want 2", len(elems))
	}

	work := f.outs("TOP.RUN.WORK", Fork{f.part("TOP.RUN.WORK", ArrayIndex(1))}, `{"y":20}`)
	_, got := f.args("TOP.CONSUME_RUN", elems[1], on, work)
	wantArgs(t, "TOP.CONSUME_RUN fork1", got, `{"x":20}`)

	for node, want := range map[string][]string{"TOP.RUN.KEYS": {"TOP.ON"}, "TOP.SKIP.KEYS": {"TOP.OFF"}, "TOP.ON": nil, "TOP.RUN.WORK": nil} {
		if diff := cmp.Diff(want, f.g.postGates(node)); diff != "" {
			t.Errorf("gates %s's post reads (-want +got):\n%s", node, diff)
		}
	}
}

// TestPostFailsUnderAnOuterForkItDoesNotHold (#602): SRC feeds USE, whose
// forks vary with OUTER, a map call SRC is not forked on. Each instance of
// SRC holds only its own outs, so its post fails at the first fork of OUTER
// whose element another instance's outs hold, as mrp fails resolving USE's
// forks, rather than write USE's forks under every fork of OUTER from every
// instance of SRC.
func TestPostFailsUnderAnOuterForkItDoesNotHold(t *testing.T) {
	f := loadFixture(t, "post_outer_fork")

	for i := range 2 {
		outs := f.outs("TOP.INNER.SRC", Fork{f.part("TOP.INNER", ArrayIndex(i))}, `{"xs":[1,2,3]}`)

		err := f.g.Post(postedSpec(t, f.g, outs, f.next("forks")))
		if !errors.Is(err, ErrNotStaged) {
			t.Errorf("post of SRC at INNER fork %d: %v, want %v", i, err, ErrNotStaged)
		}
	}
}

// TestSplitOfABareReference: a split whose source is a bare reference, which
// tells no kind of collection, is read as elements of the type its reader
// takes, a string, a file and an array alike.
func TestSplitOfABareReference(t *testing.T) {
	g := loadFixture(t, "gated_split_source").g

	for call, want := range map[string]string{"NAMES": "string", "FILES": "txt[]", "KEYED": "txt"} {
		st, err := g.Stage("GATED_SPLIT_SOURCE." + call)
		if err != nil {
			t.Fatal(err)
		}

		var got []string

		for _, b := range g.typedBindings(st) {
			g.elementSplits(st, b.exp, func(sp *syntax.SplitExp) {
				typ, err := g.readAs(st, sp)
				if err != nil {
					t.Fatal(err)
				}

				got = append(got, typeName(typ))
			})
		}

		if d := cmp.Diff([]string{want}, got); d != "" {
			t.Errorf("types %s's elements are read as (-want +got):\n%s", call, d)
		}
	}
}

// TestReadOfAGatedChain: SUM, mapped over what KEEP returns, has KEEP's
// forks, so the rows' stage posts them and their count, by which a stage that
// gathers SUM's numbers them where a gate disables both. A fork of SUM the
// gate leaves on fails before its stage runs, as mrp loses what it returns.
func TestReadOfAGatedChain(t *testing.T) {
	const sum = "GATED_ROW_CHAIN.ROW.SUM"

	f := loadFixture(t, "gated_row_chain")

	st, err := f.g.Stage("GATED_ROW_CHAIN.READ")
	if err != nil {
		t.Fatal(err)
	}

	if reads := f.g.nodeReads(st); !slices.ContainsFunc(reads, func(r Read) bool { return r.Node == CountNode(sum) }) {
		t.Errorf("READ reads no count of %s: %+v", sum, reads)
	}

	const rows = `"rows":[{"a":1,"b":2},{}]`

	forks := f.post(f.outs("GATED_ROW_CHAIN.GATE", nil, `{"off":false,`+rows+`}`))

	items := elementItems(t, forks, BareDir(sum))
	if len(items) != 2 {
		t.Fatalf("GATE's post wrote %d forks of SUM, want 2", len(items))
	}

	for off, want := range map[string]error{"true": nil, "false": ErrShapeUnsupported} {
		gate := f.outs("GATED_ROW_CHAIN.GATE", nil, `{"off":`+off+`,`+rows+`}`)
		spec := withItems(ArgsSpec{Node: sum, Out: f.next("args")}, items[0], gate)

		if in, _, err := f.g.WriteArgs(spec); !errors.Is(err, want) || in.Disabled != (want == nil) {
			t.Errorf("SUM with its gate %s: disabled %v, %v, want %v", off, in.Disabled, err, want)
		}
	}
}

// TestPostOfAGatedSiblingRow: of a call a gate can disable, each instance of
// the mapped stage whose outs are its rows writes the forks of its own row
// alone, each row's by one instance; and a fork the gate leaves on fails
// before its stage runs, as mrp fails resolving its forks.
func TestPostOfAGatedSiblingRow(t *testing.T) {
	const stage, use = "GATED_SIBLING_ROWS.ROWS", "GATED_SIBLING_ROWS.ROW.USE"

	f := loadFixture(t, "gated_sibling_rows")
	rows := []int{2, 0, 3}
	files := t.TempDir()

	wrote := make([][]string, len(rows))
	forks := make([]string, len(rows))

	for i, n := range rows {
		names := make([]string, n)
		for j := range names {
			names[j] = strconv.Quote(writeFileOf(t, filepath.Join(files, fmt.Sprintf("%d_%d.txt", i, j)), "x"))
		}

		outs := f.outs(stage, Fork{f.part(stage, ArrayIndex(i))}, `{"fs":[`+strings.Join(names, ",")+`]}`)
		forks[i] = f.post(outs)
		wrote[i] = itemNames(elementItems(t, forks[i], use))
	}

	want := [][]string{{"0000.0000", "0000.0001"}, {}, {"0002.0000", "0002.0001", "0002.0002"}}
	if d := cmp.Diff(want, wrote); d != "" {
		t.Errorf("USE's forks each instance of ROWS writes (-want +got):\n%s", d)
	}

	for off, want := range map[string]error{"true": nil, "false": errShape} {
		gate := f.outs("GATED_SIBLING_ROWS.GATE", nil, `{"off":`+off+`}`)
		spec := withItems(ArgsSpec{Node: use, Out: f.next("args")}, append(elementItems(t, forks[0], use)[:1], gate)...)

		if in, _, err := f.g.WriteArgs(spec); !errors.Is(err, want) || in.Disabled != (want == nil) {
			t.Errorf("USE with its gate %s: disabled %v, %v, want %v", off, in.Disabled, err, want)
		}
	}
}
