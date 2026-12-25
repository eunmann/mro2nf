package cg

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/syntax"
)

// memberReadsMRO maps Q over src's records, its call EACH taking a file of
// the row beside the row as an id, at each of the row's own forks, and three
// more calls the row whole, as its header, and as its id and its header.
func memberReadsMRO(zipped bool) string {
	source := "A"
	if zipped {
		source = "B"
	}

	return `filetype txt;
struct Rec(int id, txt[] fs, txt head,)
struct Id(int id,)
struct Head(int id, txt head,)
stage SRC(out Rec[] recs, src py "stages/src",)
stage EACH(in txt f, in Id row, in int n, src py "stages/each",)
stage WHOLE(in Rec row, in Id id, in int n, src py "stages/whole",)
stage HEAD(in Head row, in Id id, in int n, src py "stages/head",)
stage FIRST(in Rec row, src py "stages/first",)
pipeline Q(in Rec first, in Rec row,)
{
    call FIRST(row = self.first,)
    map call EACH(f = split self.row.fs, row = self.row, n = 1,)
    call WHOLE(row = self.row, id = self.row, n = 1,)
    call HEAD(row = self.row, id = self.row, n = 1,)
    return ()
}
pipeline P()
{
    call SRC as A()
    call SRC as B()
    map call Q(
        first = split A.recs,
        row = split ` + source + `.recs,
    )
    return ()
}
call P()
`
}

// TestElementsPerMembersRead: an element is written once per set of members a
// node takes of it, in a dir named by those members, whichever other nodes
// read it: whole; as its id alone, a value, for a node that takes a row's id
// beside each of its files; and with the one file a node takes. A file two
// hold is written in the first and named in the later.
func TestElementsPerMembersRead(t *testing.T) {
	for _, zipped := range []bool{false, true} {
		g, err := Compile([]byte(memberReadsMRO(zipped)), "pipeline.mro", []string{t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}

		f := &fixture{t: t, g: g, dir: t.TempDir()}
		files := t.TempDir()

		for _, name := range []string{"a.txt", "b.txt", "h.txt"} {
			writeFileOf(t, filepath.Join(files, name), name)
		}

		node, dir := "P.A", "P.Q"
		if zipped {
			node, dir = "P.B", PartnerDir("P.Q", "P.B", "recs", 0)
		}

		forks := f.post(f.outs(node, nil, `{"recs":[{"id":1,"fs":["`+files+`/a.txt","`+files+`/b.txt"],"head":"`+files+`/h.txt"}]}`))

		whole, head, id := elementItems(t, forks, dir), elementItems(t, forks, dir+"@of-head+id"), elementItems(t, forks, dir+"@of-id")

		if _, rec, err := decodeValue(id[0]); err != nil || string(rec.Value) != `{"id":1,"fs":null,"head":null}` {
			t.Errorf("zipped %v: the element of the id is %s (%v), want a value with the id alone set", zipped, rec.Value, err)
		}

		if d := cmp.Diff([]string{"a.txt", "b.txt", "h.txt"}, itemFiles(t, whole[0])); d != "" {
			t.Errorf("zipped %v: files of the whole element (-want +got):\n%s", zipped, d)
		}

		if got := itemFiles(t, head[0]); len(got) > 0 {
			t.Errorf("zipped %v: the element of the header holds %v, which the whole one does", zipped, got)
		}

		topo, err := g.Topology()
		if err != nil {
			t.Fatal(err)
		}

		for reader, want := range map[string]string{"P.Q.EACH": "@of-id", "P.Q.WHOLE": "", "P.Q.HEAD": "@of-head+id"} {
			n := nodeOf(t, topo, reader)

			dirs := dirsOf(n.Elements)
			for _, z := range n.Zips {
				dirs = append(dirs, z.Dir())
			}

			if !slices.Contains(dirs, dir+want) {
				t.Errorf("zipped %v: %s reads the elements %v, want %s", zipped, reader, dirs, dir+want)
			}
		}
	}
}

// TestElementsOfManyMembers: a dir names many members, of a root or of a
// partner whose names alone are longer than a file name, in one a file system
// takes, apart from that of other members, and a string a node takes as a
// file apart from one it takes as it is.
func TestElementsOfManyMembers(t *testing.T) {
	members := make([]string, 40)
	for i := range members {
		members[i] = "txt member_" + strings.Repeat("x", i) + ","
	}

	g, err := Compile([]byte(`filetype txt;
struct Many(`+strings.Join(members, " ")+` txt more, string s,)
struct Less(`+strings.Join(members, " ")+`)
struct Named(txt s,)
stage S(in Many m, in Less l, in Named n, src py "stages/s",)
pipeline P()
{
    call S(m = null, l = null, n = null,)
    return ()
}
call P()
`), "pipeline.mro", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	typesOf := func(names ...string) []syntax.Type {
		out := make([]syntax.Type, len(names))
		for i, n := range names {
			out[i] = g.types.Get(syntax.TypeId{Tname: n})
		}

		return out
	}

	long, paths := g.members(typesOf("Many"), typesOf("Less"))
	if len(paths) != len(members) {
		t.Errorf("a node taking %d files takes %d members", len(members), len(paths))
	}

	named, _ := g.members(typesOf("Many"), typesOf("Named"))
	if named != "s=f" {
		t.Errorf("members of a string taken as a file = %q", named)
	}

	if got, paths := g.members(typesOf("Many"), typesOf("Less", "Many")); got != "" || paths != nil {
		t.Errorf("some members beside every one = %q of %v, want none", got, paths)
	}

	fqid := strings.Repeat("R", 222)

	for _, of := range []string{"P.Q", fqid, partnerName(fqid, fqid, "xs", 1)} {
		seen := map[string]bool{BareDir(of): true}

		for _, m := range []string{"", named, long, long + "+z"} {
			dir := Elements{Of: of, Members: m}.Dir()
			if len(dir) > maxPathName || seen[dir] {
				t.Errorf("members %q of %s are in %q (%d bytes), which others are in or no file system takes", m, of, dir, len(dir))
			}

			seen[dir] = true
		}
	}
}

// TestElementsHold: elements hold what a node reads of others of the same
// members or of fewer, but a string the whole element carries as text is not
// the file a node takes it as.
func TestElementsHold(t *testing.T) {
	for _, tc := range []struct {
		have, want string
		holds      bool
	}{
		{"", "", true},
		{"", "id", true},
		{"", "name=f", false},
		{"id", "", false},
		{"id+n.x", "n.x", true},
		{"id", "id+n.x", false},
		{"name", "name=f", false},
		{"0123", "0123", true},
		{"0123", "id", false},
	} {
		if got := (Elements{Members: tc.have}).hold(Elements{Members: tc.want}); got != tc.holds {
			t.Errorf("members %q hold %q = %v", tc.have, tc.want, got)
		}
	}
}

// TestPlanCoversFewerMembers: a launch value that disables the call through
// which a node reads a row whole leaves it the row's id, of elements the
// call splits itself or zipped with them: the project runs it.
func TestPlanCoversFewerMembers(t *testing.T) {
	for _, first := range []string{"", "first = split B.recs, "} {
		mro := func(off string) string {
			return `filetype txt;
struct Rec(int id, txt f,)
struct Id(int id,)
stage SRC(out Rec[] recs, src py "stages/src",)
stage USE(in Rec row, in Id id, src py "stages/use",)
stage MAKE(in int n, out Rec rec, src py "stages/make",)
pipeline PASS(in Rec row, out Rec row,)
{
    call MAKE(n = self.row.id,)
    return (row = self.row,)
}
pipeline Q(in Rec row, in Rec first, in bool off,)
{
    call PASS(row = self.row,) using (disabled = self.off,)
    call USE(row = PASS.row, id = self.row,)
    call MAKE as FIRST(n = self.first.id,)
    return ()
}
pipeline P(in bool off,)
{
    call SRC()
    call SRC as B()
    map call Q(` + first + `row = split SRC.recs, off = self.off,)
    return ()
}
call P(off = ` + off + `,)
`
		}

		if first == "" {
			mro = withoutFirst(mro)
		}

		source := func(off string) Source {
			src, err := readSource(mro(off), "pipeline.mro", nil)
			if err != nil {
				t.Fatal(err)
			}

			return src
		}

		for _, project := range []string{"false", "true"} {
			for _, launch := range []string{"false", "true"} {
				if _, err := MakePlan(source(project), source(launch).Invocation, nil, t.TempDir(), ReadInPlace{Host: true}); err != nil {
					t.Errorf("first %q, transpiled with off = %s and launched with %s: %v", first, project, launch, err)
				}
			}
		}
	}
}

// withoutFirst is mro less the input first of Q and the call that reads it.
func withoutFirst(mro func(string) string) func(string) string {
	return func(off string) string {
		return strings.NewReplacer("in Rec first, ", "", "    call MAKE as FIRST(n = self.first.id,)\n", "").Replace(mro(off))
	}
}

// TestCoversTheElementsPosted: an invocation whose node reads other files of
// an element than the project gives it is not covered: the driver would find
// no such element, or one that lacks a file. Of two the project knows, it
// takes the first the invocation's posts write.
func TestCoversTheElementsPosted(t *testing.T) {
	elementsOf := func(members ...string) []Elements {
		out := make([]Elements, len(members))
		for i, m := range members {
			out[i] = Elements{Of: "P.Q", Members: m}
		}

		return out
	}
	topo := func(first string, more ...string) Topology {
		return Topology{
			Nodes: []TopoNode{
				{Fqid: "P.A", Stage: "A", Roots: []string{"P.Q"}, Elements: elementsOf(append([]string{first}, more...)...)},
				{Fqid: "P.B", Stage: "B", Roots: []string{"P.Q"}, Elements: elementsOf("f")},
			},
			Roots: []TopoRoot{{Fqid: "P.Q", Producers: []string{"P.S"}}},
		}
	}

	for _, tc := range []struct {
		project, run Topology
		covered      bool
	}{
		{topo(""), topo(""), true},
		{topo(""), topo("id"), false},
		{topo("", "id"), topo("id"), true},
		{topo("f", "id"), topo("id"), false},
		{topo("f+id", "f"), topo("f"), true},
	} {
		if err := tc.project.Covers(tc.run); (err == nil) != tc.covered || err != nil && !errors.Is(err, errUncovered) {
			t.Errorf("%v runs %v: %v, want covered %v", tc.project.Nodes[0].Elements, tc.run.Nodes[0].Elements, err, tc.covered)
		}
	}
}
