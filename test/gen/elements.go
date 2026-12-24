package gen

import (
	"math/rand/v2"
	"slices"
)

// elementStream sets the generator of a program's element reads apart, as
// shapeStream does its call shapes'.
const elementStream = 2 << 32

// FeatureElementReads is the feature of a program addElementReads adds to.
const FeatureElementReads = "shape:element-reads"

// addElementReads appends to the entry pipeline top, for some seeds, map
// calls whose forks read one element of a stage output at several types: a
// struct as an untyped map beside one of its files in a literal, and a
// string, which names a file, as that file. Each decides which files the
// element needs, which only a run without a shared work dir shows.
func (g *generator) addElementReads(top *pipeGen) {
	g.r = rand.New(rand.NewPCG(g.prog.Seed, elementStream|g.prog.Attempt))

	if !g.chance(pctElementReads) {
		return
	}

	file := Type{Base: g.fileBase()}
	s := &Struct{Name: g.name("S"), Fields: []Param{
		{Name: g.name("f"), Type: file},
		{Name: g.name("f"), Type: Type{Base: typeString}},
	}}
	g.prog.Structs = append(g.prog.Structs, s)

	// Two outputs of one stage, whose lengths agree: a map call's forks come
	// from one, and it zips the other.
	made := Type{Base: s.Name, Arr: 1}
	mk := g.shapeStage([]Param{{Name: g.name("i"), Type: Type{Base: typeInt}}}, made)
	mk.PathStrings = true
	mk.Out = append(mk.Out, Param{Name: g.name("o"), Type: made})
	top.p.Calls = append(top.p.Calls, &Call{Callee: mk.Name, ID: mk.Name, Bindings: []*Binding{{Name: mk.In[0].Name, Value: g.scalar(typeInt)}}})
	top.modes[mk.Name] = forkNone

	top.readElements(mk, s)

	if g.chance(pctSplitStrings) {
		top.splitStrings(mk, s)
	}
}

// readElements maps a new sub pipeline over mk's outputs, whose calls each
// read an element of one its own way.
func (pg *pipeGen) readElements(mk *Stage, s *Struct) {
	g := pg.g
	pl := &Pipeline{Name: g.name("P")}
	call := &Call{Callee: pl.Name, ID: pl.Name}

	for _, o := range mk.Out[1:] {
		in := Param{Name: g.name("p"), Type: o.Type.Elem()}
		pl.In = append(pl.In, in)
		call.Bindings = append(call.Bindings, &Binding{Name: in.Name, Split: true, Value: ref(mk.Name, o.Name)})
	}

	sub := &pipeGen{g: g, p: pl, modes: map[string]forkMode{}}
	whole := pl.In[g.index(len(pl.In))].Name
	sub.readElement(ref(selfRef, whole), Type{Base: typeMap})

	for range g.between(minElementReaders, maxElementReaders) - 1 {
		sub.readElement(g.elementRead(pl.In[g.index(len(pl.In))].Name, s))
	}

	pl.In = slices.DeleteFunc(pl.In, func(q Param) bool { return !g.prog.inputUsed(pl, q.Name) })
	call.Bindings = slices.DeleteFunc(call.Bindings, func(b *Binding) bool { return paramIndex(pl.In, b.Name) < 0 })
	g.prog.Pipelines = append(g.prog.Pipelines, pl)

	pg.addShapeCall(call, forkArray)
}

// readElement calls a new stage that takes value as type t.
func (pg *pipeGen) readElement(value *Expr, t Type) {
	st := pg.g.shapeStage([]Param{{Name: pg.g.name("i"), Type: t}}, Type{})
	pg.addShapeCall(&Call{Callee: st.Name, ID: st.Name, Bindings: []*Binding{{Name: st.In[0].Name, Value: value}}}, forkNone)
}

// elementReadKind is how a call reads a file of a struct.
type elementReadKind int

const (
	readLeaf elementReadKind = iota
	readInArray
	readInMap
	// readNarrowed is the struct with its string a file.
	readNarrowed
	numElementReads
)

// elementRead draws a read of the input in, a struct s of a file and a
// string that names one, and the type a stage takes it as.
func (g *generator) elementRead(in string, s *Struct) (*Expr, Type) {
	file := s.Fields[0].Type
	leaf := ref(selfRef, in, s.Fields[g.index(len(s.Fields))].Name)

	switch elementReadKind(g.index(int(numElementReads))) {
	case readLeaf:
		return leaf, file
	case readInArray:
		return &Expr{Kind: ExprArray, Elems: []*Expr{leaf}}, file.ArrayOf()
	case readInMap:
		t, _ := file.MapOf()

		return &Expr{Kind: ExprMap, Keys: []string{"k"}, Elems: []*Expr{leaf}}, t
	default:
		as := &Struct{Name: g.name("S"), Fields: []Param{{Name: s.Fields[1].Name, Type: file}}}
		g.prog.Structs = append(g.prog.Structs, as)

		return ref(selfRef, in), Type{Base: as.Name}
	}
}

// splitStrings maps a stage of file inputs over the strings of mk's outputs.
func (pg *pipeGen) splitStrings(mk *Stage, s *Struct) {
	g := pg.g
	c := &Call{}
	made := mk.Out[1:]
	in := make([]Param, 0, len(made))

	for _, o := range made {
		q := Param{Name: g.name("i"), Type: s.Fields[0].Type}
		in = append(in, q)
		c.Bindings = append(c.Bindings, &Binding{Name: q.Name, Split: true, Value: ref(mk.Name, o.Name, s.Fields[1].Name)})
	}

	st := g.shapeStage(in, Type{})
	c.Callee, c.ID = st.Name, st.Name
	pg.addShapeCall(c, forkArray)
}

// elementReadFeatures records the element reads of p: a stage that writes
// strings naming files, a struct input one call takes as an untyped map and
// another reads within a literal, and a string one takes as a file.
func elementReadFeatures(p *Program, f map[string]bool) {
	if slices.ContainsFunc(p.Stages, func(s *Stage) bool { return s.PathStrings }) {
		f[FeatureElementReads] = true
	}

	for _, pl := range p.Pipelines {
		whole, within := map[string]bool{}, map[string]bool{}

		for _, c := range pl.Calls {
			in, _ := p.calleeIO(c.Callee)

			for _, b := range c.Bindings {
				if i := paramIndex(in, b.Name); i >= 0 {
					p.bindingReads(pl, in[i].Type, b.Value, whole, within, f)
				}
			}
		}

		for name := range whole {
			if within[name] {
				f["shape:untyped-map-beside-literal"] = true
			}
		}
	}
}

// bindingReads records the inputs of pl that value, bound to a t, reads
// whole as an untyped map or within a literal, and a string it reads as a
// file.
func (p *Program) bindingReads(pl *Pipeline, t Type, value *Expr, whole, within, f map[string]bool) {
	if t.Base == typeMap && value.Ref == selfRef {
		whole[value.Path[0]] = true
	}

	value.walk(func(x *Expr) {
		if x.Kind != ExprRef {
			return
		}

		if x != value && x.Ref == selfRef {
			within[x.Path[0]] = true
		}

		if from, ok := p.exprType(pl, x); ok && from.Base == typeString && p.isFileBase(t.Base) {
			f["shape:string-as-file"] = true
		}
	})
}
