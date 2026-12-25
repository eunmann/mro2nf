package types

import (
	"fmt"
	"slices"
	"strings"

	"github.com/martian-lang/martian/martian/syntax"
)

// View is what one reader reads of the output Param: the member Path names,
// projected through each array and typed map on the way as Martian projects
// it (core/resolve.go LazyArgumentMap.Path), the output itself where Path is
// empty, taken as an As, or as its declared type where As is nil.
type View struct {
	Param *syntax.StructMember
	Path  []string
	As    syntax.Type
}

// Elem is the type of an element of a collection of type typ, nil when typ
// is no collection. Martian's ArrayType.ElementType is the innermost type
// whatever the dimension, so an element of a T[][] is a T[] only one
// dimension down.
func (t *Table) Elem(typ syntax.Type) syntax.Type {
	switch ct := typ.(type) {
	case *syntax.ArrayType:
		return t.lookup.GetArray(ct.Elem, ct.Dim-1)
	case *syntax.TypedMapType:
		return ct.Elem
	}

	return nil
}

// Narrows lists how the files w's reader takes of what w names differ from
// those of its declared type: "-member" for each it leaves, whose struct has
// no such member, and "+member type" for each a string it takes as a file
// names, a member by its path. It is empty where the reader takes the same.
func (t *Table) Narrows(w View) ([]string, error) {
	typ, err := t.Type(w.Param.Tname)
	if err != nil {
		return nil, fmt.Errorf("output %s: %w", w.Param.Id, err)
	}

	as, path := w.As, w.Path

	for len(path) > 0 {
		if elem := t.Elem(typ); elem != nil {
			typ, as = elem, t.Elem(as)

			continue
		}

		if typ = t.member(typ, path[0]); typ == nil {
			return nil, fmt.Errorf("%w: output %s has no member %v", ErrUnknownType, w.Param.Id, w.Path)
		}

		path = path[1:]
	}

	as, handedOn := t.taken(typ, as)

	out := t.narrows("", typ, as)
	if handedOn {
		out = slices.DeleteFunc(out, func(n string) bool { return strings.HasPrefix(n, "-") })
	}

	return out, nil
}

// taken is what a reader taking a value of type typ as an as takes of it,
// and whether as has more array dimensions than typ. A mapped sub-pipeline
// that hands on its element of a mapped stage's outs gives its reader each
// instance's own value where as holds arrays of them: mrp passes one that is
// no array as it is, every member of it, so the reader takes it as as's
// element and leaves none of its files.
func (t *Table) taken(typ, as syntax.Type) (syntax.Type, bool) {
	arr, ok := as.(*syntax.ArrayType)
	if !ok {
		return as, false
	}

	var dim int16
	if from, ok := typ.(*syntax.ArrayType); ok {
		dim = from.Dim
	}

	if arr.Dim <= dim {
		return as, false
	}

	return t.lookup.GetArray(arr.Elem, dim), true
}

// narrows is Narrows of the member at of type typ taken as an as.
func (t *Table) narrows(at string, typ, as syntax.Type) []string {
	if as == nil || !as.CanFilter() && !isFileKind(as.IsFile()) {
		return nil
	}

	if elem := t.Elem(typ); elem != nil {
		return t.narrows(at, elem, t.Elem(as))
	}

	from, ok := typ.(*syntax.StructType)
	if !ok {
		if isFileKind(as.IsFile()) && !isFileKind(typ.IsFile()) {
			tid := as.TypeId()

			return []string{"+" + at + " " + tid.String()}
		}

		return nil
	}

	if !takesMembers(as) {
		return nil
	}

	var out []string

	for _, m := range from.Members {
		at, typ := at+"."+m.Id, t.lookup.Get(m.Tname)

		switch taken := t.memberAs(as, m.Id); {
		case taken != nil:
			out = append(out, t.narrows(at, typ, taken)...)
		case isFileKind(typ.IsFile()):
			out = append(out, "-"+at)
		}
	}

	return out
}

// Leaf is a member of a value that is no struct: its dotted path, by way of
// any array or typed map, "" for the value itself, and whether it holds a
// file.
type Leaf struct {
	Path string
	File bool
}

// Leaves are the leaves a reader taking a value of type typ as an as reads
// of it, in the order typ declares them: every one, and a file where typ
// declares it one, where as is nil or takes the value as it is or as an
// element of its own (taken).
func (t *Table) Leaves(typ, as syntax.Type) []Leaf {
	as, handedOn := t.taken(typ, as)

	out := t.leaves(typ, as)
	if !handedOn {
		return out
	}

	all := t.leaves(typ, nil)
	for i, l := range all {
		if at := slices.IndexFunc(out, func(o Leaf) bool { return o.Path == l.Path }); at >= 0 {
			all[i] = out[at]
		}
	}

	return all
}

func (t *Table) leaves(typ, as syntax.Type) []Leaf {
	if as != nil && !as.CanFilter() && !isFileKind(as.IsFile()) {
		as = nil
	}

	if elem := t.Elem(typ); elem != nil {
		return t.leaves(elem, t.Elem(as))
	}

	from, ok := typ.(*syntax.StructType)
	if !ok {
		return []Leaf{{File: isFileKind(typ.IsFile()) || as != nil && isFileKind(as.IsFile())}}
	}

	var out []Leaf

	for _, m := range from.Members {
		var in syntax.Type

		if takesMembers(as) {
			if in = t.memberAs(as, m.Id); in == nil {
				continue
			}
		}

		for _, l := range t.leaves(t.lookup.Get(m.Tname), in) {
			l.Path = strings.TrimSuffix(m.Id+"."+l.Path, ".")
			out = append(out, l)
		}
	}

	return out
}

// Take is v, of type typ, with null for each struct member that holds none
// of the leaves at paths: a reader of those leaves alone reads of it what it
// would of v, in the same member order, as the key stays (keep). A value
// whose shape disagrees with its type stays as it is.
func (t *Table) Take(v any, typ syntax.Type, paths []string) any {
	if slices.Contains(paths, "") {
		return v
	}

	if elem := t.Elem(typ); elem != nil {
		// The callback returns no error.
		out, _ := eachElem(v, typ, func(e any) (any, error) { return t.Take(e, elem, paths), nil })

		return out
	}

	o, ok := v.(Object)
	if !ok {
		return v
	}

	out := slices.Clone(o)

	for i, m := range out {
		from := t.member(typ, m.Key)
		if from == nil {
			continue
		}

		var below []string

		for _, p := range paths {
			if id, rest, _ := strings.Cut(p, "."); id == m.Key {
				below = append(below, rest)
			}
		}

		if out[i].Value = nil; len(below) > 0 {
			out[i].Value = t.Take(m.Value, from, below)
		}
	}

	return out
}

// takesMembers reports whether a reader taking a struct as an as takes its
// members as types as gives them (memberAs), as one taking it as an untyped
// map does not.
func takesMembers(as syntax.Type) bool {
	switch as.(type) {
	case *syntax.StructType, *syntax.TypedMapType:
		return true
	}

	return false
}

// memberAs is the type a reader taking a struct as an as takes its member id
// as: a typed map takes each member as its element, as Martian binds a struct
// to one. It is nil for a member as lacks.
func (t *Table) memberAs(as syntax.Type, id string) syntax.Type {
	if m, ok := as.(*syntax.TypedMapType); ok {
		return m.Elem
	}

	return t.member(as, id)
}

// member is the type of the member id of the struct typ, nil where typ is no
// struct or has none.
func (t *Table) member(typ syntax.Type, id string) syntax.Type {
	st, ok := typ.(*syntax.StructType)
	if !ok {
		return nil
	}

	i := slices.IndexFunc(st.Members, func(m *syntax.StructMember) bool { return m.Id == id })
	if i < 0 {
		return nil
	}

	return t.lookup.Get(st.Members[i].Tname)
}

// Prune is v, a value of w's output, less each struct member beside w's path
// and the files of each one below it that w's As lacks, which is null there:
// a reader resolving w over it reads what it would read over v, a null or a
// missing key on the way included. A value whose shape disagrees with its
// type stays as it is.
func (t *Table) Prune(v any, w View) (any, error) {
	typ, err := t.Type(w.Param.Tname)
	if err != nil {
		return nil, fmt.Errorf("output %s: %w", w.Param.Id, err)
	}

	return t.descend(v, viewed{typ: typ, as: w.As, path: w.Path, only: true}, func(v any, typ, as syntax.Type) (any, error) {
		if _, handedOn := t.taken(typ, as); handedOn {
			return v, nil
		}

		return t.keep(v, typ, as), nil
	})
}

// ApplyView is Apply over the file leaves of w's output that w's reader
// reads as files: vals holds the output, whole or pruned.
func (t *Table) ApplyView(w View, vals map[string]any, fn Transform) (map[string]any, error) {
	typ, err := t.Type(w.Param.Tname)
	if err != nil {
		return nil, fmt.Errorf("output %s: %w", w.Param.Id, err)
	}

	o := sortedObject(vals)

	i := o.index(w.Param.Id)
	if i < 0 {
		return vals, nil
	}

	out := slices.Clone(o)

	out[i].Value, err = t.descend(o[i].Value, viewed{typ: typ, as: w.As, path: w.Path}, func(v any, typ, as syntax.Type) (any, error) {
		if as == nil {
			as = typ
		}

		as, _ = t.taken(typ, as)

		return t.walk(v, as, fn)
	})
	if err != nil {
		return nil, fmt.Errorf("output %s: %w", w.Param.Id, err)
	}

	return objectMap(out), nil
}

// viewed is where descend is: the type of the value there, the type its
// reader takes it as, and the members still to take, with only, dropping
// every other.
type viewed struct {
	typ, as syntax.Type
	path    []string
	only    bool
}

// descend is v with fn applied to each value at's path names in it.
func (t *Table) descend(v any, at viewed, fn func(v any, typ, as syntax.Type) (any, error)) (any, error) {
	if len(at.path) == 0 {
		return fn(v, at.typ, at.as)
	}

	if elem := t.Elem(at.typ); elem != nil {
		below := at
		below.typ, below.as = elem, t.Elem(at.as)

		return eachElem(v, at.typ, func(e any) (any, error) { return t.descend(e, below, fn) })
	}

	o, ok := v.(Object)
	if !ok {
		return v, nil
	}

	below := at
	below.typ, below.path = t.member(at.typ, at.path[0]), at.path[1:]

	i := o.index(at.path[0])

	switch {
	case i < 0 && at.only:
		return Object{}, nil
	case i < 0 || below.typ == nil:
		return v, nil
	}

	nv, err := t.descend(o[i].Value, below, fn)
	if err != nil {
		return nil, err
	}

	if at.only {
		return Object{{Key: o[i].Key, Value: nv}}, nil
	}

	out := slices.Clone(o)
	out[i].Value = nv

	return out, nil
}

// eachElem is v, a collection of type typ, with fn applied to each element,
// a map's in key order, and v itself where it is no such collection.
func eachElem(v any, typ syntax.Type, fn func(any) (any, error)) (any, error) {
	switch c := v.(type) {
	case []any:
		if _, ok := typ.(*syntax.ArrayType); !ok {
			return v, nil
		}

		out := make([]any, len(c))

		for i, e := range c {
			ne, err := fn(e)
			if err != nil {
				return nil, err
			}

			out[i] = ne
		}

		return out, nil
	case Object:
		if _, ok := typ.(*syntax.TypedMapType); !ok {
			return v, nil
		}

		out := slices.Clone(c)

		for _, i := range sortedIndices(c) {
			ne, err := fn(c[i].Value)
			if err != nil {
				return nil, err
			}

			out[i].Value = ne
		}

		return out, nil
	}

	return v, nil
}

// keep is v, of type typ, with null for each struct member that holds files
// and that a reader taking it as an as does not read: none where as is no
// struct, as Martian filters nothing from an untyped map. The key stays, as
// Martian writes a struct in its type's member order only when it filters a
// member out (syntax/struct_type.go FilterJson).
func (t *Table) keep(v any, typ, as syntax.Type) any {
	if as == nil {
		return v
	}

	if elem := t.Elem(typ); elem != nil {
		// The callback returns no error.
		out, _ := eachElem(v, typ, func(e any) (any, error) { return t.keep(e, elem, t.Elem(as)), nil })

		return out
	}

	o, ok := v.(Object)
	if !ok {
		return v
	}

	if !takesMembers(as) {
		return v
	}

	out := slices.Clone(o)

	for i, m := range out {
		from, to := t.member(typ, m.Key), t.memberAs(as, m.Key)

		switch {
		case from == nil:
		case to != nil:
			out[i].Value = t.keep(m.Value, from, to)
		case isFileKind(from.IsFile()):
			out[i].Value = nil
		}
	}

	return out
}
