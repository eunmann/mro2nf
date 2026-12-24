package gen

import (
	"math/rand/v2"
	"slices"
)

// shapeStream sets the generator that draws a program's call shapes apart
// from the one that draws the rest of it, which a seed gives whatever the
// shapes are.
const shapeStream = 1 << 32

// addShapes appends to the entry pipeline top, for some seeds, map calls of
// shapes the rest of the grammar does not reach, whose forks each take
// their gate or their inner forks from one of several stage instances:
// a call gated per fork by the flag another map call over the same
// collection returns, or by a literal of several calls' flags, and a map
// call within one over a literal of several calls' collections. Some are
// within a sub pipeline of their own, which top maps.
func (g *generator) addShapes(top *pipeGen) {
	g.r = rand.New(rand.NewPCG(g.prog.Seed, shapeStream|g.prog.Attempt))

	if !g.chance(pctShapes) {
		return
	}

	// A source may read an input the pipeline dropped as unread.
	top.scope = slices.DeleteFunc(top.scope, func(s source) bool {
		return s.expr.Ref == selfRef && paramIndex(top.p.In, s.expr.Path[0]) < 0
	})

	if g.chance(pctShapesInSub) {
		top.callShapeSub()

		return
	}

	for range g.between(1, maxShapes) {
		top.addShape()
	}
}

func (pg *pipeGen) addShape() {
	switch pg.g.index(numShapes) {
	case 0:
		pg.gateByMapCall()
	case 1:
		pg.gateByLiteral()
	default:
		pg.splitLiteralOfCalls()
	}
}

// callShapeSub calls a new sub pipeline of shapes for each of a literal's
// elements, one of its inputs, on a collection each call shares.
func (pg *pipeGen) callShapeSub() {
	g := pg.g
	sub := &pipeGen{g: g, p: &Pipeline{Name: g.name("P")}, depth: 1, modes: map[string]forkMode{}}

	row, xs := Type{Base: typeInt}, Type{Base: typeInt, Arr: 1}
	rowIn := sub.input(row, nil).expr.Path[0]
	sub.input(xs, nil)
	sub.scope[len(sub.scope)-1].shape.known = true

	for range g.between(1, maxShapes) {
		sub.addShape()
	}

	sub.p.In = slices.DeleteFunc(sub.p.In, func(q Param) bool { return !g.prog.inputUsed(sub.p, q.Name) })
	g.prog.Pipelines = append(g.prog.Pipelines, sub.p)

	c := &Call{Callee: sub.p.Name, ID: sub.p.Name}
	mode := forkNone

	for _, in := range sub.p.In {
		b := &Binding{Name: in.Name}
		if in.Name == rowIn {
			b.Split, mode = true, forkArray
			b.Value = g.value(row.ArrayOf(), shape{known: true, n: g.between(minShapeForks, maxShapeForks)})
		} else {
			b.Value = g.value(in.Type, shape{})
		}

		c.Bindings = append(c.Bindings, b)
	}

	pg.addShapeCall(c, mode)
}

// addShapeCall appends c, and returns each of its outputs.
func (pg *pipeGen) addShapeCall(c *Call, mode forkMode) {
	pg.p.Calls = append(pg.p.Calls, c)
	pg.modes[c.ID] = mode

	_, outs := pg.g.prog.calleeIO(c.Callee)
	for _, o := range outs {
		if t, ok := o.Type.lift(mode); ok {
			pg.addReturn(ref(c.ID, o.Name), t)
		}
	}
}

// shapeStage declares a stage of the inputs in with the output out, if it
// has a type.
func (g *generator) shapeStage(in []Param, out Type) *Stage {
	st := &Stage{Name: g.name("ST"), In: in, Out: []Param{{Name: seenOut, Type: Type{Base: typeString}}}}
	if out.Base != "" {
		st.Out = append(st.Out, Param{Name: g.name("o"), Type: out})
	}

	g.prog.Stages = append(g.prog.Stages, st)

	return st
}

// callFor calls a new stage of one input, a value in scope, and returns a
// ref to its output, of type t.
func (pg *pipeGen) callFor(t Type) *Expr {
	g := pg.g

	in, value := Param{Name: g.name("i"), Type: Type{Base: typeInt}}, g.value(Type{Base: typeInt}, shape{})
	if s, ok := pg.pickSource(nil); ok {
		in.Type, value = s.typ, s.expr
	}

	st := g.shapeStage([]Param{in}, t)
	c := &Call{Callee: st.Name, ID: st.Name, Bindings: []*Binding{{Name: in.Name, Value: value}}}
	pg.addShapeCall(c, forkNone)

	return ref(c.ID, st.Out[1].Name)
}

// gatedSub declares a sub pipeline of a value of type t and a flag that
// gates its stage, whose output another stage may read.
func (g *generator) gatedSub(t Type) *Pipeline {
	pl := &Pipeline{Name: g.name("P"), In: []Param{{Name: g.name("p"), Type: t}, {Name: g.name("p"), Type: boolType()}}}
	st := g.shapeStage([]Param{{Name: g.name("i"), Type: t}}, Type{})
	seen := Type{Base: typeString}

	pg := &pipeGen{g: g, p: pl, modes: map[string]forkMode{}}
	pg.addShapeCall(&Call{
		Callee: st.Name, ID: st.Name, Disabled: ref(selfRef, pl.In[1].Name),
		Bindings: []*Binding{{Name: st.In[0].Name, Value: ref(selfRef, pl.In[0].Name)}},
	}, forkNone)

	if g.chance(pctReadGated) {
		after := g.shapeStage([]Param{{Name: g.name("i"), Type: seen}}, Type{})
		pg.addShapeCall(&Call{
			Callee: after.Name, ID: after.Name,
			Bindings: []*Binding{{Name: after.In[0].Name, Value: ref(st.Name, seenOut)}},
		}, forkNone)
	}

	g.prog.Pipelines = append(g.prog.Pipelines, pl)

	return pl
}

// shapedColl draws an array or typed map type of scalars, and the shape of
// a value of it with at least lo elements, as a split literal must have one.
func (g *generator) shapedColl(lo int) (Type, shape) {
	t, sh := Type{Base: g.randBase(), Arr: 1}, shape{known: true, isMap: g.chance(pctSplitMap), n: g.between(lo, maxShapeForks)}
	if sh.isMap {
		t = Type{Base: t.Base, Map: 1}
		sh.keys = g.drawKeys(sh.n, t)
	}

	return t, sh
}

// callGated maps a new gated sub pipeline over xs, of type t, and flags.
func (pg *pipeGen) callGated(xs *Expr, t Type, flags *Expr) {
	pl := pg.g.gatedSub(t.Elem())
	pg.addShapeCall(&Call{Callee: pl.Name, ID: pl.Name, Bindings: []*Binding{
		{Name: pl.In[0].Name, Split: true, Value: xs},
		{Name: pl.In[1].Name, Split: true, Value: flags},
	}}, modeOf(t))
}

// gateByMapCall gates each fork of a map call by the flag another returns
// at the same index. Their collection is one the call graph holds: mrp
// fails to zip a map call's outs with one a stage returns.
func (pg *pipeGen) gateByMapCall() {
	g := pg.g

	src, ok := pg.pickSource(func(s source) bool { return s.shape.known && (s.typ.IsArray() || s.typ.IsMap()) })
	if !ok || !g.chance(pctSplitFromScope) {
		t, sh := g.shapedColl(minMapForks)
		src = source{expr: g.value(t, sh), typ: t}
	}

	flag := g.shapeStage([]Param{{Name: g.name("i"), Type: src.typ.Elem()}}, boolType())
	mode := modeOf(src.typ)

	pg.addShapeCall(&Call{
		Callee: flag.Name, ID: flag.Name,
		Bindings: []*Binding{{Name: flag.In[0].Name, Split: true, Value: src.expr}},
	}, mode)
	pg.callGated(src.expr, src.typ, ref(flag.Name, flag.Out[1].Name))
}

// gateByLiteral gates each fork of a map call by its element of a literal
// of calls' flags and bools.
func (pg *pipeGen) gateByLiteral() {
	g := pg.g
	t, sh := g.shapedColl(minShapeForks)
	flags := &Expr{Kind: ExprArray}

	if sh.isMap {
		flags.Kind, flags.Keys = ExprMap, sh.keys
	}

	safeCall := func(s source) bool { return s.safe && s.kind == srcOut }

	for i := range sh.n {
		switch s, ok := pg.pickSource(safeCall); {
		case i > 0 && g.chance(pctLiteralElement):
			flags.Elems = append(flags.Elems, boolLit(g.chance(pctTrue)))
		case ok && g.chance(pctFanInSource):
			flags.Elems = append(flags.Elems, s.expr)
		default:
			flags.Elems = append(flags.Elems, pg.callFor(boolType()))
		}
	}

	pg.callGated(g.value(t, sh), t, flags)
}

// splitLiteralOfCalls maps a sub pipeline, which maps a stage over the
// collection it is given, over a literal of calls' collections and
// literals, some calls disabled when they run, and, for some, zipped with
// another such literal.
func (pg *pipeGen) splitLiteralOfCalls() {
	g := pg.g
	coll := Type{Base: g.randBase(), Arr: 1}
	each := Type{Base: coll.Base}

	pl := &Pipeline{Name: g.name("P"), In: []Param{{Name: g.name("p"), Type: coll}}}
	in := []Param{{Name: g.name("i"), Type: each}}

	if g.chance(pctZipLiterals) {
		pl.In = append(pl.In, Param{Name: g.name("p"), Type: coll})
		in = append(in, Param{Name: g.name("i"), Type: each})
	}

	st := g.shapeStage(in, Type{})
	stage := &Call{Callee: st.Name, ID: st.Name}

	n := g.between(minShapeForks, maxShapeForks)
	t, kind := coll.ArrayOf(), ExprArray

	var keys []string

	if g.chance(pctSplitMap) {
		t, _ = coll.MapOf()
		kind, keys = ExprMap, g.drawKeys(n, t)
	}

	call := &Call{Callee: pl.Name, ID: pl.Name}

	for i, p := range pl.In {
		stage.Bindings = append(stage.Bindings, &Binding{Name: in[i].Name, Split: true, Value: ref(selfRef, p.Name)})
		call.Bindings = append(call.Bindings, &Binding{Name: p.Name, Split: true, Value: &Expr{Kind: kind, Keys: keys, Elems: pg.collections(coll, n)}})
	}

	sub := &pipeGen{g: g, p: pl, modes: map[string]forkMode{}}
	sub.addShapeCall(stage, forkArray)
	g.prog.Pipelines = append(g.prog.Pipelines, pl)

	pg.addShapeCall(call, modeOf(t))
}

// collections are n collections of type coll, the first a call's.
func (pg *pipeGen) collections(coll Type, n int) []*Expr {
	g := pg.g
	fromCall := func(s source) bool { return s.typ == coll && s.kind == srcOut && pg.modes[s.expr.Ref] == forkNone }

	out := make([]*Expr, 0, n)

	for i := range n {
		switch s, ok := pg.pickSource(fromCall); {
		case i > 0 && g.chance(pctLiteralElement):
			out = append(out, g.literal(coll))
		case ok && g.chance(pctFanInSource):
			out = append(out, s.expr)
		case i > 0 && g.chance(pctRepeatElement):
			out = append(out, out[g.index(i)])
		case g.chance(pctGatedElement):
			off := pg.callFor(boolType())
			out = append(out, pg.callFor(coll))
			pg.p.Calls[len(pg.p.Calls)-1].Disabled = off
		default:
			out = append(out, pg.callFor(coll))
		}
	}

	return out
}
