package cg

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

// errUntypedRead reports a split of a stage output whose reader's type
// mro2nf cannot tell, nor so which of the element's files it needs.
var errUntypedRead = errors.New("the type a split is read as is unknown")

// elementType is how a post writes the elements of one stage output: params
// walk an element for its file leaves, by the type its stage declares and by
// each its readers take it as, since a reader may take a string as a file;
// reads are those readers' types, whose filter of the element holds the
// leaves they stage; and an element, a declared, holds the members at paths
// alone, or every one where nil.
type elementType struct {
	params   []*syntax.StructMember
	reads    []syntax.Type
	declared syntax.Type
	paths    []string
}

// leaves is whether each file leaf of raw, an element of type t, is in what
// a reader's filter of it leaves, the part of it the reader's _args hold,
// or nil when none is. A leaf a reader takes as a plain string is one.
func (g *Graph) leaves(raw json.RawMessage, v any, t elementType) (func(string) bool, error) {
	read := map[string]bool{}

	for _, typ := range t.reads {
		kept, fatal, err := typ.FilterJson(raw, g.types)
		if err != nil && fatal {
			// The reader fails on this element, when it runs.
			continue
		}

		el, err := types.DecodeJSON(kept)
		if err != nil {
			return nil, fmt.Errorf("decode element as %s: %w", typ, err)
		}

		addStrings(el, read)
	}

	found := false

	for _, p := range t.params {
		_, err := g.Table().Apply([]*syntax.StructMember{p}, map[string]any{p.Id: v}, func(leaf string) (string, error) {
			found = found || read[leaf]

			return leaf, nil
		})
		if err != nil {
			return nil, fmt.Errorf("file leaves: %w", err)
		}
	}

	if !found {
		return nil, nil
	}

	return func(leaf string) bool { return read[leaf] }, nil
}

// views are the types readers take an element of type t as, where they are
// not its own.
func (t elementType) views() []types.View {
	out := make([]types.View, len(t.reads))
	for i, r := range t.reads {
		out[i] = types.View{Param: t.params[0], As: r}
	}

	return out
}

func addStrings(v any, to map[string]bool) {
	switch x := v.(type) {
	case string:
		to[x] = true
	case []any:
		for _, e := range x {
			addStrings(e, to)
		}
	case types.Object:
		for _, m := range x {
			addStrings(m.Value, to)
		}
	}
}

// boundExp is an expression and the type its reader takes it as.
type boundExp struct {
	exp syntax.Exp
	typ syntax.Type
}

// typedBindings are st's bindings, each split made a collection of the type
// st's input reads there: a split keeps the type of the call it was written
// on, which a call within a mapped pipeline may narrow.
func (g *Graph) typedBindings(st *syntax.CallGraphStage) []boundExp {
	in := st.ResolvedInputs()
	out := make([]boundExp, 0, len(in)+len(st.Disabled()))

	for _, k := range slices.Sorted(maps.Keys(in)) {
		out = append(out, boundExp{g.retype(in[k].Exp, in[k].Type), in[k].Type})
	}

	flag := g.types.Get(syntax.TypeId{Tname: syntax.KindBool})
	for _, d := range st.Disabled() {
		out = append(out, boundExp{g.retype(d, flag), flag})
	}

	return out
}

// retype is e, bound to a t, with each split at the collection of what is
// taken from it: at none where Martian has no such type, or t is nil. It
// does not read the type e's splits have, which Martian drops for every
// reader of a struct one of them takes as an untyped map
// (syntax SplitExp.BindingPath).
func (g *Graph) retype(e syntax.Exp, t syntax.Type) syntax.Exp {
	switch x := e.(type) {
	case *syntax.SplitExp:
		return g.retypeSplit(x, t)
	case *syntax.MergeExp:
		out := *x
		out.Value = g.retype(x.Value, g.elementOf(t))

		return &out
	case *syntax.DisabledExp:
		out := *x
		out.Value = g.retype(x.Value, t)

		return &out
	case *syntax.ArrayExp:
		out := *x
		out.Value = make([]syntax.Exp, len(x.Value))

		for i, v := range x.Value {
			out.Value[i] = g.retype(v, g.elementOf(t))
		}

		return &out
	case *syntax.MapExp:
		out := *x
		out.Value = make(map[string]syntax.Exp, len(x.Value))

		for k, v := range x.Value {
			out.Value[k] = g.retype(v, g.memberOf(t, k))
		}

		return &out
	}

	return e
}

func (g *Graph) retypeSplit(x *syntax.SplitExp, t syntax.Type) *syntax.SplitExp {
	out := *x
	out.Type = nil

	if t != nil {
		if c, err := g.types.AddDim(t, splitMode(x)); err == nil {
			out.Type = c
		}
	}

	out.Value = g.retype(x.Value, out.Type)

	return &out
}

// splitMode is the kind of collection x splits, an array where x's source
// does not tell, a bare reference once a gate is bound about it: AddDim adds
// no dimension for one, and what is read of either kind is an element.
func splitMode(x *syntax.SplitExp) syntax.CallMode {
	switch m := x.Source.CallMode(); m {
	case syntax.ModeUnknownMapCall, syntax.ModeSingleCall:
		return syntax.ModeArrayCall
	default:
		return m
	}
}

// elementOf is the type of an element of a collection of type t, nil when
// t is no collection (types.Table.Elem).
func (g *Graph) elementOf(t syntax.Type) syntax.Type { return g.Table().Elem(t) }

// memberOf is the type of the value at key k of a struct or typed map of
// type t, nil when t is neither.
func (g *Graph) memberOf(t syntax.Type, k string) syntax.Type {
	st, ok := t.(*syntax.StructType)
	if !ok {
		return g.elementOf(t)
	}

	for _, m := range st.Members {
		if m.Id == k {
			return g.types.Get(m.Tname)
		}
	}

	return nil
}

// readAs is the type the reader st takes an element of sp, one of its
// typedBindings, as: nil for a map call over null, which has none.
func (g *Graph) readAs(st *syntax.CallGraphStage, sp *syntax.SplitExp) (syntax.Type, error) {
	t := g.elementOf(sp.Type)
	if t == nil && sp.Source.CallMode() != syntax.ModeNullMapCall {
		return nil, fmt.Errorf("%w: %s reads %s", errUntypedRead, st.Fqid, sp.GoString())
	}

	return t, nil
}

// ownReads is, by root, what reads its fork elements: the members nodes take
// of them, the dir each of those nodes reads, and whether a node forked on
// it reads none (bare).
type ownReads struct {
	reads map[string][]elementRead
	nodes map[string]map[string]string
	bare  map[string]bool
}

func (g *Graph) indexOwnReads() (ownReads, error) {
	out := ownReads{reads: map[string][]elementRead{}, nodes: map[string]map[string]string{}, bare: map[string]bool{}}
	taken := map[string]map[string][]syntax.Type{}

	var errs []error

	for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
		st := g.stages[fqid]

		for _, e := range g.typedBindings(st) {
			g.elementSplits(st, e.exp, func(sp *syntax.SplitExp) {
				r := rootOn(st, sp.Call)
				if r == nil || !g.readsOwn(r, sp) {
					return
				}

				t, err := g.readAs(st, sp)
				if err != nil {
					errs = append(errs, err)
				}

				if taken[r.Fqid] == nil {
					taken[r.Fqid] = map[string][]syntax.Type{}
				}

				taken[r.Fqid][fqid] = addType(taken[r.Fqid][fqid], t)
			})
		}

		for _, r := range st.ForkRoots() {
			if _, reads := taken[r.Fqid][fqid]; !reads {
				out.bare[r.Fqid] = true
			}
		}
	}

	for _, root := range slices.Sorted(maps.Keys(taken)) {
		declared, err := g.ownDeclared(g.roots[root])
		if err != nil {
			errs = append(errs, err)
		}

		out.reads[root], out.nodes[root] = g.elementReads(root, declared, taken[root])
	}

	return out, errors.Join(errs...)
}

// ownDeclared are the types root's fork elements are declared as: its own
// source's element, or those of its literal's (literalRefs).
func (g *Graph) ownDeclared(root *syntax.CallGraphStage) ([]syntax.Type, error) {
	if src, ok := splitSourceOf(root.Split().Value); ok {
		t, err := g.elementOfRef(src.ref, len(src.outer))

		return []syntax.Type{t}, err
	}

	var out []syntax.Type

	for _, ref := range g.literalRefs(root) {
		t, err := g.elementOfRef(ref, 0)
		if err != nil {
			return nil, err
		}

		out = append(out, t)
	}

	return out, nil
}

// ownElements are the dirs of the fork elements st reads, in the order of
// its roots.
func (g *Graph) ownElements(st *syntax.CallGraphStage) []string {
	out := []string{}

	for _, r := range st.ForkRoots() {
		if dir, ok := g.own.nodes[r.Fqid][st.Fqid]; ok {
			out = append(out, dir)
		}
	}

	return out
}

func rootOn(st *syntax.CallGraphStage, call *syntax.CallStm) *syntax.CallGraphStage {
	for _, r := range st.ForkRoots() {
		if r.Call() == call {
			return r
		}
	}

	return nil
}

// readsOwn reports whether sp, a split over root, reads at any fork the
// output whose element root's fork element carries there, as the resolver
// serves one (resolver.stagedElement).
func (g *Graph) readsOwn(root *syntax.CallGraphStage, sp *syntax.SplitExp) bool {
	src, ok := splitSourceOf(sp.Value)
	if ok && g.ownSource(root, src) {
		return true
	}

	own := g.literalRefs(root)
	found := false

	literalLeaves(sp.Value, 0, func(v syntax.Exp, _ int) syntax.Exp {
		ref, _, ok := partnerSource(&syntax.SplitExp{Value: v})
		found = found || ok && slices.ContainsFunc(own, func(x *syntax.RefExp) bool { return x.Id == ref.Id && x.OutputId == ref.OutputId })

		return v
	})

	return found
}

// addType is ts, in name order, with t added if set and new.
func addType(ts []syntax.Type, t syntax.Type) []syntax.Type {
	if t == nil {
		return ts
	}

	i, ok := slices.BinarySearchFunc(ts, t, compareTypes)
	if ok {
		return ts
	}

	return slices.Insert(ts, i, t)
}

func compareTypes(a, b syntax.Type) int { return strings.Compare(typeName(a), typeName(b)) }

func typeName(t syntax.Type) string {
	id := t.TypeId()

	return id.String()
}

func typeNames(ts []syntax.Type) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = typeName(t)
	}

	return out
}

// elementOfRef is the type of the elements of ref's output, or, below 0
// depth, of the rows depth calls choose of it.
func (g *Graph) elementOfRef(ref *syntax.RefExp, depth int) (syntax.Type, error) {
	up, err := g.Stage(ref.Id)
	if err != nil {
		return nil, err
	}

	outs := syntax.ResolvedBinding{Exp: &syntax.NullExp{}, Type: g.types.Get(syntax.TypeId{Tname: up.Call().DecId})}

	b, err := outs.BindingPath(ref.OutputId, nil, g.types)
	if err != nil {
		return nil, fmt.Errorf("type of %s.%s: %w", ref.Id, ref.OutputId, err)
	}

	t := g.elementOf(b.Type)
	for range depth {
		t = g.elementOf(t)
	}

	if t == nil {
		return nil, fmt.Errorf("%w: %s.%s is no collection %d deep", errShape, ref.Id, ref.OutputId, depth+1)
	}

	return t, nil
}

// elementTypeOf is the elementType of a t whose readers take r of it.
func elementTypeOf(t syntax.Type, r elementRead) elementType {
	params := make([]*syntax.StructMember, 1, 1+len(r.types))
	params[0] = &syntax.StructMember{Id: elementField, Tname: t.TypeId()}

	for _, as := range r.types {
		params = append(params, &syntax.StructMember{Id: elementField, Tname: as.TypeId()})
	}

	return elementType{params: params, reads: r.types, declared: t, paths: r.paths}
}

// bundle writes v, an element of type typ, as the element bundle dir, its
// leaves that reads holds as the writer's opts say or named by reference.
func (w forkWriter) bundle(dir string, v any, typ elementType, reads func(string) bool) error {
	opts := w.opts
	opts.Reads, opts.ReadAs = reads, typ.views()

	refs, err := shim.WriteItem(dir, map[string]any{elementField: v}, typ.params[:1], w.tbl, opts, w.staged)
	if err != nil {
		return fmt.Errorf("write element %s: %w", dir, err)
	}

	*w.refs = append(*w.refs, shim.RefRecords(dir, refs)...)

	return nil
}
