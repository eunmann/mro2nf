package cg

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// The expected _args below are those mrp wrote for the zip_runtime,
// zip_runtime_map and zip_literal fixtures
// (ZIP_RUNTIME/<call>/forkN/split/_args and likewise), run as the e2e
// harness runs mrp.

// TestZipShortSourceReadsNull: SHORT forks over THREE.xs, its first split,
// and reads TWO.xs at the same index, null past its end.
func TestZipShortSourceReadsNull(t *testing.T) {
	f := loadFixture(t, "zip_runtime")

	three := f.outs("ZIP_RUNTIME.THREE", nil, `{"xs":[1,2,3]}`)
	two := f.outs("ZIP_RUNTIME.TWO", nil, `{"xs":[10,20]}`)

	elems := elementItems(t, f.post(three), "ZIP_RUNTIME.SHORT")
	if len(elems) != 3 {
		t.Fatalf("THREE posted %d forks of SHORT, mrp ran 3", len(elems))
	}

	var log bytes.Buffer

	_, args, err := f.g.WriteArgs(withItems(ArgsSpec{Node: "ZIP_RUNTIME.SHORT", Out: f.next("args"), Log: &log}, elems[2], two))
	if err != nil {
		t.Fatal(err)
	}

	wantArgs(t, "ZIP_RUNTIME.SHORT fork2", compactArgs(t, args), `{"a":3,"b":null}`)

	if !strings.Contains(log.String(), "parameter b") || !strings.Contains(log.String(), "array index 2 >= 2") {
		t.Errorf("log %q does not report b's missing element, as mrp logs it", log.String())
	}
}

// TestZipForksFromFirstSplit: ORDER binds b = split TWO.xs before a = split
// THREE.xs, so TWO's post, not THREE's, writes its two forks.
func TestZipForksFromFirstSplit(t *testing.T) {
	f := loadFixture(t, "zip_runtime")

	three := f.outs("ZIP_RUNTIME.THREE", nil, `{"xs":[1,2,3]}`)
	two := f.outs("ZIP_RUNTIME.TWO", nil, `{"xs":[10,20]}`)

	if n := len(elementItems(t, f.post(three), "ZIP_RUNTIME.ORDER")); n != 0 {
		t.Errorf("THREE posted %d forks of ORDER; mrp forks it over TWO.xs", n)
	}

	elems := elementItems(t, f.post(two), "ZIP_RUNTIME.ORDER")
	if len(elems) != 2 {
		t.Fatalf("TWO posted %d forks of ORDER, mrp ran 2", len(elems))
	}

	_, got := f.args("ZIP_RUNTIME.ORDER", elems[1], three)
	wantArgs(t, "ZIP_RUNTIME.ORDER fork1", got, `{"a":2,"b":20}`)
}

// TestZipNullSource: a null master source forks NULL_MASTER zero times, and
// a null other source reads null at every fork of NULL_OTHER.
func TestZipNullSource(t *testing.T) {
	f := loadFixture(t, "zip_runtime")

	none := f.outs("ZIP_RUNTIME.NONE", nil, `{"xs":null}`)
	two := f.outs("ZIP_RUNTIME.TWO", nil, `{"xs":[10,20]}`)

	if n := len(elementItems(t, f.post(none), "ZIP_RUNTIME.NULL_MASTER")); n != 0 {
		t.Errorf("NONE posted %d forks of NULL_MASTER, mrp ran none", n)
	}

	elems := elementItems(t, f.post(two), "ZIP_RUNTIME.NULL_OTHER")
	if len(elems) != 2 {
		t.Fatalf("TWO posted %d forks of NULL_OTHER, mrp ran 2", len(elems))
	}

	_, got := f.args("ZIP_RUNTIME.NULL_OTHER", elems[0], none)
	wantArgs(t, "ZIP_RUNTIME.NULL_OTHER fork0", got, `{"a":10,"b":null}`)
}

// TestZipLiteralMaster: a split over a literal fixes the forks of SHORT and
// of INNER_SHORT, and TWO.xs reads null past its end, also inside the
// sub-pipeline, whose map call splits the literal's element again.
func TestZipLiteralMaster(t *testing.T) {
	f := loadFixture(t, "zip_literal")

	entry := f.next("entry")
	if err := f.g.PostEntry(entry); err != nil {
		t.Fatal(err)
	}

	two := f.outs("ZIP_LITERAL.TWO", nil, `{"xs":[1,2]}`)

	short := elementItems(t, entry, "ZIP_LITERAL.SHORT")
	if len(short) != 3 {
		t.Fatalf("the entry posted %d forks of SHORT, mrp ran 3", len(short))
	}

	_, got := f.args("ZIP_LITERAL.SHORT", short[2], two)
	wantArgs(t, "ZIP_LITERAL.SHORT fork2", got, `{"a":null,"b":30}`)

	outer := elementItems(t, entry, "ZIP_LITERAL.INNER_SHORT")
	inner := elementItems(t, entry, "ZIP_LITERAL.INNER_SHORT.PAIR")

	if len(outer) != 3 || len(inner) != 5 {
		t.Fatalf("the entry posted %d forks of INNER_SHORT and %d of its PAIR; mrp ran 3 and 5", len(outer), len(inner))
	}

	_, got = f.args("ZIP_LITERAL.INNER_SHORT.PAIR", outer[2], filepath.Join(filepath.Dir(inner[0]), "0002.0000"), two)
	wantArgs(t, "ZIP_LITERAL.INNER_SHORT.PAIR fork2_fork0", got, `{"a":null,"b":40}`)
}

// partnerItems are the partner element items of node's output over root
// that node's post wrote into forks, by name.
func partnerItems(t *testing.T, forks, root, node, output string) map[string]string {
	t.Helper()

	out := map[string]string{}
	for _, it := range memberItems(t, forks, PartnerDir(root, node, output, 0)) {
		out[itemName(it)] = it
	}

	return out
}

// memberItems are the element items written into forks of dir, a root or a
// partner dir, whichever members of them their one reader takes (Elements).
func memberItems(t *testing.T, forks, dir string) []string {
	t.Helper()

	items, err := filepath.Glob(filepath.Join(forks, dir+someMembers+"*", "*"))
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(forkValues(forks))
	if err != nil {
		t.Fatal(err)
	}

	for rec := range strings.FieldsSeq(string(raw)) {
		if strings.HasPrefix(rec, dir+someMembers) {
			items = append(items, rec)
		}
	}

	return append(items, elementItems(t, forks, dir)...)
}

// TestZipPartnerElements: a zipped split over another stage's output is
// served by that stage's partner element at the fork's index, so an
// instance stages one element of it: TWO's element at SHORT's index 1, and
// past TWO's end its absent record, which reads null and logs the missing
// element as mrp does. A null source's absent record reads null.
func TestZipPartnerElements(t *testing.T) {
	f := loadFixture(t, "zip_runtime")

	three := f.outs("ZIP_RUNTIME.THREE", nil, `{"xs":[1,2,3]}`)
	two := f.outs("ZIP_RUNTIME.TWO", nil, `{"xs":[10,20]}`)
	none := f.outs("ZIP_RUNTIME.NONE", nil, `{"xs":null}`)

	short := elementItems(t, f.post(three), "ZIP_RUNTIME.SHORT")
	twos := partnerItems(t, f.post(two), "ZIP_RUNTIME.SHORT", "ZIP_RUNTIME.TWO", "xs")

	if d := cmp.Diff([]string{"0", "1", AbsentName}, slices.Sorted(maps.Keys(twos))); d != "" {
		t.Errorf("TWO's partner elements of SHORT (-want +got):\n%s", d)
	}

	_, got := f.args("ZIP_RUNTIME.SHORT", short[1], twos["1"])
	wantArgs(t, "ZIP_RUNTIME.SHORT fork1", got, `{"a":2,"b":20}`)

	var log bytes.Buffer

	_, args, err := f.g.WriteArgs(withItems(ArgsSpec{Node: "ZIP_RUNTIME.SHORT", Out: f.next("args"), Log: &log}, short[2], twos[AbsentName]))
	if err != nil {
		t.Fatal(err)
	}

	wantArgs(t, "ZIP_RUNTIME.SHORT fork2", compactArgs(t, args), `{"a":3,"b":null}`)

	if !strings.Contains(log.String(), "parameter b") {
		t.Errorf("log %q does not report b's missing element, as mrp logs it", log.String())
	}

	other := elementItems(t, f.post(two), "ZIP_RUNTIME.NULL_OTHER")
	nones := partnerItems(t, f.post(none), "ZIP_RUNTIME.NULL_OTHER", "ZIP_RUNTIME.NONE", "xs")

	if len(nones) != 1 {
		t.Fatalf("NONE wrote %d partner dirs for its null xs, want its absent record alone", len(nones))
	}

	_, got = f.args("ZIP_RUNTIME.NULL_OTHER", other[0], nones[AbsentName])
	wantArgs(t, "ZIP_RUNTIME.NULL_OTHER fork0", got, `{"a":10,"b":null}`)
}

// TestZipPartnerNotStagedFails: an instance that stages neither the
// partner element nor the other stage's outs fails, never reads null.
func TestZipPartnerNotStagedFails(t *testing.T) {
	f := loadFixture(t, "zip_runtime")

	three := f.outs("ZIP_RUNTIME.THREE", nil, `{"xs":[1,2,3]}`)
	short := elementItems(t, f.post(three), "ZIP_RUNTIME.SHORT")

	_, _, err := f.g.WriteArgs(withItems(ArgsSpec{Node: "ZIP_RUNTIME.SHORT", Out: f.next("args")}, short[0]))
	if !errors.Is(err, ErrNotStaged) {
		t.Errorf("WriteArgs = %v, want %v", err, ErrNotStaged)
	}
}

// TestZipPartnerUnderLiteralMaster: a literal fixes INNER_LONG's forks, so
// FOUR.xs is a partner there, also inside the sub-pipeline's map call (mrp
// INNER_LONG/PAIR/fork1: a = 2, b = 30).
func TestZipPartnerUnderLiteralMaster(t *testing.T) {
	f := loadFixture(t, "zip_literal")

	entry := f.next("entry")
	if err := f.g.PostEntry(entry); err != nil {
		t.Fatal(err)
	}

	four := f.outs("ZIP_LITERAL.FOUR", nil, `{"xs":[1,2,3,4]}`)
	fours := partnerItems(t, f.post(four), "ZIP_LITERAL.INNER_LONG", "ZIP_LITERAL.FOUR", "xs")

	outer := elementItems(t, entry, "ZIP_LITERAL.INNER_LONG")
	inner := filepath.Join(entry, "ZIP_LITERAL.INNER_LONG.PAIR", "0001.0000")

	_, got := f.args("ZIP_LITERAL.INNER_LONG.PAIR", outer[1], inner, fours["1"])
	wantArgs(t, "ZIP_LITERAL.INNER_LONG.PAIR fork1", got, `{"a":2,"b":30}`)
}

// TestZipPartnerOfOtherLength: a partner's elements are its own output's,
// whatever the length of the literal that fixes the root's forks: TWO.xs
// is shorter than SHORT's three and FOUR.xs longer, and neither post fails
// on it, as core's known-length check (expandForkFromObj) would, since mrp
// reads each element by index (ZIP_LITERAL/SHORT/fork2: a = null, b = 30).
func TestZipPartnerOfOtherLength(t *testing.T) {
	f := loadFixture(t, "zip_literal")

	entry := f.next("entry")
	if err := f.g.PostEntry(entry); err != nil {
		t.Fatal(err)
	}

	two := f.outs("ZIP_LITERAL.TWO", nil, `{"xs":[1,2]}`)
	four := f.outs("ZIP_LITERAL.FOUR", nil, `{"xs":[1,2,3,4]}`)

	twos := partnerItems(t, f.post(two), "ZIP_LITERAL.SHORT", "ZIP_LITERAL.TWO", "xs")
	fours := partnerItems(t, f.post(four), "ZIP_LITERAL.LONG", "ZIP_LITERAL.FOUR", "xs")

	if d := cmp.Diff([]string{"0", "1", AbsentName}, slices.Sorted(maps.Keys(twos))); d != "" {
		t.Errorf("TWO's partner elements of SHORT (-want +got):\n%s", d)
	}

	if d := cmp.Diff([]string{"0", "1", "2", "3", AbsentName}, slices.Sorted(maps.Keys(fours))); d != "" {
		t.Errorf("FOUR's partner elements of LONG (-want +got):\n%s", d)
	}

	short := elementItems(t, entry, "ZIP_LITERAL.SHORT")
	if len(short) != 3 {
		t.Fatalf("the entry posted %d forks of SHORT, mrp ran 3", len(short))
	}

	_, got := f.args("ZIP_LITERAL.SHORT", short[2], twos[AbsentName])
	wantArgs(t, "ZIP_LITERAL.SHORT fork2", got, `{"a":null,"b":30}`)
}

// TestZipPartnerMapKeys: zipped maps need not share keys at run time. An
// instance stages the other map's element by its key's token, and a key
// that map lacks reads null (mrp ZIP_RUNTIME_MAP: BY_AX fork_a a = 10,
// b = 1; fork_x a = 20, b = null). The master's fork element names carry
// the same token, which the driver joins them by.
func TestZipPartnerMapKeys(t *testing.T) {
	f := loadFixture(t, "zip_runtime_map")

	abc := f.outs("ZIP_RUNTIME_MAP.ABC", nil, `{"m":{"a":1,"b/c":2,"d e":3}}`)
	ax := f.outs("ZIP_RUNTIME_MAP.AX", nil, `{"m":{"a":10,"x":20}}`)

	byAX := elementItems(t, f.post(ax), "ZIP_RUNTIME_MAP.BY_AX")
	abcs := partnerItems(t, f.post(abc), "ZIP_RUNTIME_MAP.BY_AX", "ZIP_RUNTIME_MAP.ABC", "m")

	if want := "0000@" + IndexToken(MapKey("a")); itemName(byAX[0]) != want {
		t.Errorf("BY_AX fork a is named %q, want %q", itemName(byAX[0]), want)
	}

	_, got := f.args("ZIP_RUNTIME_MAP.BY_AX", byAX[0], abcs[IndexToken(MapKey("a"))])
	wantArgs(t, "ZIP_RUNTIME_MAP.BY_AX fork_a", got, `{"a":10,"b":1}`)

	if _, ok := abcs[IndexToken(MapKey("x"))]; ok {
		t.Fatal("ABC wrote an element at key x, which its m lacks")
	}

	_, got = f.args("ZIP_RUNTIME_MAP.BY_AX", byAX[1], abcs[AbsentName])
	wantArgs(t, "ZIP_RUNTIME_MAP.BY_AX fork_x", got, `{"a":20,"b":null}`)
}

// TestZipGatedPartner: a split over an output of a stage a runtime gate
// disables, `split MKFILES.fs unless GATE.off`, is a partner too (#494): a
// fork reads the gate, and MKFILES's element at its own index where the gate
// holds MKFILES enabled, never MKFILES's whole output; where the gate
// disables it, the fork reads null, staging no element.
func TestZipGatedPartner(t *testing.T) {
	mro := filepath.Join("..", "..", "bench", "zipgated", "pipeline_w4.mro")

	g, err := Load(mro, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	topo, err := g.Topology()
	if err != nil {
		t.Fatal(err)
	}

	for _, n := range topo.Nodes {
		if n.Fqid != "ZIPGATED.USE" {
			continue
		}

		if d := cmp.Diff([]Zip{{Root: "ZIPGATED.USE", Node: "ZIPGATED.MKFILES", Output: "fs"}}, n.Zips); d != "" {
			t.Errorf("USE's zips (-want +got):\n%s", d)
		}

		if d := cmp.Diff([]Read{{Node: "ZIPGATED.GATE", Fields: []string{"off"}}}, n.Reads); d != "" {
			t.Errorf("USE's reads (-want +got):\n%s", d)
		}
	}

	f := &fixture{t: t, g: g, mro: mro, dir: t.TempDir()}

	vals := f.outs("ZIPGATED.MKVALS", nil, `{"vs":[0,1,2,3]}`)
	files := f.outs("ZIPGATED.MKFILES", nil, `{"fs":["/w/part0.txt","/w/part1.txt","/w/part2.txt","/w/part3.txt"]}`)
	use := elementItems(t, f.post(vals), "ZIPGATED.USE")
	fs := partnerItems(t, f.post(files), "ZIPGATED.USE", "ZIPGATED.MKFILES", "fs")

	_, got := f.args("ZIPGATED.USE", use[1], fs["1"], f.outs("ZIPGATED.GATE", nil, `{"off":false}`))
	wantArgs(t, "ZIPGATED.USE fork1", got, `{"f":"/w/part1.txt","v":1}`)

	_, got = f.args("ZIPGATED.USE", use[1], f.outs("ZIPGATED.GATE", nil, `{"off":true}`))
	wantArgs(t, "ZIPGATED.USE fork1, MKFILES disabled", got, `{"f":null,"v":1}`)
}

// TestDisableGatePartner: a disable binding splitting another stage's
// output over a map call the entry forks, `disabled = split FLAGS.skips`,
// is served by FLAGS's partner element at the fork's index, so an enabled
// fork stages one element of FLAGS.skips, never the whole output, and
// resolves its disabled state from it as mrp does.
func TestDisableGatePartner(t *testing.T) {
	mro := filepath.Join("..", "..", "bench", "forkdisabled", "pipeline_w4.mro")

	g, err := Load(mro, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	topo, err := g.Topology()
	if err != nil {
		t.Fatal(err)
	}

	for _, n := range topo.Nodes {
		if n.Fqid != "FORKDISABLED.GATED.USE" {
			continue
		}

		if d := cmp.Diff([]Zip{{Root: "FORKDISABLED.GATED", Node: "FORKDISABLED.FLAGS", Output: "skips"}}, n.Zips); d != "" {
			t.Errorf("USE's zips (-want +got):\n%s", d)
		}

		if d := cmp.Diff([]Read{{Node: "FORKDISABLED.GATED.MKFILE", Fields: []string{"f"}}}, n.Reads); d != "" {
			t.Errorf("USE's reads (-want +got):\n%s", d)
		}
	}

	f := &fixture{t: t, g: g, mro: mro, dir: t.TempDir()}

	flags := f.outs("FORKDISABLED.FLAGS", nil, `{"skips":[false,true,false,true]}`)
	skips := partnerItems(t, f.post(flags), "FORKDISABLED.GATED", "FORKDISABLED.FLAGS", "skips")

	for i, want := range []string{`{"f":"/w/f0.txt"}`, ""} {
		got := f.entryForkArgs("FORKDISABLED.GATED.USE", "FORKDISABLED.GATED", i, skips[strconv.Itoa(i)])
		wantArgs(t, "FORKDISABLED.GATED.USE fork"+strconv.Itoa(i), got, want)
	}
}

// entryForkArgs writes the args of node's instance at fork i of root, an
// entry-fed root, getting items and MKFILE's outs at that fork, as mre
// stage's args step does; "" when the instance is disabled.
func (f *fixture) entryForkArgs(node, root string, i int, items ...string) string {
	f.t.Helper()

	entry := f.next("entry")
	if err := f.g.PostEntry(entry); err != nil {
		f.t.Fatal(err)
	}

	el := itemElement(f.t, f.g, elementItems(f.t, entry, root)[i])
	mk := f.outs("FORKDISABLED.GATED.MKFILE", el.Fork, `{"f":"/w/f`+strconv.Itoa(i)+`.txt"}`)
	inst, args, err := f.g.WriteArgs(withItems(ArgsSpec{Node: node, Forks: []Element{el}, Out: f.next("args")}, append(items, mk)...))
	if err != nil {
		f.t.Fatal(err)
	}

	if inst.Disabled {
		return ""
	}

	return compactArgs(f.t, args)
}

// elementReadsMRO zips A's and B's structs into a stage whose inputs take
// A's as type own, and B's as types other and also; WITHIN's inputs take
// both as they are, for a stage that narrows them so. Each split is on a line
// of its own: Martian orders a call's splits by line to pick the one its
// forks come from.
func elementReadsMRO(own, other, also string) string {
	return `filetype txt;
struct Made(int a, txt f, txt g,)
struct Narrow(int a,)
struct One(int a, txt f,)
struct Other(int a, txt g,)
struct Named(string f,)
stage SRC(out Made[] ms, src py "stages/src",)
stage USE(in ` + own + ` own, in ` + other + ` other, in ` + also + ` also, src py "stages/use",)
pipeline INNER(in Made own, in Made other, in Made also,)
{
    call USE(own = self.own, other = self.other, also = self.also,)
    return ()
}
pipeline P()
{
    call SRC as A()
    call SRC as B()
    map call USE(
        own = split A.ms,
        other = split B.ms,
        also = split B.ms,
    )
    map call USE as SWAPPED(
        own = split B.ms,
        other = split B.ms,
        also = split A.ms,
    )
    map call INNER as WITHIN(
        own = split A.ms,
        other = split B.ms,
        also = split B.ms,
    )
    return ()
}
call P()
`
}

// TestElementsHoldTheirReadersFiles: an element of a stage output holds
// each file the types its readers take it as hold, whichever comes last,
// and no other.
func TestElementsHoldTheirReadersFiles(t *testing.T) {
	for _, tc := range []struct {
		own, other, also string
		zipped, swapped  []string
	}{
		{own: "Narrow", other: "Narrow", also: "Narrow"},
		{own: "Narrow", other: "Made", also: "Narrow", zipped: []string{"f.txt", "g.txt"}, swapped: []string{"f.txt", "g.txt"}},
		{own: "Narrow", other: "Narrow", also: "One", zipped: []string{"f.txt"}},
		{own: "One", other: "One", also: "Other", zipped: []string{"f.txt", "g.txt"}, swapped: []string{"f.txt"}},
		{own: "Narrow", other: "Named", also: "Narrow", zipped: []string{"f.txt"}, swapped: []string{"f.txt"}},
	} {
		g, err := Compile([]byte(elementReadsMRO(tc.own, tc.other, tc.also)), "pipeline.mro", []string{t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}

		f := &fixture{t: t, g: g, dir: t.TempDir()}

		files := t.TempDir()
		for _, name := range []string{"f.txt", "g.txt"} {
			writeFileOf(t, filepath.Join(files, name), name)
		}

		forks := f.post(f.outs("P.B", nil, `{"ms":[{"a":1,"f":"`+files+`/f.txt","g":"`+files+`/g.txt"}]}`))

		for reader, c := range map[string]struct {
			item string
			want []string
		}{
			"P.USE":     {partnerItems(t, forks, "P.USE", "P.B", "ms")["0"], tc.zipped},
			"P.WITHIN":  {partnerItems(t, forks, "P.WITHIN", "P.B", "ms")["0"], tc.zipped},
			"P.SWAPPED": {memberItems(t, forks, "P.SWAPPED")[0], tc.swapped},
		} {
			if d := cmp.Diff(c.want, itemFiles(t, c.item)); d != "" {
				t.Errorf("%s of %s, %s, %s: files its element holds (-want +got):\n%s", reader, tc.own, tc.other, tc.also, d)
			}
		}
	}
}

// itemFiles are the names of the files the element item holds, none for a
// value record.
func itemFiles(t *testing.T, item string) []string {
	t.Helper()

	if !filepath.IsAbs(item) {
		return nil
	}

	found, err := filepath.Glob(filepath.Join(item, "f", "*", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, p := range found {
		names = append(names, filepath.Base(p))
	}

	return names
}

// readTypesMRO maps INNER over A's structs zipped with B's: its call WHOLE
// takes each as an untyped map, and its call USE takes arg as type in.
func readTypesMRO(in, arg string) string {
	return `filetype txt;
struct Made(int a, txt f, txt g,)
struct Pair(txt p, txt q,)
stage SRC(out Made[] ms, src py "stages/src",)
stage WHOLE(in map x, in map y, src py "stages/use",)
stage USE(in ` + in + ` x, src py "stages/use",)
pipeline INNER(in Made own, in Made other,)
{
    call WHOLE(x = self.own, y = self.other,)
    call USE(x = ` + arg + `,)
    return ()
}
pipeline P()
{
    call SRC as A()
    call SRC as B()
    map call INNER(
        own = split A.ms,
        other = split B.ms,
    )
    return ()
}
call P()
`
}

// TestReadTypesBesideAnUntypedMap: a call that takes a struct as an untyped
// map leaves Martian's splits of its fields untyped, and a sibling that
// reads one within an array, map or struct literal is indexed at the type it
// takes it as all the same.
func TestReadTypesBesideAnUntypedMap(t *testing.T) {
	for _, tc := range []struct {
		in, own, other string
		field          string
	}{
		{"txt[]", "[self.own.f]", "[self.other.f]", "f"},
		{"map<txt>", `{"k": self.own.f}`, `{"k": self.other.f}`, "f"},
		{"Pair", "{p: self.own.f, q: self.own.f}", "{p: self.other.f, q: self.other.f}", "f"},
		{"txt", "self.own.g", "self.other.g", "g"},
	} {
		for _, own := range []bool{true, false} {
			arg, stage, output := tc.other, "P.B", "ms."+tc.field
			if own {
				arg, stage = tc.own, "P.A"
			}

			g, err := Compile([]byte(readTypesMRO(tc.in, arg)), "pipeline.mro", []string{t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}

			ps, err := g.partners(stage)
			if err != nil {
				t.Fatal(err)
			}

			i := slices.IndexFunc(ps, func(p partner) bool { return p.ref.OutputId == output })
			if i < 0 {
				t.Errorf("%s of %s: no partner of %s.%s", tc.in, arg, stage, output)

				continue
			}

			if d := cmp.Diff([]string{"txt"}, readNames(ps[i].reads)[ps[i].nodes["P.INNER.USE"].Dir()]); d != "" {
				t.Errorf("%s of %s: types %s.%s is read as (-want +got):\n%s", tc.in, arg, stage, output, d)
			}
		}
	}
}

// stringFilesMRO splits a stage's strings, one a file's path, into file
// inputs, from the output its forks come from and from another's.
func stringFilesMRO(out, in string) string {
	return `filetype txt;
struct Named(string s,)
struct Filed(txt s,)
stage SRC(out ` + out + ` xs, src py "stages/src",)
stage USE(in ` + in + ` own, in ` + in + ` other, src py "stages/use",)
pipeline P()
{
    call SRC as A()
    call SRC as B()
    map call USE(
        own = split A.xs,
        other = split B.xs,
    )
    map call USE as SWAPPED(
        own = split B.xs,
        other = split A.xs,
    )
    return ()
}
call P()
`
}

// TestElementsHoldTheStringsReadAsFiles: a string a reader takes as a file
// is a file of its element, as it is one to the reader.
func TestElementsHoldTheStringsReadAsFiles(t *testing.T) {
	for _, tc := range []struct{ out, in, value, index string }{
		{"string[]", "txt", `["%s"]`, "0"},
		{"string[]", "path", `["%s"]`, "0"},
		{"map<string>", "file", `{"k":"%s"}`, IndexToken(MapKey("k"))},
		{"string[][]", "txt[]", `[["%s"]]`, "0"},
		{"Named[]", "Filed", `[{"s":"%s"}]`, "0"},
	} {
		g, err := Compile([]byte(stringFilesMRO(tc.out, tc.in)), "pipeline.mro", []string{t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}

		f := &fixture{t: t, g: g, dir: t.TempDir()}
		file := filepath.Join(t.TempDir(), "f.txt")
		writeFileOf(t, file, "f")

		forks := f.post(f.outs("P.B", nil, `{"xs":`+fmt.Sprintf(tc.value, file)+`}`))

		for reader, item := range map[string]string{
			"P.USE":     partnerItems(t, forks, "P.USE", "P.B", "xs")[tc.index],
			"P.SWAPPED": memberItems(t, forks, "P.SWAPPED")[0],
		} {
			if d := cmp.Diff([]string{"f.txt"}, itemFiles(t, item)); d != "" {
				t.Errorf("%s of a %s as a %s: files its element holds (-want +got):\n%s", reader, tc.out, tc.in, d)
			}
		}
	}
}

// TestUntypedReadFails: a reader of an element whose type mro2nf cannot
// tell fails, rather than staging it without its files.
func TestUntypedReadFails(t *testing.T) {
	g, err := Compile([]byte(stringFilesMRO("string[]", "txt")), "pipeline.mro", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	st, err := g.Stage("P.USE")
	if err != nil {
		t.Fatal(err)
	}

	for _, in := range st.ResolvedInputs() {
		in.Type = nil
	}

	if _, err := g.indexOwnReads(); !errors.Is(err, errUntypedRead) {
		t.Errorf("an untyped read of a fork element: %v, want errUntypedRead", err)
	}

	if err := g.indexPartners()["P.B"].err; !errors.Is(err, errUntypedRead) {
		t.Errorf("an untyped read of a partner element: %v, want errUntypedRead", err)
	}
}
