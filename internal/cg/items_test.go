package cg

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// memberMRO reads members of SRC's struct r by a file, a string, an int and
// a file a string names, and, where whole is set, all of it.
func memberMRO(whole string) string {
	return `filetype txt;
struct In(txt deep, int n,)
struct Rec(txt big, txt none, string name, string token, In sub,)
stage SRC(out Rec r, out Rec[] rs, src py "stages/src",)
stage FILE(in txt f, out int n, src py "stages/f",)
stage TEXT(in string s, in int n, out int n, src py "stages/t",)
stage ALL(in Rec r, out int n, src py "stages/a",)
pipeline P(out txt[] deep,)
{
    call SRC()
    call FILE as BIG(f = SRC.r.big,)
    call FILE as NONE(f = SRC.r.none,)
    call FILE as TOKEN(f = SRC.r.token,)
    call TEXT(s = SRC.r.name, n = SRC.r.sub.n,)
` + whole + `
    return (deep = SRC.rs.sub.deep,)
}
call P()
`
}

// memberFixture loads memberMRO(whole) and posts SRC's outs, whose rs hold
// r's own deep file, returning what it posted and r's files by name.
func memberFixture(t *testing.T, whole string) (*fixture, posted, map[string]string) {
	t.Helper()

	dir := t.TempDir()
	mro := writeFileOf(t, filepath.Join(dir, "pipeline.mro"), memberMRO(whole))

	g, err := Load(mro, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{t: t, g: g, mro: mro, dir: t.TempDir()}
	files := map[string]string{}

	for _, name := range []string{"big", "token", "deep", "other"} {
		files[name] = writeFileOf(t, filepath.Join(dir, name+".txt"), name)
	}

	rec := fmt.Sprintf(`{"big":%q,"none":null,"name":"nm","token":%q,"sub":{"deep":%q,"n":5}}`, files["big"], files["token"], files["deep"])
	outs := f.outs("P.SRC", nil, fmt.Sprintf(`{"r":%s,"rs":[%s]}`, rec, strings.ReplaceAll(rec, files["big"], files["other"])))

	return f, f.postFields(outs), files
}

// TestPostMemberItems: a post writes one item per member a reader reads, a
// bundle holding that member's files alone, or a value record where it holds
// none, a null file among them; and none of the members no reader reads.
func TestPostMemberItems(t *testing.T) {
	_, p, _ := memberFixture(t, "")

	want := map[string][]string{"r.big": {"big.txt"}, "r.token@txt": {"token.txt"}, "rs.sub.deep": {"deep.txt"}}
	if d := cmp.Diff(slices.Sorted(maps.Keys(want)), bundles(t, p.fields)); d != "" {
		t.Errorf("SRC's bundles (-want +got):\n%s", d)
	}

	for item, files := range want {
		if d := cmp.Diff(files, bundleFiles(t, filepath.Join(p.fields, item))); d != "" {
			t.Errorf("%s's files (-want +got):\n%s", item, d)
		}
	}

	if d := cmp.Diff([]string{"r.name", "r.none", "r.sub.n"}, slices.Sorted(maps.Keys(p.values))); d != "" {
		t.Errorf("SRC's value records (-want +got):\n%s", d)
	}
}

// bundleFiles are the names of the files the bundle dir holds itself.
func bundleFiles(t *testing.T, dir string) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "f", "*", "[^.]*"))
	if err != nil {
		t.Fatal(err)
	}

	for i, f := range files {
		files[i] = filepath.Base(f)
	}

	return files
}

// TestMemberItemsShareFiles: a reader of a whole output beside readers of
// its members gets all its files, each written once by the post, the item
// written later naming the earlier's by reference.
func TestMemberItemsShareFiles(t *testing.T) {
	_, p, _ := memberFixture(t, "    call ALL(r = SRC.r,)")

	held := map[string]int{}

	for _, item := range bundles(t, p.fields) {
		for _, file := range bundleFiles(t, filepath.Join(p.fields, item)) {
			held[file]++
		}
	}

	if d := cmp.Diff(map[string]int{"big.txt": 1, "deep.txt": 1, "token.txt": 1}, held); d != "" {
		t.Errorf("the files of SRC's bundles (-want +got):\n%s", d)
	}

	refs := readFile(t, filepath.Join(filepath.Dir(p.fields), "outs_refs"))
	for _, item := range []string{"r.big", "rs.sub.deep"} {
		if !strings.Contains(refs, item) {
			t.Errorf("no bundle names a file of %s by reference: %s", item, refs)
		}
	}
}

// TestMemberArgs: a task given the one item it reads resolves the _args mrp
// gives it, a string's file taken as a file, and one given another member's
// item alone fails, naming no missing value null.
func TestMemberArgs(t *testing.T) {
	f, p, _ := memberFixture(t, "")
	item := func(name string) string { return filepath.Join(p.fields, name) }

	for node, name := range map[string]string{"P.BIG": "r.big", "P.TOKEN": "r.token@txt"} {
		_, args := f.args(node, item(name))
		if want := strings.TrimSuffix(strings.TrimPrefix(name, "r."), "@txt") + `.txt"}`; !strings.HasSuffix(args, want) {
			t.Errorf("%s's args %s, want its file %s", node, args, want)
		}
	}

	_, args := f.args("P.TEXT", p.values["r.name"], p.values["r.sub.n"])
	wantArgs(t, "P.TEXT", args, `{"n":5,"s":"nm"}`)

	_, args = f.args("P.NONE", p.values["r.none"])
	wantArgs(t, "P.NONE", args, `{"f":null}`)

	for _, given := range [][]string{{item("rs.sub.deep")}, {p.values["r.name"]}} {
		if _, _, err := f.g.WriteArgs(withItems(ArgsSpec{Node: "P.BIG", Out: f.next("args")}, given...)); !errors.Is(err, ErrNotStaged) {
			t.Errorf("BIG given %v: %v, want %v", given, err, ErrNotStaged)
		}
	}
}

// narrowMRO reads SRC's struct r, and SRC itself, as structs that lack files
// of theirs and name the rest in another order, Slim's members being members.
func narrowMRO(members string) string {
	return `filetype txt;
struct Rec(txt big, string name, int a,)
struct Slim(` + members + `)
struct Call(int z, string b,)
stage SRC(out Rec r, out txt f, out string b, out int z, src py "stages/src",)
stage SLIM(in Slim s, out int n, src py "stages/s",)
stage CALL(in Call c, out int n, src py "stages/c",)
pipeline P(out int n,)
{
    call SRC()
    call SLIM(s = SRC.r,)
    call CALL(c = SRC,)
    return (n = SLIM.n,)
}
call P()
`
}

// TestNarrowerStructArgs: a reader taking a struct output, or a whole call,
// as a struct that lacks a file of it gets the _args it would get over all
// of the outs, in the member order Martian gives them, from items without
// that file.
func TestNarrowerStructArgs(t *testing.T) {
	dir := t.TempDir()
	mro := writeFileOf(t, filepath.Join(dir, "pipeline.mro"), narrowMRO("int a, string name,"))

	g, err := Load(mro, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{t: t, g: g, mro: mro, dir: t.TempDir()}
	file := writeFileOf(t, filepath.Join(dir, "big.txt"), "big")
	outs := f.outs("P.SRC", nil, fmt.Sprintf(`{"r":{"big":%q,"name":"nm","a":1},"f":%q,"b":"b","z":2}`, file, file))
	p := f.postFields(outs)

	if got := bundles(t, p.fields); len(got) != 0 {
		t.Errorf("SRC posts the bundles %v, want no file", got)
	}

	for node, want := range map[string]string{
		"P.SLIM": `{"s":{"a":1,"name":"nm"}}`,
		"P.CALL": `{"c":{"b":"b","z":2}}`,
	} {
		_, whole := f.args(node, outs)
		wantArgs(t, node+" over the outs", whole, want)

		_, args := f.args(node, slices.Collect(maps.Values(p.values))...)
		wantArgs(t, node+" over the items", args, want)
	}
}

// srcDigest is the digest of the node P.SRC of mro.
func srcDigest(t *testing.T, mro string) string {
	t.Helper()

	for _, n := range planOf(t, mro).Nodes {
		if n.Fqid == "P.SRC" {
			return n.Digest
		}
	}

	t.Fatal("no node P.SRC")

	return ""
}

// TestPlanDigestKeepsOverValues: a reader's struct that loses or gains a
// member without files leaves the stage it reads cached, whose items hold
// it either way, and one that gains a file re-runs it.
func TestPlanDigestKeepsOverValues(t *testing.T) {
	base := srcDigest(t, narrowMRO("int a, string name,"))

	if srcDigest(t, narrowMRO("int a,")) != base {
		t.Error("SRC's digest changes with a value its reader leaves")
	}

	if srcDigest(t, narrowMRO("int a, string name, txt big,")) == base {
		t.Error("SRC's digest stays over a file its reader gains")
	}
}

// TestPlanDigestKeysOnMemberReads: a stage's digest holds which members its
// readers read, so a re-transpile whose readers read others re-runs it: the
// bundle a -resume would reuse lacks them.
func TestPlanDigestKeysOnMemberReads(t *testing.T) {
	base := srcDigest(t, memberMRO(""))

	for name, mro := range map[string]string{
		"a whole read":    memberMRO("    call ALL(r = SRC.r,)"),
		"another member":  strings.Replace(memberMRO(""), "SRC.rs.sub.deep", "SRC.rs.big", 1),
		"a string's text": strings.Replace(memberMRO(""), "call FILE as TOKEN(f = SRC.r.token,)", "call TEXT as TOKEN(s = SRC.r.token, n = 1,)", 1),
	} {
		if srcDigest(t, mro) == base {
			t.Errorf("%s: SRC's digest stays", name)
		}
	}
}

// TestReadsByItem: a reader that takes one member of a node at its own fork
// and another at every fork reads each at its own instances, and one read
// covers another only item by item. Items a literal reads at one element each
// are read at the fork of that element alone.
func TestReadsByItem(t *testing.T) {
	f := loadFixture(t, "item_patterns")

	topo, err := f.g.Topology()
	if err != nil {
		t.Fatal(err)
	}

	reads := map[string][]Read{}
	for _, n := range topo.Nodes {
		reads[n.Fqid] = n.Reads
	}

	got := reads["ITEM_PATTERNS.USE"]
	aligned := []ReadPattern{{Align: map[string]string{"ITEM_PATTERNS.MK": "ITEM_PATTERNS.USE"}}}
	want := []Read{
		{Node: "ITEM_PATTERNS.MK", Fields: []string{"big"}, Patterns: aligned},
		{Node: "ITEM_PATTERNS.MK", Fields: []string{"name", "rec.name"}},
	}

	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("USE's reads (-want +got):\n%s", d)
	}

	at := func(ord int) []ReadPattern {
		return []ReadPattern{{When: map[string][]int{"ITEM_PATTERNS.ROWS": {ord}}}}
	}
	rows := []Read{
		{Node: "ITEM_PATTERNS.ONE", Fields: []string{"name"}, Patterns: at(0)},
		{Node: "ITEM_PATTERNS.ONE", Fields: []string{"rec.name"}, Patterns: at(1)},
	}
	rows[0].Patterns[0].Align = map[string]string{"ITEM_PATTERNS.ONE": "ITEM_PATTERNS.ROWS"}

	if d := cmp.Diff(rows, reads["ITEM_PATTERNS.ROWS"]); d != "" {
		t.Errorf("ROWS's reads (-want +got):\n%s", d)
	}

	sh := shape{roots: map[string][]string{"ITEM_PATTERNS.MK": {"ITEM_PATTERNS.MK"}}}
	all := []Read{{Node: "ITEM_PATTERNS.MK", Fields: []string{"big", "name", "rec.name"}}}

	if !readsCovered(all, want, sh) {
		t.Error("every instance's items do not cover one's")
	}

	if readsCovered(want, all, sh) || readsCovered(want[1:], want, sh) {
		t.Error("a read is covered by one of fewer instances or items")
	}

	if d := cmp.Diff(all, mergeReads(want, all, sh)); d != "" {
		t.Errorf("merged reads (-want +got):\n%s", d)
	}
}
