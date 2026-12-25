package gen

import (
	"math/rand/v2"
	"slices"
)

// memberStream sets the generator of a program's member reads apart, as
// shapeStream does its call shapes'.
const memberStream = 3 << 32

// FeatureMemberReads is the feature of a program with a call output, whose
// struct holds files, that one reader takes a member of and another whole.
const FeatureMemberReads = "shape:member-beside-whole"

// memberMade is the output of a stage of struct outputs that a reader of
// addMemberReads takes, and the struct it holds.
type memberMade struct {
	call string
	out  Param
	of   *Struct
}

// addMemberReads appends to the entry pipeline top, for some seeds, a stage
// that returns a struct, alone, in an array and in a map, and calls and
// returns that each read all of one of those or a member of it, one deep or
// two, as a value, a gate or what a map call's forks split. Each task stages
// the files of the members it reads, which only a run without a shared work
// dir shows.
func (g *generator) addMemberReads(top *pipeGen) {
	g.r = rand.New(rand.NewPCG(g.prog.Seed, memberStream|g.prog.Attempt))

	if !g.chance(pctMemberReads) {
		return
	}

	s := g.memberStruct()
	mk := g.shapeStage([]Param{{Name: g.name("i"), Type: Type{Base: typeInt}}}, Type{})
	mk.Split = g.chance(pctSplitStage)

	one := Type{Base: s.Name}
	many, _ := one.MapOf()

	for _, t := range []Type{one, one.ArrayOf(), many} {
		mk.Out = append(mk.Out, Param{Name: g.name("o"), Type: t})
	}

	top.p.Calls = append(top.p.Calls, &Call{Callee: mk.Name, ID: mk.Name, Bindings: []*Binding{{Name: mk.In[0].Name, Value: g.scalar(typeInt)}}})
	top.modes[mk.Name] = forkNone

	from := memberMade{call: mk.Name, out: mk.Out[1+g.index(len(mk.Out)-1)], of: s}
	top.readElement(ref(from.call, from.out.Name), from.out.Type)

	for i := range g.between(minMemberReaders, maxMemberReaders) {
		// The first reads the output another reads whole.
		if i > 0 {
			from.out = mk.Out[1+g.index(len(mk.Out)-1)]
		}

		top.readMember(from)
	}
}

// memberStruct declares a struct of two files, a string, a flag and an inner
// struct of a file and an int.
func (g *generator) memberStruct() *Struct {
	file := Type{Base: g.fileBase()}
	inner := &Struct{Name: g.name("S"), Fields: []Param{
		{Name: g.name("f"), Type: file},
		{Name: g.name("f"), Type: Type{Base: typeInt}},
	}}
	s := &Struct{Name: g.name("S"), Fields: []Param{
		{Name: g.name("f"), Type: file},
		{Name: g.name("f"), Type: file.ArrayOf()},
		{Name: g.name("f"), Type: Type{Base: typeString}},
		{Name: g.name("f"), Type: Type{Base: inner.Name}},
		{Name: g.name("f"), Type: boolType()},
	}}
	g.prog.Structs = append(g.prog.Structs, inner, s)

	return s
}

// member draws a member of m's struct and its type through m.
func (g *generator) member(m memberMade) (*Expr, Type) {
	f := m.of.Fields[g.index(len(m.of.Fields))]
	path := []string{m.out.Name, f.Name}

	if in, ok := g.prog.fields(f.Type.Base); ok && g.chance(pctInnerMember) {
		f = in[g.index(len(in))]
		path = append(path, f.Name)
	}

	// Every collection of memberStruct's fields is an array, which any
	// output projects.
	t, _ := m.out.Type.project(f.Type)

	return ref(m.call, path...), t
}

// readMember reads a member of m: a stage call takes it, or a map call
// splits it or takes it beside what it splits, or a return names it.
func (pg *pipeGen) readMember(m memberMade) {
	g := pg.g
	value, t := g.member(m)

	switch {
	case g.chance(pctMemberReturn):
		pg.addReturn(value, t)
	case t == boolType():
		st := g.shapeStage([]Param{{Name: g.name("i"), Type: Type{Base: typeInt}}}, Type{})
		pg.addShapeCall(&Call{
			Callee: st.Name, ID: st.Name, Disabled: value,
			Bindings: []*Binding{{Name: st.In[0].Name, Value: g.scalar(typeInt)}},
		}, forkNone)
	case (t.IsArray() || t.IsMap()) && g.chance(pctMemberSplit):
		st := g.shapeStage([]Param{{Name: g.name("i"), Type: t.Elem()}}, Type{})
		pg.addShapeCall(&Call{
			Callee: st.Name, ID: st.Name,
			Bindings: []*Binding{{Name: st.In[0].Name, Split: true, Value: value}},
		}, modeOf(t))
	default:
		pg.readElement(value, t)
	}
}

// memberReadFeatures records each call output of p that readers take both a
// member of and whole.
func memberReadFeatures(p *Program, f map[string]bool) {
	for _, pl := range p.Pipelines {
		whole, within := map[string]bool{}, map[string]bool{}

		pl.walkRefs(func(x *Expr) {
			if x.Ref == selfRef || len(x.Path) == 0 {
				return
			}

			key := x.Ref + "." + x.Path[0]

			if t, ok := p.exprType(pl, ref(x.Ref, x.Path[0])); ok && p.isStruct(t.Base) && p.hasFiles(t) {
				whole[key] = whole[key] || len(x.Path) == 1
				within[key] = within[key] || len(x.Path) > 1
			}
		})

		for key := range whole {
			f[FeatureMemberReads] = f[FeatureMemberReads] || whole[key] && within[key]
		}
	}
}

// walkRefs visits every ref a binding, gate or return of pl holds.
func (pl *Pipeline) walkRefs(visit func(*Expr)) {
	bindings := slices.Clone(pl.Return)

	for _, c := range pl.Calls {
		bindings = append(bindings, c.Bindings...)

		if c.Disabled != nil {
			visit(c.Disabled)
		}
	}

	for _, b := range bindings {
		b.Value.walk(func(x *Expr) {
			if x.Kind == ExprRef {
				visit(x)
			}
		})
	}
}
