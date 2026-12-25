package cg

import (
	"maps"
	"slices"

	"github.com/martian-lang/martian/martian/syntax"
)

// bindingWalk walks bindings as the stage outs they read, the one walk
// both a reader's reads (Read) and the instances they read (ReadPattern)
// come from, so the two cannot disagree on what a binding reads. It visits
// each reference to stage outs with the splits over the reader's roots that
// enclose it.
type bindingWalk struct {
	g      *Graph
	reader *readerSplits
	visit  func(ref readRef, ctx []splitCtx)
	// zip, if set, is called with each partner an element of a literal is
	// (readerSplits.element), within the splits that enclose it.
	zip func(p partner, ctx []splitCtx)
	// whole, if set, is called with each reader root whose split reads more
	// of a stage's outs than its element.
	whole func(root *syntax.CallGraphStage)
	// count, if set, is called in visit's place with each root whose counts
	// serve a read of the collection its forks come from (countedBy), ref.
	count func(root *syntax.CallGraphStage, ref *syntax.RefExp, ctx []splitCtx)
	// gathers are the calls whose forks the merges about the expression
	// walked gather.
	gathers []*syntax.CallStm
}

// readRef is a reference to stage outs and the type its reader takes it as,
// nil for a gate or a count, which read it as declared.
type readRef struct {
	exp *syntax.RefExp
	typ syntax.Type
}

// splitCtx is an enclosing split over the reader root root, at its element
// at idx, the ordinal ord of the n elements of the split's literal, or at
// the merge of root merge's forks, whose elements no ordinal names.
type splitCtx struct {
	root  *syntax.CallGraphStage
	idx   syntax.CollectionIndex
	keys  map[string]syntax.Exp
	ord   int
	n     int
	merge *syntax.CallGraphStage
}

// readerSplits are the splits of one reader's bindings the walk tells
// apart: those a staged element serves, and those over the reader's own
// roots, own. Of a split of the literal of collections a root's own forks
// come from, which the root's fork element serves too, literal is what else
// it reads (ownLiteral), and of a split of any other such literal, element
// is the partner a split of one of its collections is, if set. A nil one is
// the pipeline outs', which have none.
type readerSplits struct {
	served  func(*syntax.SplitExp) bool
	literal func(*syntax.SplitExp) (syntax.Exp, bool)
	element func(*syntax.SplitExp) (partner, bool)
	own     syntax.ForkRootList
}

// readerSplitsOf are st's splits: a split of a stage output, or of a row of
// one, other than a root's own source (partnerOf), or of the output, or
// row, a stage-fed root's forks come from, is served by the staged partner
// or fork element.
func (g *Graph) readerSplitsOf(st *syntax.CallGraphStage) *readerSplits {
	in := &readerSplits{own: st.ForkRoots()}
	in.served = func(x *syntax.SplitExp) bool { return g.servedSplit(st, x) }
	in.literal = func(x *syntax.SplitExp) (syntax.Exp, bool) {
		if r := in.root(x.Call); r != nil {
			return g.ownLiteral(r, x.Value)
		}

		return nil, false
	}
	in.element = func(x *syntax.SplitExp) (partner, bool) { return g.partnerOf(st, x) }

	return in
}

// forkRoots are the roots the reader is forked on, none for the pipeline's
// outs.
func (in *readerSplits) forkRoots() syntax.ForkRootList {
	if in == nil {
		return nil
	}

	return in.own
}

// root is the reader's root on call, nil when it is not forked on call.
func (in *readerSplits) root(call *syntax.CallStm) *syntax.CallGraphStage {
	own := in.forkRoots()

	i := slices.IndexFunc(own, func(r *syntax.CallGraphStage) bool { return r.Call() == call })
	if i < 0 {
		return nil
	}

	return own[i]
}

func (in *readerSplits) isServed(x *syntax.SplitExp) bool {
	return in != nil && in.served(x)
}

func (w *bindingWalk) exp(e boundExp, ctx []splitCtx) {
	switch x := e.exp.(type) {
	case *syntax.RefExp:
		w.visit(readRef{x, e.typ}, ctx)
	case *syntax.SplitExp:
		w.split(x, ctx)
	case *syntax.ArrayExp:
		for _, v := range x.Value {
			w.exp(boundExp{v, w.g.elementOf(e.typ)}, ctx)
		}
	case *syntax.MapExp:
		for _, k := range slices.Sorted(maps.Keys(x.Value)) {
			w.exp(boundExp{x.Value[k], w.g.memberOf(e.typ, k)}, ctx)
		}
	case *syntax.MergeExp:
		w.merge(x, e.typ, ctx)
	case *syntax.DisabledExp:
		w.gate(x.Disabled, ctx)
		w.exp(boundExp{x.Value, e.typ}, ctx)
	}
}

func (w *bindingWalk) gate(e syntax.Exp, ctx []splitCtx) { w.exp(boundExp{exp: e}, ctx) }

// split visits x: of a split a staged element serves, only its gates; of
// one over a reader root, the collection it forks.
func (w *bindingWalk) split(x *syntax.SplitExp, ctx []splitCtx) {
	switch r := w.reader.root(x.Call); {
	case w.reader.isServed(x):
		src, _ := splitSourceOf(x.Value)
		for _, gate := range src.gates {
			w.gate(gate, ctx)
		}
	case r != nil:
		v := x.Value
		if w.reader.literal != nil {
			if gates, ok := w.reader.literal(x); ok {
				v = gates
			}
		}

		w.collection(forked{r, x.Type}, v, ctx)
	default:
		w.exp(boundExp{x.Value, x.Type}, ctx)
	}
}

// merge visits x, taken as a t, where the reader resolves it. A merge over a root whose
// forks a stage fixes takes them from the root's source, as mrp does: the
// instances it gathers are no count of them, as a disabled one posts none.
// It reads what counting them reads (Graph.countAt), not the source's
// every value. Its fork node only names the node whose forks it gathers and
// constrains them (core/resolve.go:330-348 resolveMerge), so no value of it
// is read. A merge of a call whose fork one about it gathers reads that fork
// alone, taken as the whole t, as mrp does: a map call over a mapped call's
// outs, gathered where it hands them on.
func (w *bindingWalk) merge(x *syntax.MergeExp, t syntax.Type, ctx []splitCtx) {
	if w.g.mergeGathersNone(x, w.reader.forkRoots()) {
		return
	}

	if slices.Contains(w.gathers, x.GetCall()) {
		w.exp(boundExp{x.Value, t}, ctx)

		return
	}

	outer := w.gathers
	if root, ok := w.g.mergeCounted(x, w.reader.forkRoots()); ok {
		w.gathers = append(slices.Clip(outer), root.Call())
	}

	w.exp(boundExp{x.Value, w.g.elementOf(t)}, ctx)

	w.gathers = outer

	w.countReads(x, ctx)
}

// countReads visits what counting the forks the merge x gathers reads
// (Graph.mergeCounted, Graph.countAt), each at the indices of the outer
// roots the merge's constraint fixes, where the merge resolves it
// (mergeIndices), and only at the reader's own elements of the literals its
// roots split. Of the collection the forks come from it reads the forks'
// count alone, where a post writes it (countedBy).
func (w *bindingWalk) countReads(x *syntax.MergeExp, ctx []splitCtx) {
	if root, ok := w.g.mergeCounted(x, w.reader.forkRoots()); ok {
		w.rootReads(root, mergeConstraint(x), ctx)
	}
}

// rootReads is countReads of root's forks at the indices constraint fixes.
// Where another map call gathers the collection they come from, they are as
// many as that call's, whose count it visits in place of the collection.
func (w *bindingWalk) rootReads(root *syntax.CallGraphStage, constraint *syntax.RefExp, ctx []splitCtx) {
	fixed := map[*syntax.CallStm]syntax.CollectionIndex{}
	if constraint != nil {
		maps.Copy(fixed, constraint.Forks)
	}

	for _, r := range w.g.countAt(root, fixed).reads {
		in, ok := w.within(r.within, ctx)
		if !ok {
			continue
		}

		at := constrained(r.ref, fixed)

		own, counted := w.g.countedBy(root, r)
		by := w.g.forksAs(root.Split(), r.ref)

		switch {
		case counted && w.count != nil:
			w.count(own, at, in)
		case !r.gate && by != nil && w.count != nil:
			w.rootReads(by, constraint, in)
		default:
			w.visit(readRef{exp: at}, in)
		}
	}
}

// constrained is ref at the indices fixed names of the calls it is at every
// fork of.
func constrained(ref *syntax.RefExp, fixed map[*syntax.CallStm]syntax.CollectionIndex) *syntax.RefExp {
	at := *ref
	at.Forks = maps.Clone(ref.Forks)

	if at.Forks == nil {
		at.Forks = map[*syntax.CallStm]syntax.CollectionIndex{}
	}

	for c, ix := range fixed {
		if ix == nil || ix.IndexSource() != nil {
			continue
		}

		if was := at.Forks[c]; was == nil || was.IndexSource() != nil {
			at.Forks[c] = ix
		}
	}

	return &at
}

// within is ctx and the elements at that the reader's roots split, and
// whether any fork of the reader is at all of them.
func (w *bindingWalk) within(at []literalAt, ctx []splitCtx) ([]splitCtx, bool) {
	out := slices.Clip(ctx)

	for _, l := range at {
		r := w.reader.root(l.call)
		if r == nil {
			continue
		}

		i := slices.IndexFunc(out, func(c splitCtx) bool { return c.root == r && c.merge == nil })

		switch {
		case i < 0:
			out = append(out, splitCtx{root: r, idx: l.idx, keys: l.keys, ord: l.ord, n: l.n})
		case out[i].ord != l.ord:
			return nil, false
		}
	}

	return out, true
}

// forked is a reader root a split forks, over a collection of type typ.
type forked struct {
	root *syntax.CallGraphStage
	typ  syntax.Type
}

// collection visits v, the collection a split over the reader root r forks,
// element by element. A merge there is of the forks at the reader's own
// element, one instance its fork names, so it reads the merged value and
// nothing counting the merge's forks reads, which grows with their number.
func (w *bindingWalk) collection(r forked, v syntax.Exp, ctx []splitCtx) {
	elem := w.g.elementOf(r.typ)

	switch x := v.(type) {
	case *syntax.ArrayExp:
		for i, el := range x.Value {
			w.exp(boundExp{el, elem}, append(slices.Clip(ctx), splitCtx{root: r.root, idx: ArrayIndex(i), ord: i, n: len(x.Value)}))
		}
	case *syntax.MapExp:
		keys := slices.Sorted(maps.Keys(x.Value))
		for i, k := range keys {
			w.exp(boundExp{x.Value[k], elem}, append(slices.Clip(ctx), splitCtx{root: r.root, idx: MapKey(k), keys: x.Value, ord: i, n: len(keys)}))
		}
	case *syntax.MergeExp:
		if !w.g.mergeGathersNone(x, w.reader.forkRoots()) {
			w.exp(boundExp{x.Value, elem}, append(slices.Clip(ctx), splitCtx{root: r.root, merge: x.Call}))
		}
	case *syntax.DisabledExp:
		w.gate(x.Disabled, ctx)
		w.collection(r, x.Value, ctx)
	case *syntax.SplitExp:
		if o := w.reader.root(x.Call); o != nil && !w.reader.isServed(x) {
			w.nested(r, []forked{{o, x.Type}}, x.Value, ctx)
		} else {
			w.wholly(r)
			w.split(x, ctx)
		}
	case *syntax.RefExp:
		w.wholly(r)
		w.exp(boundExp{x, r.typ}, ctx)
	default:
		w.exp(boundExp{v, r.typ}, ctx)
	}
}

func (w *bindingWalk) wholly(r forked) {
	if w.whole != nil {
		w.whole(r.root)
	}
}

// element visits v, the collection r's split forks at one element of a
// literal, ctx: where it is a stage output r's split is a partner of, only
// its gate.
func (w *bindingWalk) element(r forked, v syntax.Exp, ctx []splitCtx) {
	if w.reader.element == nil {
		w.collection(r, v, ctx)

		return
	}

	if !w.partner(r, v, ctx) {
		w.collection(r, v, ctx)
	}
}

// partner visits v, the collection r's split forks at one element of a
// literal, where it is a stage output, or a row of one, r's split is a
// partner of: only its gates. It is false for any other.
func (w *bindingWalk) partner(r forked, v syntax.Exp, ctx []splitCtx) bool {
	p, ok := w.reader.element(&syntax.SplitExp{Value: v, Call: r.root.Call(), Type: r.typ, Source: r.root.Split().Source})
	if !ok {
		return false
	}

	if w.zip != nil {
		w.zip(p, ctx)
	}

	src, _ := splitSourceOf(v)
	for _, gate := range src.gates {
		w.gate(gate, ctx)
	}

	return true
}

// rowOf is the row of v the splits over outers, the innermost root's first,
// choose.
func rowOf(v syntax.Exp, outers []forked) syntax.Exp {
	for _, o := range slices.Backward(outers) {
		v = &syntax.SplitExp{Value: v, Call: o.root.Call(), Type: o.typ, Source: o.root.Split().Source}
	}

	return v
}

// nested visits v, what the splits over the reader roots outers fork, the
// innermost root's first, into r's collections: the last of them takes the
// elements of v.
func (w *bindingWalk) nested(r forked, outers []forked, v syntax.Exp, ctx []splitCtx) {
	if len(outers) == 0 {
		w.element(r, v, ctx)

		return
	}

	if _, ok := splitSourceOf(v); ok && w.reader.element != nil && w.partner(r, rowOf(v, outers), ctx) {
		return
	}

	o, rest := outers[len(outers)-1], outers[:len(outers)-1]

	switch x := v.(type) {
	case *syntax.ArrayExp:
		for i, el := range x.Value {
			w.nested(r, rest, el, append(slices.Clip(ctx), splitCtx{root: o.root, idx: ArrayIndex(i), ord: i, n: len(x.Value)}))
		}
	case *syntax.MapExp:
		keys := slices.Sorted(maps.Keys(x.Value))
		for i, k := range keys {
			w.nested(r, rest, x.Value[k], append(slices.Clip(ctx), splitCtx{root: o.root, idx: MapKey(k), keys: x.Value, ord: i, n: len(keys)}))
		}
	case *syntax.DisabledExp:
		w.gate(x.Disabled, ctx)
		w.nested(r, outers, x.Value, ctx)
	case *syntax.SplitExp:
		if p := w.reader.root(x.Call); p != nil && !w.reader.isServed(x) {
			w.nested(r, append(slices.Clip(outers), forked{p, x.Type}), x.Value, ctx)

			return
		}

		w.wholly(r)
		w.collection(o, v, ctx)
	default:
		if len(v.FindRefs()) > 0 {
			w.wholly(r)
		}

		w.collection(o, v, ctx)
	}
}
