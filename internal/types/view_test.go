package types_test

import (
	"slices"
	"testing"

	"github.com/eunmann/mro2nf/internal/types"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/syntax"
)

// viewSrc is a struct of files, a string and nested struct, and structs a
// reader may take it as.
const viewSrc = `
filetype txt;

struct In(
    txt deep,
    int n,
)

struct Rec(
    txt      big,
    string   name,
    In       sub,
    map<txt> by,
)

struct Names(
    string name,
)

struct Files(
    txt      big,
    txt      name,
    In       sub,
    map<txt> by,
)

struct InFiles(
    txt deep,
)

struct Deep(
    InFiles sub,
)

struct Pair(
    txt    a,
    string s,
)

struct Outer(
    Pair   p,
    string t,
)

struct Maps(
    map<txt> p,
)
`

// viewOf is the view of the output "r", declared decl, at path, taken as an
// as, a name viewSrc's types resolve, or "" for the declared type.
func viewOf(t *testing.T, ast *syntax.Ast, decl, as string, path ...string) types.View {
	t.Helper()

	id := func(name string) syntax.TypeId {
		var tid syntax.TypeId
		if err := tid.UnmarshalText([]byte(name)); err != nil {
			t.Fatal(err)
		}

		return tid
	}

	v := types.View{Param: &syntax.StructMember{Id: "r", Tname: id(decl)}, Path: path}
	if as != "" {
		v.As = ast.TypeTable.Get(id(as))
	}

	return v
}

const (
	recValue   = `{"big":"/b","name":"/n","sub":{"deep":"/d","n":1},"by":{"z":"/z","a":"/a"}}`
	otherValue = `{"big":"/B","name":null,"sub":null,"by":{}}`
)

// TestPruneAndApplyView: what a reader of a member of an output, alone or in
// a collection of them, is given holds that member alone, every other gone
// with its files, a null on the way kept; and the files of it are those its
// reader takes as files, in type order.
func TestPruneAndApplyView(t *testing.T) {
	ast := compile(t, viewSrc)
	table := types.NewTable(&ast.TypeTable)

	tests := []struct {
		name, decl, as string
		path           []string
		value, want    string
		files          []string
	}{
		{name: "whole", decl: "Rec", value: recValue, want: recValue, files: []string{"/b", "/d", "/a", "/z"}},
		{name: "file", decl: "Rec", path: []string{"big"}, value: recValue, want: `{"big":"/b"}`, files: []string{"/b"}},
		{name: "string", decl: "Rec", path: []string{"name"}, value: recValue, want: `{"name":"/n"}`},
		{name: "string as a file", decl: "Rec", as: "txt", path: []string{"name"}, value: recValue, want: `{"name":"/n"}`, files: []string{"/n"}},
		{name: "nested", decl: "Rec", path: []string{"sub", "n"}, value: recValue, want: `{"sub":{"n":1}}`},
		{name: "null on the way", decl: "Rec", path: []string{"sub", "deep"}, value: otherValue, want: `{"sub":null}`},
		{name: "missing", decl: "Rec", path: []string{"sub", "deep"}, value: `{"big":"/b"}`, want: `{}`},
		{name: "null output", decl: "Rec", path: []string{"big"}, value: `null`, want: `null`},
		{
			name: "array", decl: "Rec[]", path: []string{"sub", "deep"}, value: `[` + recValue + `,null,` + otherValue + `]`,
			want: `[{"sub":{"deep":"/d"}},null,{"sub":null}]`, files: []string{"/d"},
		},
		{
			name: "array of arrays", decl: "Rec[][]", path: []string{"big"}, value: `[[` + recValue + `],[],[` + otherValue + `]]`,
			want: `[[{"big":"/b"}],[],[{"big":"/B"}]]`, files: []string{"/b", "/B"},
		},
		{
			name: "map", decl: "map<Rec>", path: []string{"big"}, value: `{"y":` + recValue + `,"x":` + otherValue + `}`,
			want: `{"y":{"big":"/b"},"x":{"big":"/B"}}`, files: []string{"/B", "/b"},
		},
		{name: "map member", decl: "Rec", path: []string{"by"}, value: recValue, want: `{"by":{"z":"/z","a":"/a"}}`, files: []string{"/a", "/z"}},
		{name: "taken as a narrower struct", decl: "Rec", as: "Names", value: recValue, want: `{"big":null,"name":"/n","sub":null,"by":null}`},
		{
			name: "taken as a nested narrower struct", decl: "Rec[]", as: "Deep[]", value: `[` + recValue + `]`,
			want: `[{"big":null,"name":"/n","sub":{"deep":"/d","n":1},"by":null}]`, files: []string{"/d"},
		},
		{name: "an undeclared key", decl: "Rec", as: "Names", value: `{"name":"/n","more":1}`, want: `{"name":"/n","more":1}`},
		{
			name: "a struct taken as a typed map", decl: "Pair[]", as: "map<txt>[]", value: `[{"a":"/a","s":"/s"},null]`,
			want: `[{"a":"/a","s":"/s"},null]`, files: []string{"/a", "/s"},
		},
		{
			name: "a member taken as a typed map", decl: "Outer", as: "Maps", value: `{"p":{"a":"/a","s":"/s"},"t":"/t"}`,
			want: `{"p":{"a":"/a","s":"/s"},"t":"/t"}`, files: []string{"/a", "/s"},
		},
		{
			name: "structs taken as maps of narrower ones", decl: "map<Rec>", as: "map<Names>", value: `{"k":` + recValue + `}`,
			want: `{"k":{"big":null,"name":"/n","sub":null,"by":null}}`,
		},
		{name: "strings taken as files", decl: "Rec", as: "Files", value: recValue, want: recValue, files: []string{"/b", "/n", "/d", "/a", "/z"}},
		{name: "a struct taken as an array of others", decl: "Rec", as: "Files[]", value: recValue, want: recValue, files: []string{"/b", "/n", "/d", "/a", "/z"}},
		{name: "a struct taken as an array of narrower ones", decl: "Rec", as: "Names[]", value: recValue, want: recValue},
		{name: "a string taken as an array of files", decl: "Rec", as: "txt[]", path: []string{"name"}, value: recValue, want: `{"name":"/n"}`, files: []string{"/n"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := viewOf(t, ast, tc.decl, tc.as, tc.path...)

			pruned, err := table.Prune(decodeOrdered(t, tc.value), v)
			if err != nil {
				t.Fatal(err)
			}

			if got := encode(t, pruned); got != tc.want {
				t.Errorf("Prune = %s, want %s", got, tc.want)
			}

			fn, seen := collector()
			if _, err := table.ApplyView(v, map[string]any{"r": pruned}, fn); err != nil {
				t.Fatal(err)
			}

			if d := cmp.Diff(tc.files, *seen); d != "" {
				t.Errorf("files of the view (-want +got):\n%s", d)
			}
		})
	}
}

// TestTakeLeaves: a value with null for the members none of the leaves two
// readers take of it are in is what either reads of the whole one, the
// members of a nested struct, an array and a typed map on the way kept
// apart, and a null, a missing or an undeclared one as it was. A leaf a
// reader takes as a file and its type does not declare one ends in "=f".
func TestTakeLeaves(t *testing.T) {
	ast := compile(t, viewSrc)
	table := types.NewTable(&ast.TypeTable)

	for _, tc := range []struct {
		decl        string
		as          []string
		leaves      []string
		value, want string
	}{
		{"Rec", []string{"Rec"}, []string{"big", "name", "sub.deep", "sub.n", "by"}, recValue, recValue},
		{"Rec", []string{"map"}, []string{"big", "name", "sub.deep", "sub.n", "by"}, recValue, recValue},
		{"Rec", []string{"Names", "Deep"}, []string{"name", "sub.deep"}, recValue, `{"big":null,"name":"/n","sub":{"deep":"/d","n":null},"by":null}`},
		{"Rec", []string{"Deep"}, []string{"sub.deep"}, otherValue, `{"big":null,"name":null,"sub":null,"by":null}`},
		{"Rec", []string{"Deep"}, []string{"sub.deep"}, `{"big":"/b","more":1}`, `{"big":null,"more":1}`},
		{"Rec[]", []string{"Names[]"}, []string{"name"}, `[` + recValue + `,null]`, `[{"big":null,"name":"/n","sub":null,"by":null},null]`},
		{"map<Rec>", []string{"map<Names>"}, []string{"name"}, `{"big":` + recValue + `}`, `{"big":{"big":null,"name":"/n","sub":null,"by":null}}`},
		{"txt", []string{"txt"}, []string{""}, `"/b"`, `"/b"`},
		{"Pair", []string{"map<string>"}, []string{"a", "s"}, `{"a":"/a","s":"/s"}`, `{"a":"/a","s":"/s"}`},
		{"Outer", []string{"Maps"}, []string{"p.a", "p.s=f"}, `{"p":{"a":"/a","s":"/s"},"t":"/t"}`, `{"p":{"a":"/a","s":"/s"},"t":null}`},
		{"Rec", []string{"Names[]"}, []string{"big", "name", "sub.deep", "sub.n", "by"}, recValue, recValue},
		{"Rec", []string{"Files[]"}, []string{"big", "name=f", "sub.deep", "sub.n", "by"}, recValue, recValue},
	} {
		typ := viewOf(t, ast, tc.decl, tc.decl).As

		var paths, leaves []string

		for _, as := range tc.as {
			for _, l := range table.Leaves(typ, viewOf(t, ast, tc.decl, as).As) {
				name := l.Path
				if l.File && !slices.Contains(table.Leaves(typ, nil), l) {
					name += "=f"
				}

				paths, leaves = append(paths, l.Path), append(leaves, name)
			}
		}

		if d := cmp.Diff(tc.leaves, leaves); d != "" {
			t.Errorf("leaves of %s as %v (-want +got):\n%s", tc.decl, tc.as, d)
		}

		if got := encode(t, table.Take(decodeOrdered(t, tc.value), typ, paths)); got != tc.want {
			t.Errorf("%s as %v = %s, want %s", tc.decl, tc.as, got, tc.want)
		}
	}
}

// TestApplyViewRewritesInPlace: a rewrite of a view's files leaves the rest
// of its output, and the value it was given, as they were.
func TestApplyViewRewritesInPlace(t *testing.T) {
	ast := compile(t, viewSrc)
	table := types.NewTable(&ast.TypeTable)
	in := map[string]any{"r": decodeOrdered(t, `[`+recValue+`]`)}

	out, err := table.ApplyView(viewOf(t, ast, "Rec[]", "", "sub", "deep"), in, upper)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := encode(t, out["r"]), `[{"big":"/b","name":"/n","sub":{"deep":"/D","n":1},"by":{"z":"/z","a":"/a"}}]`; got != want {
		t.Errorf("rewritten %s, want %s", got, want)
	}

	if got, want := encode(t, in["r"]), `[`+recValue+`]`; got != want {
		t.Errorf("the value given is now %s, want %s", got, want)
	}
}

// TestNarrows: a reader narrows an output where it takes other files of it
// than its type declares: fewer, as a struct lacking a file member, or a
// string's.
func TestNarrows(t *testing.T) {
	ast := compile(t, viewSrc)
	table := types.NewTable(&ast.TypeTable)

	for _, tc := range []struct {
		decl, as string
		path     []string
		want     []string
	}{
		{"Rec", "", nil, nil},
		{"Rec", "Rec", nil, nil},
		{"Rec", "map", nil, nil},
		{"Rec", "Names", nil, []string{"-.big", "-.sub", "-.by"}},
		{"Rec[]", "Names[]", nil, []string{"-.big", "-.sub", "-.by"}},
		{"map<Rec>", "map<Names>", nil, []string{"-.big", "-.sub", "-.by"}},
		{"Rec", "Files", nil, []string{"+.name txt"}},
		{"Rec", "string", []string{"name"}, nil},
		{"Rec", "txt", []string{"name"}, []string{"+ txt"}},
		{"Rec[]", "txt[]", []string{"name"}, []string{"+ txt"}},
		{"Rec[]", "txt[]", []string{"big"}, nil},
		{"Rec", "InFiles", []string{"sub"}, nil},
		{"Pair", "map<txt>", nil, []string{"+.s txt"}},
		{"Pair[]", "map<txt>[]", nil, []string{"+.s txt"}},
		{"Pair", "map<string>", nil, nil},
		{"Outer", "Maps", nil, []string{"+.p.s txt"}},
		{"Rec", "Files[]", nil, []string{"+.name txt"}},
		{"Rec", "Names[]", nil, []string{}},
		{"Rec[]", "Files[][]", nil, []string{"+.name txt"}},
		{"Rec", "txt[]", []string{"name"}, []string{"+ txt"}},
		{"Rec", "txt[]", []string{"big"}, nil},
	} {
		got, err := table.Narrows(viewOf(t, ast, tc.decl, tc.as, tc.path...))
		if err != nil {
			t.Fatal(err)
		}

		if d := cmp.Diff(tc.want, got); d != "" {
			t.Errorf("%s%v taken as %q (-want +got):\n%s", tc.decl, tc.path, tc.as, d)
		}
	}

	if _, err := table.Narrows(viewOf(t, ast, "Rec", "", "none")); err == nil {
		t.Error("a member no struct has resolved")
	}
}
