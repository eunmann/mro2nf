package cg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/martian-lang/martian/martian/syntax"
)

// specDigest identifies a stage node's resolved spec: its stage's code,
// resources and parameters, its bindings, disable bindings and fork roots
// in Martian's own JSON form of a call graph, what its post writes for its
// readers, and the definitions of the types those name.
func (g *Graph) specDigest(st *syntax.CallGraphStage) (string, error) {
	s, ok := st.Callable().(*syntax.Stage)
	if !ok {
		return "", fmt.Errorf("%s: %w: not a stage", st.Fqid, ErrShapeUnsupported)
	}

	readers, err := g.postReaders(st)
	if err != nil {
		return "", err
	}

	defs := g.typeDefs()
	spec := map[string]any{
		"readers":   readers,
		"stage":     s.Id,
		"split":     s.Split,
		"src":       []any{s.Src.Type, s.Src.Path, s.Src.Args},
		"in":        inTypes(s.InParams, defs),
		"out":       outTypes(s.OutParams, defs),
		"chunk_in":  inTypes(s.ChunkIns, defs),
		"chunk_out": outTypes(s.ChunkOuts, defs),
		"bindings":  st.ResolvedInputs(),
		"disabled":  st.Disabled(),
		"roots":     st.ForkRoots(),
	}

	defs.addReaders(readers)

	for _, root := range st.ForkRoots() {
		defs.addSplit(root.Split())
	}

	for _, b := range st.ResolvedInputs() {
		if b.Type != nil {
			defs.add(b.Type.TypeId())
		}
	}

	spec["types"] = defs.structs

	if r := s.Resources; r != nil {
		spec["resources"] = []any{r.Threads, r.MemGB, r.VMemGB, r.Special, r.StrictVolatile}
	}

	raw, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("spec of %s: %w", st.Fqid, err)
	}

	sum := sha256.Sum256(raw)

	return hex.EncodeToString(sum[:]), nil
}

// typeDefs are the definitions of the structs a node's types name, their
// members' structs too, each by its name: a struct's name alone does not
// tell a task cached before its definition changed from one run after.
type typeDefs struct {
	lookup  *syntax.TypeLookup
	structs map[string][]string
}

func (g *Graph) typeDefs() typeDefs {
	return typeDefs{lookup: g.types, structs: map[string][]string{}}
}

// add adds the struct id names, whatever collection of it id is, and those
// its members name.
func (d typeDefs) add(id syntax.TypeId) {
	if _, ok := d.structs[id.Tname]; ok {
		return
	}

	t, ok := d.lookup.Get(syntax.TypeId{Tname: id.Tname}).(*syntax.StructType)
	if !ok {
		return
	}

	d.structs[id.Tname] = make([]string, len(t.Members))
	for i, m := range t.Members {
		d.structs[id.Tname][i] = memberSpec(m)
		d.add(m.Tname)
	}
}

func (d typeDefs) addSplit(sp *syntax.SplitExp) {
	if sp != nil && sp.Type != nil {
		d.add(sp.Type.TypeId())
	}
}

// addReaders adds the types of the splits r's post writes elements of.
func (d typeDefs) addReaders(r postReaders) {
	for _, fed := range r.Roots {
		d.addSplit(fed.Root.Split)
		d.addReads(fed.reads)

		for _, o := range fed.Outer {
			d.addSplit(o.Split)
		}
	}

	for _, z := range r.Partners {
		d.addReads(z.reads)
	}
}

func (d typeDefs) addReads(reads []elementRead) {
	for _, r := range reads {
		d.addTypes(r.types)
	}
}

func (d typeDefs) addTypes(ts []syntax.Type) {
	for _, t := range ts {
		d.add(t.TypeId())
	}
}

func inTypes(ps *syntax.InParams, defs typeDefs) []string {
	if ps == nil {
		return nil
	}

	out := make([]string, len(ps.List))
	for i, p := range ps.List {
		t := p.GetTname()
		out[i] = p.GetId() + " " + t.String()
		defs.add(t)
	}

	return out
}

func outTypes(ps *syntax.OutParams, defs typeDefs) []string {
	if ps == nil {
		return nil
	}

	out := make([]string, len(ps.List))
	for i, p := range ps.List {
		out[i] = memberSpec(&p.StructMember)
		defs.add(p.Tname)
	}

	return out
}

// memberSpec is an output's or a struct member's name, type and, of a file
// one, the file name mrp gives it (core/stage.go makeOutArg), without the
// source location its declaration carries.
func memberSpec(m *syntax.StructMember) string {
	spec := m.Id + " " + m.Tname.String()
	if name := m.GetOutFilename(); name != "" {
		spec += " " + name
	}

	return spec
}
