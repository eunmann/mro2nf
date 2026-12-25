package gen

import (
	"math/rand/v2"
	"slices"
)

// rowZipStream sets the generator of a program's zipped rows apart, as
// shapeStream does its call shapes'.
const rowZipStream = 4 << 32

// FeatureRowZips is the feature of a program that maps a call over the rows
// of two stages' nested outputs, within which a call maps over one row.
const FeatureRowZips = "shape:rows-of-two-stages"

// addRowZips appends to the entry pipeline top, for some seeds, two stages
// that return struct rows of the same lengths, and a map call over the rows
// of both, whose sub pipeline maps over a row of either, zips it with the
// other's or with what such a call returns, and reads members of them.
func (g *generator) addRowZips(top *pipeGen) {
	g.r = rand.New(rand.NewPCG(g.prog.Seed, rowZipStream|g.prog.Attempt))

	if !g.chance(pctRowZips) {
		return
	}

	s := g.memberStruct()
	row := Type{Base: s.Name, Arr: 1}
	rows := row.ArrayOf()

	if g.chance(pctSplitMap) {
		rows, _ = row.MapOf()
	}

	pl := &Pipeline{Name: g.name("P")}
	call := &Call{Callee: pl.Name, ID: pl.Name}
	lengths := g.name("L")

	for range rowStages {
		mk := g.shapeStage([]Param{{Name: g.name("i"), Type: Type{Base: typeInt}}}, rows)
		mk.Lengths = lengths
		top.p.Calls = append(top.p.Calls, &Call{Callee: mk.Name, ID: mk.Name, Bindings: []*Binding{{Name: mk.In[0].Name, Value: g.scalar(typeInt)}}})
		top.modes[mk.Name] = forkNone

		in := Param{Name: g.name("p"), Type: row}
		pl.In = append(pl.In, in)
		call.Bindings = append(call.Bindings, &Binding{Name: in.Name, Split: true, Value: ref(mk.Name, mk.Out[1].Name)})
	}

	sub := &pipeGen{g: g, p: pl, modes: map[string]forkMode{}}
	sub.mapRows(s)

	g.prog.Pipelines = append(g.prog.Pipelines, pl)
	top.p.Calls = append(top.p.Calls, call)
	top.modes[call.ID] = modeOf(rows)

	// The call whole: mrp fails to resolve an output of the entry pipeline
	// that names one member of it ("unexpected merge expression").
	if t, ok := (Type{Base: pl.Name}).lift(modeOf(rows)); ok {
		top.addReturn(ref(call.ID), t)
	}
}

// mapRows adds to pg, whose inputs are the two rows of structs s, the map
// calls over their elements, and reads of both, so each is an input used.
func (pg *pipeGen) mapRows(s *Struct) {
	g := pg.g
	last := pg.mapRow(s, nil)

	if g.chance(pctZipSibling) {
		pg.mapRow(s, last)
	}

	for _, in := range pg.p.In {
		for range g.between(1, maxRowReaders) {
			pg.readMember(memberMade{call: selfRef, out: in, of: s})
		}
	}
}

// mapRow maps a new stage over the elements of a row, or of a member of each,
// zipped, for some, with those of the other row, and with sibling, the
// collection another call over a row returned, and gives it a member of a
// row whole. It returns the collection its forks return.
func (pg *pipeGen) mapRow(s *Struct, sibling *Expr) *Expr {
	g := pg.g
	c := &Call{}

	var in []Param

	bind := func(value *Expr, t Type, split bool) {
		in = append(in, Param{Name: g.name("i"), Type: t})
		c.Bindings = append(c.Bindings, &Binding{Name: in[len(in)-1].Name, Split: split, Value: value})
	}

	first := g.index(len(pg.p.In))
	order := []Param{pg.p.In[first], pg.p.In[1-first]}

	for i, row := range order {
		if i > 0 && !g.chance(pctZip) {
			continue
		}

		value, t := ref(selfRef, row.Name), row.Type
		if g.chance(pctRowMember) {
			value, t = g.member(memberMade{call: selfRef, out: row, of: s})
		}

		bind(value, t.Elem(), true)
	}

	// mrp takes the forks from the first collection split, and finds none of
	// a call within the same sub pipeline.
	if sibling != nil {
		bind(sibling, Type{Base: typeString}, true)
	}

	if g.chance(pctRowMember) {
		value, t := g.member(memberMade{call: selfRef, out: order[g.index(len(order))], of: s})
		bind(value, t, false)
	}

	st := g.shapeStage(in, Type{})
	c.Callee, c.ID = st.Name, st.Name
	pg.addShapeCall(c, forkArray)

	return ref(c.ID, seenOut)
}

// rowZipFeatures records a map call of p that zips outputs of two stages, whose
// pipeline maps a call over an input it splits.
func rowZipFeatures(p *Program, f map[string]bool) {
	for _, pl := range p.Pipelines {
		for _, c := range pl.Calls {
			sub := p.pipeline(c.Callee)
			if sub == nil {
				continue
			}

			from, split := map[string]bool{}, map[string]bool{}

			for _, b := range c.Bindings {
				if b.Split && b.Value.Kind == ExprRef && p.isStageCall(pl, b.Value.Ref) {
					from[b.Value.Ref], split[b.Name] = true, true
				}
			}

			f[FeatureRowZips] = f[FeatureRowZips] || len(from) > 1 && slices.ContainsFunc(sub.Calls, func(in *Call) bool {
				return slices.ContainsFunc(in.Bindings, func(b *Binding) bool {
					return b.Split && b.Value.Kind == ExprRef && b.Value.Ref == selfRef && split[b.Value.Path[0]]
				})
			})
		}
	}
}

// isStageCall reports whether id names a call pl makes, not a map call, of a
// stage.
func (p *Program) isStageCall(pl *Pipeline, id string) bool {
	return slices.ContainsFunc(pl.Calls, func(c *Call) bool { return c.ID == id && !c.IsMap() && p.stage(c.Callee) != nil })
}
