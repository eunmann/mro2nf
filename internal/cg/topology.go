package cg

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/martian-lang/martian/martian/syntax"
)

// ErrShapeUnsupported reports a call graph shape the emitted project does
// not wire: mro2nf refuses the program rather than run it unlike mrp.
var ErrShapeUnsupported = errors.New("unsupported call graph shape")

// Topology is what a run's tasks exchange on a call graph: per stage node,
// its fork roots, the stage outs it reads and the stages whose outs disable
// it; per fork root, what feeds its forks; and what the pipeline outs read.
// Nodes are in dependency order: each follows every node it reads, the
// producers of its fork roots and its gates.
type Topology struct {
	Nodes []TopoNode `json:"nodes"`
	Roots []TopoRoot `json:"roots"`
	Outs  []Read     `json:"outs"`
}

// TopoNode is one stage node. Gates are the stages whose outs one of its
// disable bindings reads; a binding that reads none is the invocation's.
// Off marks a node the invocation disables outright, which runs nothing at
// any fork and whose outs every consumer already reads as null. Zips are
// the stage outputs it splits over one of its roots other than the one the
// root's forks come from, each staged as the one partner element at its
// index. Elements are the fork elements it reads, each of one of its roots,
// holding the members it takes of them: of any other root it gets the fork
// alone (BareDir). Of two of one root, which it reads in different
// invocations, it takes the first the run's posts write.
// Preflights are the preflight stages every instance of it waits for, each
// at every fork. Collapsible is whether an invocation's entry can fork it
// on fewer of its roots (Source.Witness), where it runs once per fork of
// those it keeps (PlanNode.Collapse).
type TopoNode struct {
	Fqid        string     `json:"fqid"`
	Stage       string     `json:"stage"`
	Split       bool       `json:"split"`
	Roots       []string   `json:"roots"`
	Reads       []Read     `json:"reads"`
	Zips        []Zip      `json:"zips"`
	Elements    []Elements `json:"elements"`
	Gates       []Gate     `json:"gates"`
	Preflights  []string   `json:"preflights"`
	Off         bool       `json:"off"`
	Collapsible bool       `json:"collapsible,omitempty"`
}

// Zip is a node's split over its root Root of node Node's output Output,
// which Node's post writes element by element (partner). Outer are the
// node's roots whose forks chose the row of the output it splits, the
// outermost collection's first, none for the output itself. Members names
// the members the node takes of the elements (Elements), and Others those it takes in other invocations: it takes the first the
// run's posts write. Patterns, where set, limit it to the node's instances
// that read the output: those at the elements that name it of a literal of
// stage outputs.
type Zip struct {
	Root     string        `json:"root"`
	Outer    []string      `json:"outer,omitempty"`
	Node     string        `json:"node"`
	Output   string        `json:"output"`
	Members  string        `json:"members,omitempty"`
	Others   []string      `json:"others,omitempty"`
	Patterns []ReadPattern `json:"patterns,omitempty"`
}

// Dir names the dir of the partner elements z reads (PartnerDir).
func (z Zip) Dir() string { return z.elements()[0].Dir() }

// Dirs are Dir and those of Others.
func (z Zip) Dirs() []string {
	return dirsOf(z.elements())
}

func dirsOf(es []Elements) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Dir()
	}

	return out
}

// Path are the node's roots at whose indices z reads its element, the
// outermost collection's first.
func (z Zip) Path() []string { return append(slices.Clone(z.Outer), z.Root) }

// elements are the elements z reads, those of Members and then of Others.
func (z Zip) elements() []Elements {
	out := make([]Elements, 1, 1+len(z.Others))
	out[0] = Elements{Of: z.name(), Members: z.Members}

	for _, m := range z.Others {
		out = append(out, Elements{Of: z.name(), Members: m})
	}

	return out
}

func (z Zip) name() string { return partnerName(z.Root, z.Node, z.Output, len(z.Outer)) }

// same reports whether z and o are of the same elements read at the same
// indices, whatever instances read them, and whichever members of them.
func (z Zip) same(o Zip) bool {
	return z.name() == o.name() && slices.Equal(z.Outer, o.Outer)
}

// or is z with the members o, one of the same elements, reads too.
func (z Zip) or(o Zip) Zip {
	for _, m := range append([]string{o.Members}, o.Others...) {
		if m != z.Members && !slices.Contains(z.Others, m) {
			z.Others = append(slices.Clip(z.Others), m)
		}
	}

	return z
}

// Gate is a stage whose outs a disable binding of a node reads. Each fork
// of the node takes the binding's value from one instance of the stage: the
// one at its own fork of the roots they share and at its ordinal of the
// root Align maps each other root of the stage to, as a map call over
// another's flags reads them. Roots are the node's roots beyond those that
// the binding is forked on: a split of the stage's outs over a map call the
// stage feeds, or of a literal of several stages' flags. The stage's post
// posts the binding's value at each of their forks (GateToken).
type Gate struct {
	Node  string            `json:"node"`
	Roots []string          `json:"roots"`
	Align map[string]string `json:"align,omitempty"`
}

// GateToken names, in a gating stage's posted gates, the instances of node
// whose binding of gate holds at the ordinals key of gate's roots. No two
// gates of a node on a stage differ in Align alone (Graph.gates).
func GateToken(node string, gate Gate, key string) string {
	return node + "@" + strings.Join(gate.Roots, ",") + "@" + key
}

// Read is the outs of one stage node a task stages: of each instance the
// outs items Fields names (outsItem), each an output or a member of one, or
// a root's counts, where Fields is nil. Patterns are the instances of the
// node each instance of the reader reads those items of (readPatterns), the
// instances any of them matches; with none, an instance reads every instance
// of the node under the roots they share. A reader has a read of a node per
// set of patterns it reads items of it by, each item in one of them. A read
// of a root's counts names their node (CountNode).
type Read struct {
	Node     string        `json:"node"`
	Fields   []string      `json:"fields"`
	Patterns []ReadPattern `json:"patterns,omitempty"`
}

// TopoRoot is one fork root: the outer roots its fork set varies with, the
// stages whose posts write its forks, each those of some outer forks
// (Graph.writers), none when the invocation's entry values fix all, whether
// its forks are a map's keys, not an array's positions, and whether the call
// fixes them at exactly one under every outer fork, or at none whatever its
// gates hold.
// Entry is whether PLAN writes forks of a root stages feed: those the entry
// fixes under some outer fork (Graph.writers), or every one, in an
// invocation where no stage fixes any (Source.Witness).
// Rows are the outer roots whose index tokens name its forks, where its
// producer posts them by the rows of an output, which the driver gives the
// outer forks other stages' outs fix (rowFeeder); none for any other root.
type TopoRoot struct {
	Fqid      string   `json:"fqid"`
	Outer     []string `json:"outer"`
	Producers []string `json:"producers"`
	Keyed     bool     `json:"keyed"`
	Single    bool     `json:"single,omitempty"`
	Empty     bool     `json:"empty,omitempty"`
	Entry     bool     `json:"entry,omitempty"`
	Rows      []string `json:"rows,omitempty"`
}

// planned reports whether PLAN writes forks of r.
func (r TopoRoot) planned() bool { return len(r.Producers) == 0 || r.Entry }

// Topology computes g's topology, failing on a shape whose data the
// stage tasks cannot exchange: a fork whose forks of a root several stages
// fix at once, or that no one stage enumerates (soleFeeders), a disable
// binding a fork of which no one stage decides, or whose fork one cannot
// tell (gateOf), or a fork root's outer root that a node forked on it is
// not forked on first.
func (g *Graph) Topology() (Topology, error) {
	t := Topology{}

	for _, fqid := range slices.Sorted(maps.Keys(g.roots)) {
		r, err := g.topoRoot(g.roots[fqid])
		if err != nil {
			return Topology{}, err
		}

		t.Roots = append(t.Roots, r)
	}

	byID := map[string]TopoNode{}

	for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
		n, err := g.topoNode(g.stages[fqid])
		if err != nil {
			return Topology{}, err
		}

		byID[fqid] = n
	}

	t.Nodes = dependencyOrder(byID, t.Roots)
	t.Outs = g.outsReads().reads(nil)

	return t, nil
}

func (g *Graph) topoRoot(root *syntax.CallGraphStage) (TopoRoot, error) {
	if err := g.soleFeeders(root); err != nil {
		return TopoRoot{}, err
	}

	sp := root.Split()
	stages, plan := g.writers(root)
	r := TopoRoot{Fqid: root.Fqid, Outer: fqids(g.outerRoots(root)), Producers: stages, Keyed: sp != nil && sp.Source.CallMode() == syntax.ModeMapCall}
	r.Entry = len(stages) > 0 && plan
	r.Single = single(root)
	r.Empty = sp != nil && emptySource(sp, sp.Source)

	if src, ok := g.rowFed[root.Fqid]; ok {
		r = g.joinRows(r, root, src)
	}

	return r, nil
}

// single reports whether the call graph fixes root's forks at one.
func single(root *syntax.CallGraphStage) bool {
	sp := root.Split()

	return sp != nil && sp.Source.KnownLength() && (sp.Source.ArrayLength() == 1 || len(sp.Source.Keys()) == 1)
}

// soleFeeders fails unless one writer, a stage's post or PLAN, enumerates
// root's forks under each outer fork (Graph.writers). A stage enumerates the
// forks of the outer roots it is not forked on, so the entry or its own outs
// must fix those, or the driver give each its row (rowFeeder), and it posts
// each of its elements once, so it is forked on no other root.
func (g *Graph) soleFeeders(root *syntax.CallGraphStage) error {
	c := g.rootCount(root)
	if c.joint {
		return sharedForks(root, c.stages, "the count of one fork reads several of them")
	}

	if _, ok := g.rowFed[root.Fqid]; ok {
		return nil
	}

	outer := g.outerRoots(root)

	if len(c.stages) == 1 && !c.static {
		if o := g.otherOuter(c.stages[0], outer); o != nil {
			return sharedForks(root, c.stages, "%s is not forked on %s, whose forks another stage's outs fix", c.stages[0], o.Fqid)
		}

		return nil
	}

	if err := g.enumerate(root, c.stages, outer); err != nil {
		return err
	}

	if len(c.stages) > 0 && !c.static {
		return nil
	}

	for i, o := range slices.Backward(outer) {
		oc := g.rootCount(o)
		if err := g.enumerate(root, oc.stages, outer[:i]); err != nil {
			return err
		}

		if len(oc.stages) > 0 && !oc.static {
			break
		}
	}

	return nil
}

func sharedForks(root *syntax.CallGraphStage, stages []string, format string, args ...any) error {
	return fmt.Errorf("%w: the forks of %s are fixed by the outs of %s: %s; map over a collection one stage returns", ErrShapeUnsupported,
		root.Fqid, strings.Join(stages, " and "), fmt.Sprintf(format, args...))
}

// otherOuter is the first of outer, the outer roots of a root node alone
// feeds, whose forks node's post cannot enumerate: node is not forked on it,
// and a stage whose outs the post does not hold fixes them. It is nil where
// the post enumerates all, or fails on a root node is forked on that the
// fed one does not vary with, which has one fork or none it can tell.
func (g *Graph) otherOuter(node string, outer syntax.ForkRootList) *syntax.CallGraphStage {
	own, held := fqids(g.stages[node].ForkRoots()), append(g.postGates(node), node)

	for _, o := range outer {
		if !slices.Contains(own, o.Fqid) && !subset(held, g.rootCountRefs(o)) {
			return o
		}
	}

	return nil
}

// enumerate fails unless each of stages enumerates the forks of the outer
// roots before of root, and posts each fork of root once.
func (g *Graph) enumerate(root *syntax.CallGraphStage, stages []string, before syntax.ForkRootList) error {
	outer := fqids(g.outerRoots(root))

	for _, p := range stages {
		st, err := g.Stage(p)
		if err != nil {
			return err
		}

		own := fqids(st.ForkRoots())
		if i := slices.IndexFunc(own, func(r string) bool { return !slices.Contains(outer, r) }); i >= 0 {
			return sharedForks(root, stages, "%s is forked on %s, which they do not vary with", p, own[i])
		}

		for _, o := range before {
			if !slices.Contains(own, o.Fqid) && slices.ContainsFunc(g.rootCountRefs(o), func(s string) bool { return s != p }) {
				return sharedForks(root, stages, "%s is not forked on %s, whose forks a stage's outs fix", p, o.Fqid)
			}
		}
	}

	return nil
}

// emptySource reports whether src, the source of split sp, expands to no
// fork whatever the gates it holds evaluate to, case for case as mrp
// expands it (core/fork.go:1412 expandForkPartFromSource, 1441
// expandForkPartFromExp): a disabled source has none, and an enabled one
// the forks of its value, here an empty or null literal.
func emptySource(sp *syntax.SplitExp, src syntax.MapCallSource) bool {
	switch s := src.(type) {
	case *syntax.MergeExp:
		return s.ForkNode == nil && emptySource(sp, s.MergeOver)
	case *syntax.MapCallSet:
		return s.Master != nil && emptySource(sp, s.Master)
	case syntax.Exp:
		return emptyExp(sp, s)
	default:
		return false
	}
}

// emptyExp is emptySource of an expression source.
func emptyExp(sp *syntax.SplitExp, e syntax.Exp) bool {
	switch s := e.(type) {
	case *syntax.DisabledExp:
		if d, ok := s.Disabled.(*syntax.SplitExp); ok && d.Call == sp.Call {
			return false
		}

		return emptyExp(sp, s.Value)
	case *syntax.MergeExp:
		return s.ForkNode == nil && emptySource(sp, s.MergeOver)
	case *syntax.NullExp:
		return true
	case *syntax.ArrayExp:
		return len(s.Value) == 0
	case *syntax.MapExp:
		return len(s.Value) == 0
	default:
		return false
	}
}

func (g *Graph) topoNode(st *syntax.CallGraphStage) (TopoNode, error) {
	s, ok := st.Callable().(*syntax.Stage)
	if !ok {
		return TopoNode{}, fmt.Errorf("%s: %w: not a stage", st.Fqid, ErrShapeUnsupported)
	}

	n := TopoNode{Fqid: st.Fqid, Stage: s.Id, Split: s.Split, Roots: fqids(st.ForkRoots())}

	for i, r := range st.ForkRoots() {
		outer := fqids(g.outerRoots(r))
		if _, ok := g.rowFed[r.Fqid]; ok {
			outer = g.allOuter(r)
		}

		for _, o := range outer {
			if !slices.Contains(n.Roots[:i], o) {
				return TopoNode{}, fmt.Errorf("%w: %s is forked on %s before %s, whose forks vary with it", ErrShapeUnsupported, st.Fqid, r.Fqid, o)
			}
		}
	}

	if err := g.elementwise(st); err != nil {
		return TopoNode{}, err
	}

	n.Reads, n.Zips = g.nodeReads(st), g.nodeZips(st)
	n.Elements = g.ownElements(st)
	n.Preflights = g.preflights(st)

	gates, err := g.gates(st)
	if err != nil {
		return TopoNode{}, err
	}

	n.Gates = gates
	n.Off = slices.ContainsFunc(st.Disabled(), func(d syntax.Exp) bool {
		b, ok := d.(*syntax.BoolExp)

		return ok && b.Value
	})

	return n, nil
}

// nodeReads are the stage outs st's bindings read, and the instances they
// read, less the splits a staged element serves: of the output a stage-fed
// root's forks come from (the root's fork element), and of any other stage
// output (its partner element, nodeZips). A disable binding's split
// is served alike, so an enabled fork the driver let through re-resolves
// its gate from one element, not the gating stage's whole output. Of a
// collection it only counts the forks of, it reads their counts.
func (g *Graph) nodeReads(st *syntax.CallGraphStage) []Read {
	items, patterns := g.stageReads(st)

	return items.reads(patterns)
}

// stageReads are the outs items st's bindings read of each node, and the
// instances of it they read them of.
func (g *Graph) stageReads(st *syntax.CallGraphStage) (readItems, *readPatterns) {
	items := readItems{}
	patterns := g.readPatternsOf(st)
	w := bindingWalk{g: g, reader: g.readerSplitsOf(st), visit: func(ref readRef, ctx []splitCtx) {
		patterns.items(ref.exp, items.add(g, ref), ctx)
	}, count: func(root *syntax.CallGraphStage, ref *syntax.RefExp, ctx []splitCtx) {
		items[CountNode(root.Fqid)] = nil
		patterns.count(root, ref, ctx)
	}}

	for _, e := range g.typedBindings(st) {
		w.exp(e, nil)
	}

	return items, patterns
}

// nodeZips are the stage outputs st zips, in partner dir order.
func (g *Graph) nodeZips(st *syntax.CallGraphStage) []Zip {
	at := map[string]*aligner{}
	zips := map[string]Zip{}

	g.zipsOf(st, func(p partner, ctx []splitCtx) {
		z := Zip{Root: p.root.Fqid, Node: p.ref.Id, Output: p.ref.OutputId}
		if len(p.outer) > 0 {
			z.Outer = fqids(p.outer)
		}

		z.Members = g.zipMembers(st, p)

		k := strings.Join(append(z.Path(), z.Dir()), "\x00")
		if at[k] == nil {
			at[k], zips[k] = &aligner{}, z
		}

		at[k].ref(p.ref, ctx)
	})

	for k, z := range zips {
		z.Patterns = at[k].patterns()
		zips[k] = z
	}

	return slices.SortedFunc(maps.Values(zips), compareZips)
}

// zipMembers names the members of the elements of p that st reads, "" where
// the partners of p's stage cannot be told, which fails its post (partners).
func (g *Graph) zipMembers(st *syntax.CallGraphStage, p partner) string {
	list := g.partnered[p.ref.Id].list

	i := slices.IndexFunc(list, func(q partner) bool { return q.name() == p.name() })
	if i < 0 {
		return ""
	}

	return list[i].nodes[st.Fqid].Members
}

func compareZips(a, b Zip) int {
	return cmp.Or(strings.Compare(a.Dir(), b.Dir()), slices.Compare(a.Outer, b.Outer))
}

// elementwise fails where a split over a root of st several stages feed
// reads more of a stage's outs than its element, which every fork of the
// root would stage.
func (g *Graph) elementwise(st *syntax.CallGraphStage) error {
	var bad *syntax.CallGraphStage

	w := bindingWalk{g: g, reader: g.readerSplitsOf(st), visit: func(readRef, []splitCtx) {}, whole: func(root *syntax.CallGraphStage) {
		if bad == nil && len(g.rootCountRefs(root)) > 1 {
			bad = root
		}
	}}

	for _, e := range g.typedBindings(st) {
		w.exp(e, nil)
	}

	if bad == nil {
		return nil
	}

	return fmt.Errorf("%w: the forks of %s are fixed by the outs of %s, and each fork of %s would stage the whole of another collection it splits; zip it with a literal of whole stage outputs, or map over a collection one stage returns",
		ErrShapeUnsupported, bad.Fqid, strings.Join(g.rootCountRefs(bad), " and "), st.Fqid)
}

// walkSplits calls visit on every split in e, but, of what a split visit
// returns false for takes its elements from, only on those in the gates.
func walkSplits(e syntax.Exp, visit func(*syntax.SplitExp) bool) {
	switch x := e.(type) {
	case *syntax.SplitExp:
		if visit(x) {
			walkSplits(x.Value, visit)

			return
		}

		walkGates(x.Value, visit)
	case *syntax.ArrayExp:
		for _, v := range x.Value {
			walkSplits(v, visit)
		}
	case *syntax.MapExp:
		for _, v := range x.Value {
			walkSplits(v, visit)
		}
	case *syntax.MergeExp:
		walkSplits(x.Value, visit)
	case *syntax.DisabledExp:
		walkSplits(x.Disabled, visit)
		walkSplits(x.Value, visit)
	}
}

// walkGates is walkSplits of the gates around the collections of e.
func walkGates(e syntax.Exp, visit func(*syntax.SplitExp) bool) {
	switch x := e.(type) {
	case *syntax.SplitExp:
		walkGates(x.Value, visit)
	case *syntax.ArrayExp:
		for _, v := range x.Value {
			walkGates(v, visit)
		}
	case *syntax.MapExp:
		for _, v := range x.Value {
			walkGates(v, visit)
		}
	case *syntax.DisabledExp:
		walkSplits(x.Disabled, visit)
		walkGates(x.Value, visit)
	}
}

// preflights are the preflight stages st waits for, as mrp makes each
// preflight stage of a pipeline a prenode of every other call of that
// pipeline, and through a sub-pipeline call of every call within it, its
// preflights too (core/pipestance.go:238 NewPipestance, core/node.go:523
// setPrenode); a node runs once every fork of its prenodes is complete or
// disabled (core/node.go:656 getState).
func (g *Graph) preflights(st *syntax.CallGraphStage) []string {
	var out []string

	for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
		p := g.stages[fqid]
		if p == st || !p.Call().Modifiers.Preflight {
			continue
		}

		home := p.GetParent()
		if st.Call().Modifiers.Preflight && st.GetParent() == home {
			continue
		}

		for x := st.GetParent(); x != nil; x = x.GetParent() {
			if x == home {
				out = append(out, fqid)

				break
			}
		}
	}

	return out
}

// gates are the stages whose outs st's disable bindings read, each with how
// the binding's forks take its value from them (Gate).
func (g *Graph) gates(st *syntax.CallGraphStage) ([]Gate, error) {
	var out []Gate

	for _, d := range st.Disabled() {
		refs := refIDs(d)
		if err := g.soleRef(st, d, refs); err != nil {
			return nil, err
		}

		for _, id := range refs {
			up, err := g.Stage(id)
			if err != nil {
				return nil, err
			}

			gate, err := g.gateOf(st, d, up)
			if err != nil {
				return nil, err
			}

			i := slices.IndexFunc(out, func(o Gate) bool { return o.Node == gate.Node && slices.Equal(o.Roots, gate.Roots) })
			if i >= 0 && !maps.Equal(out[i].Align, gate.Align) {
				return nil, fmt.Errorf("%w: two disable bindings of %s read %s at its forks of different map calls; return the flags from two stages", ErrShapeUnsupported, st.Fqid, id)
			}

			if i < 0 {
				out = append(out, gate.Gate)
			}
		}
	}

	slices.SortFunc(out, func(a, b Gate) int {
		return cmp.Or(strings.Compare(a.Node, b.Node), slices.Compare(a.Roots, b.Roots))
	})

	return out, nil
}

// soleRef fails unless d, a disable binding of st reading the stages refs,
// reads one of them at most at any fork: the literal a map call splits into
// it names another at each element. A fork that reads several is decided by
// no one's post.
func (g *Graph) soleRef(st *syntax.CallGraphStage, d syntax.Exp, refs []string) error {
	if len(refs) <= 1 {
		return nil
	}

	ps := g.patternsIn(st, d)

	for i, a := range refs {
		for _, b := range refs[i+1:] {
			if !exclusive(ps.of(a), ps.of(b)) {
				return fmt.Errorf("%w: a disable binding of %s reads %s and %s at one fork, and no one stage's outs decide it; return the flag, and any collection split with it, from one stage", ErrShapeUnsupported, st.Fqid, a, b)
			}
		}
	}

	return nil
}

// patternsIn are the read patterns of e alone, an expression over st's
// roots, whichever of its splits a staged element serves.
func (g *Graph) patternsIn(st *syntax.CallGraphStage, e syntax.Exp) *readPatterns {
	ps := g.readPatternsOf(st)
	w := bindingWalk{g: g, visit: func(ref readRef, ctx []splitCtx) { ps.ref(ref.exp, ctx) }, reader: &readerSplits{
		own:    st.ForkRoots(),
		served: func(*syntax.SplitExp) bool { return false },
	}}
	w.exp(boundExp{exp: e}, nil)

	return ps
}

// exclusive reports whether no fork reads by a pattern of ps and by one of
// qs: each two are limited to other elements of one root.
func exclusive(ps, qs []ReadPattern) bool {
	apart := func(p, q ReadPattern) bool {
		for root, ords := range p.When {
			if others, ok := q.When[root]; ok && !slices.ContainsFunc(ords, func(o int) bool { return slices.Contains(others, o) }) {
				return true
			}
		}

		return false
	}

	return len(ps) > 0 && len(qs) > 0 && !slices.ContainsFunc(ps, func(p ReadPattern) bool {
		return slices.ContainsFunc(qs, func(q ReadPattern) bool { return !apart(p, q) })
	})
}

// forkedGate is a Gate with its Roots.
type forkedGate struct {
	Gate

	extra []*syntax.CallGraphStage
}

// gateOf is how the forks of st take the value of its disable binding d
// from up, a stage d reads. Every fork of st reads one instance of up: the
// one at its own fork of each root they share, and at its index of the root
// d aligns each other root of up with (ReadPattern). Up's post enumerates
// the forks of the roots d is forked on beyond those, in st's order, so the
// entry must fix them, or up where d reads it, and they must vary with no
// root up's fork and the roots before them do not fix.
func (g *Graph) gateOf(st *syntax.CallGraphStage, d syntax.Exp, up *syntax.CallGraphStage) (forkedGate, error) {
	ps := g.patternsIn(st, d)

	align, known, err := alignGate(st, up, d, ps.of(up.Fqid))
	if err != nil {
		return forkedGate{}, err
	}

	calls := map[*syntax.CallStm]bool{}
	splitCalls(withoutOthers(d, up.Fqid), calls)

	var extra []*syntax.CallGraphStage

	for _, r := range st.ForkRoots() {
		if !calls[r.Call()] || slices.Contains(known, r) {
			continue
		}

		for _, p := range g.rootCountRefs(r) {
			if p != up.Fqid && !exclusive(ps.of(up.Fqid), g.patternsIn(st, r.Split()).of(p)) {
				return forkedGate{}, fmt.Errorf("%w: a disable binding of %s reads %s and is forked on %s, whose forks %s fixes; return the flags from the stage that returns the collection", ErrShapeUnsupported, st.Fqid, up.Fqid, r.Fqid, p)
			}
		}

		for _, o := range g.outerRoots(r) {
			if !slices.Contains(known, o) {
				return forkedGate{}, fmt.Errorf("%w: a disable binding of %s is forked on %s, whose forks vary with %s, which %s is not forked on", ErrShapeUnsupported, st.Fqid, r.Fqid, o.Fqid, up.Fqid)
			}
		}

		known = append(known, r)
		extra = append(extra, r)
	}

	return forkedGate{Node: up.Fqid, Roots: fqids(extra), Align: align, extra: extra}, nil
}

// withoutOthers is e less the elements of the literals it splits that read
// stages but not up, which other posts decide.
func withoutOthers(e syntax.Exp, up string) syntax.Exp {
	sp, ok := e.(*syntax.SplitExp)
	if !ok {
		return e
	}

	others := func(v syntax.Exp) bool {
		refs := refIDs(v)

		return len(refs) > 0 && !slices.Contains(refs, up)
	}

	out := *sp

	switch x := sp.Value.(type) {
	case *syntax.ArrayExp:
		a := *x
		a.Value = slices.DeleteFunc(slices.Clone(x.Value), others)
		out.Value = &a
	case *syntax.MapExp:
		m := *x
		m.Value = maps.Clone(x.Value)
		maps.DeleteFunc(m.Value, func(_ string, v syntax.Exp) bool { return others(v) })
		out.Value = &m
	}

	return &out
}

// alignGate is the root of st a disable binding d that reads up by the
// patterns ps aligns each root of up st is not forked on with, none for no
// such root, and the roots an instance of up fixes the binding's fork of.
// Each fork of st must read one instance of up, which the driver joins it
// to, so the one pattern may limit it to no element. Of a root of one fork
// Martian resolves d to that fork, naming no root of st: any of one fork
// that d does not split is at the same ordinal.
func alignGate(st, up *syntax.CallGraphStage, d syntax.Exp, ps []ReadPattern) (map[string]string, syntax.ForkRootList, error) {
	known := slices.Clone(up.ForkRoots())
	calls := map[*syntax.CallStm]bool{}
	splitCalls(d, calls)

	var align map[string]string

	for _, r := range up.ForkRoots() {
		if slices.Contains(fqids(st.ForkRoots()), r.Fqid) {
			continue
		}

		i := slices.IndexFunc(st.ForkRoots(), func(x *syntax.CallGraphStage) bool {
			return len(ps) == 1 && ps[0].When == nil && ps[0].Align[r.Fqid] == x.Fqid
		})
		if i < 0 && single(r) {
			i = slices.IndexFunc(st.ForkRoots(), func(x *syntax.CallGraphStage) bool {
				return single(x) && !calls[x.Call()] && !slices.Contains(known, x)
			})
		}

		if i < 0 {
			return nil, nil, fmt.Errorf("%w: %s is disabled by %s, which is forked on %s, and not every fork of %s reads the flag at its own index there; split the flags of one map call alone", ErrShapeUnsupported, st.Fqid, up.Fqid, r.Fqid, st.Fqid)
		}

		if align == nil {
			align = map[string]string{}
		}

		align[r.Fqid] = st.ForkRoots()[i].Fqid
		known = append(known, st.ForkRoots()[i])
	}

	return align, known, nil
}

// errUncovered reports a run's call graph that holds what the witness's
// lacks, which the transpiled project has no task or channel for.
var errUncovered = errors.New("the invocation's call graph is not within the transpiled one")

// Covers checks that every node, fork root and read of r is one of t's: the
// stage nodes of r with the same stage, forked on t's roots or, where t's
// node is Collapsible, fewer, reading no stage outs and gated by no stage
// t's does not, and every fork root fed by no stage t's is not, or by PLAN
// where PLAN feeds t's (Entry), varying with the same outer roots, its forks
// posted by row where t's are (Rows). A node
// forked on fewer is one Martian found constant across the others, which an
// entry value can make it (#621); the driver runs it once per fork of those
// it keeps (PlanNode.Collapse), which it is wired for only where a variant
// of the witness shows it can be. An entry-fed root may vary with fewer:
// nested entry collections all of one length are a source of known length,
// which varies with none (syntax InnerMapSource), and the plan repeats its
// forks under every outer fork (entryForks). Of a node r
// disables outright, or forks on a root of no fork, only its presence
// counts, and so do the roots only such nodes are forked on: it runs at no
// fork, as the plan gives the root no fork either.
func (t Topology) Covers(r Topology) error {
	sh := shapeOf(r)
	errs, live := t.coverNodes(r.Nodes, sh)

	for _, rr := range r.Roots {
		if live[rr.Fqid] && !slices.ContainsFunc(t.Roots, func(x TopoRoot) bool {
			return x.Fqid == rr.Fqid && subset(x.Producers, rr.Producers) && (x.planned() || !rr.planned()) &&
				(slices.Equal(x.Outer, rr.Outer) && slices.Equal(x.Rows, rr.Rows) || (len(rr.Producers) == 0 && subset(x.Outer, rr.Outer)))
		}) {
			errs = append(errs, fmt.Errorf("%w: fork root %s fed by %q varying with %v", errUncovered, rr.Fqid, rr.Producers, rr.Outer))
		}
	}

	if !readsCovered(t.Outs, r.Outs, sh) {
		errs = append(errs, fmt.Errorf("%w: pipeline outs reading %v, beyond %v", errUncovered, r.Outs, t.Outs))
	}

	return errors.Join(errs...)
}

// withVariant is t with what v, another invocation's topology, holds that t
// lacks: the fork elements and the reads of each node v runs at some fork
// and t holds, and the reads of the pipeline outs, a read of a node t's
// reader reads too widened to v's fields and instances; whether v forks a node on fewer of its roots
// (Collapsible); and of each root stages fix the forks of in t, whether PLAN
// writes any of v's (Entry).
func (t Topology) withVariant(v Topology) Topology {
	t.Nodes, t.Roots = slices.Clone(t.Nodes), slices.Clone(t.Roots)

	for x, r := range t.Roots {
		if len(r.Producers) > 0 && slices.ContainsFunc(v.Roots, func(vr TopoRoot) bool { return vr.Fqid == r.Fqid && vr.planned() }) {
			t.Roots[x].Entry = true
		}
	}

	sh := shapeOf(v)
	at := map[string]int{}

	for x, n := range t.Nodes {
		at[n.Fqid] = x
	}

	for _, vn := range v.Nodes {
		x, ok := at[vn.Fqid]
		if !ok || sh.runsNowhere(vn) {
			continue
		}

		n := &t.Nodes[x]
		n.Reads = mergeReads(n.Reads, vn.Reads, sh)
		n.Elements = slices.Clone(n.Elements)

		for _, e := range vn.Elements {
			if !slices.Contains(n.Elements, e) {
				n.Elements = append(n.Elements, e)
			}
		}

		n.Zips = slices.Clone(n.Zips)

		for y, z := range n.Zips {
			if i := slices.IndexFunc(vn.Zips, z.same); i >= 0 {
				n.Zips[y] = z.or(vn.Zips[i])
			}
		}

		n.Collapsible = n.Collapsible || (len(vn.Roots) < len(n.Roots) && subset(n.Roots, vn.Roots))
	}

	t.Outs = mergeReads(t.Outs, v.Outs, sh)

	return t
}

// mergeReads is have with each item want reads that it does not cover
// (readsCovered in sh) added, at the instances want reads it at too.
func mergeReads(have, want []Read, sh shape) []Read {
	if readsCovered(have, want, sh) {
		return have
	}

	all := patternsOf(have)

	for node, items := range patternsOf(want) {
		if all[node] == nil {
			all[node] = map[string][]ReadPattern{}
		}

		for item, ps := range items {
			switch had, ok := all[node][item]; {
			case !ok:
				all[node][item] = ps
			case sh.patternsCovered(had, ps, node):
			case ps == nil:
				all[node][item] = nil
			default:
				all[node][item] = append(slices.Clone(had), ps...)
			}
		}
	}

	return all.reads()
}

// shape is what an invocation's call graph fixes that its read patterns
// mean at: the roots each node is forked on, a root's counts' node on its
// outer roots, the roots of exactly one fork, and those of none.
type shape struct {
	roots  map[string][]string
	single map[string]bool
	empty  map[string]bool
}

func shapeOf(r Topology) shape {
	sh := shape{roots: map[string][]string{}, single: map[string]bool{}, empty: map[string]bool{}}

	for _, n := range r.Nodes {
		sh.roots[n.Fqid] = n.Roots
	}

	for _, rr := range r.Roots {
		sh.roots[CountNode(rr.Fqid)] = rr.Outer
		sh.single[rr.Fqid] = rr.Single
		sh.empty[rr.Fqid] = rr.Empty
	}

	return sh
}

// runsNowhere reports whether node n of the invocation sh runs at no fork:
// it is disabled outright, or forked on a root of no fork.
func (sh shape) runsNowhere(n TopoNode) bool {
	return n.Off || slices.ContainsFunc(n.Roots, func(r string) bool { return sh.empty[r] })
}

// at is p as it reads instances of up in the invocation sh, and whether it
// reads at any instance of the reader. An alignment with a root up is not
// forked on in sh constrains nothing: every instance of up under that root
// is the one instance sh runs. One with a root of one fork is the
// reader's ordinal 0 of the root aligned with, and a limit to elements of a
// root of one fork either holds at its only instance or at none.
func (sh shape) at(p ReadPattern, up string) (ReadPattern, bool) {
	q := ReadPattern{Align: map[string]string{}, When: map[string][]int{}}
	maps.Copy(q.When, p.When)

	for u, c := range p.Align {
		switch {
		case !slices.Contains(sh.roots[up], u):
		case sh.single[u]:
			if ords, ok := q.When[c]; ok {
				q.When[c] = slices.DeleteFunc(slices.Clone(ords), func(o int) bool { return o != 0 })
			} else {
				q.When[c] = []int{0}
			}
		default:
			q.Align[u] = c
		}
	}

	for c, ords := range q.When {
		if sh.single[c] {
			if !slices.Contains(ords, 0) {
				return ReadPattern{}, false
			}

			delete(q.When, c)
		}
	}

	return q, true
}

// coverNodes checks the nodes of r as Covers does, and returns the roots a
// node that runs at some fork of r is forked on.
func (t Topology) coverNodes(rs []TopoNode, sh shape) ([]error, map[string]bool) {
	nodes := map[string]TopoNode{}
	for _, n := range t.Nodes {
		nodes[n.Fqid] = n
	}

	var errs []error

	live, posted := map[string]bool{}, elementsPosted(rs)

	for _, rn := range rs {
		n, ok := nodes[rn.Fqid]

		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("%w: stage node %s", errUncovered, rn.Fqid))
		case sh.runsNowhere(rn):
		case !n.runs(rn):
			errs = append(errs, fmt.Errorf("%w: %s is stage %s forked on %v, not %s forked on %v", errUncovered, rn.Fqid, rn.Stage, rn.Roots, n.Stage, n.Roots))
		case !readsCovered(n.Reads, rn.Reads, sh) || !gatesCovered(n.Gates, rn.Gates, sh):
			errs = append(errs, fmt.Errorf("%w: %s reads %v and is gated by %v, beyond %v and %v", errUncovered, rn.Fqid, rn.Reads, rn.Gates, n.Reads, n.Gates))
		case !zipsCovered(n.Zips, rn.Zips, sh, posted) || !subset(n.Preflights, rn.Preflights):
			errs = append(errs, fmt.Errorf("%w: %s zips %v and waits for %v, beyond %v and %v", errUncovered, rn.Fqid, rn.Zips, rn.Preflights, n.Zips, n.Preflights))
		case !elementsCovered(n.Elements, rn.Elements, posted):
			errs = append(errs, fmt.Errorf("%w: %s reads the elements of %v, beyond %v", errUncovered, rn.Fqid, rn.Elements, n.Elements))
		}

		for _, root := range rn.Roots {
			live[root] = live[root] || !sh.runsNowhere(rn)
		}
	}

	return errs, live
}

// elementsPosted are the dirs of the elements the posts of a run of nodes
// write.
func elementsPosted(nodes []TopoNode) map[string]bool {
	posted := map[string]bool{}

	for _, n := range nodes {
		for _, e := range n.Elements {
			posted[e.Dir()] = true
		}

		for _, z := range n.Zips {
			posted[z.Dir()] = true
		}
	}

	return posted
}

// elementsCovered reports whether a node that takes the first of have of
// each root that the run posts takes those of want.
func elementsCovered(have, want []Elements, posted map[string]bool) bool {
	return !slices.ContainsFunc(want, func(w Elements) bool {
		return !takes(slices.DeleteFunc(slices.Clone(have), func(h Elements) bool { return h.Of != w.Of }), posted, w)
	})
}

// takes reports whether the first of have in posted, the elements a node
// takes, hold what it reads of those of want.
func takes(have []Elements, posted map[string]bool, want Elements) bool {
	i := slices.IndexFunc(have, func(h Elements) bool { return posted[h.Dir()] })

	return i >= 0 && have[i].hold(want)
}

// runs reports whether the project runs r, an invocation's node, as its
// node n: the same stage, forked on n's roots, or on fewer where n is
// Collapsible.
func (n TopoNode) runs(r TopoNode) bool {
	return n.Stage == r.Stage && n.Split == r.Split &&
		(slices.Equal(n.Roots, r.Roots) || (n.Collapsible && subset(n.Roots, r.Roots)))
}

// readsCovered reports whether have reads each item want does, at no fewer
// instances than want by the patterns of the item, which the transpiled
// project joins it by, in the invocation sh.
func readsCovered(have, want []Read, sh shape) bool {
	hs := patternsOf(have)

	for node, items := range patternsOf(want) {
		if hs[node] == nil {
			return false
		}

		for item, ps := range items {
			if had, ok := hs[node][item]; !ok || !sh.patternsCovered(had, ps, node) {
				return false
			}
		}
	}

	return true
}

// zipsCovered is readsCovered of zips, in a run that posts the dirs posted.
func zipsCovered(have, want []Zip, sh shape, posted map[string]bool) bool {
	return !slices.ContainsFunc(want, func(w Zip) bool {
		return !slices.ContainsFunc(have, func(h Zip) bool {
			return h.same(w) && takes(h.elements(), posted, w.elements()[0]) && sh.patternsCovered(h.Patterns, w.Patterns, w.Node)
		})
	})
}

// patternsCovered reports whether, of each instance want reads up at,
// have's patterns give every instance want's do in the invocation sh; nil
// patterns read every instance.
func (sh shape) patternsCovered(have, want []ReadPattern, up string) bool {
	if have == nil {
		return true
	}

	if want == nil {
		want = []ReadPattern{{}}
	}

	var hs []ReadPattern

	for _, h := range have {
		if a, ok := sh.at(h, up); ok {
			hs = append(hs, a)
		}
	}

	return !slices.ContainsFunc(want, func(w ReadPattern) bool {
		a, ok := sh.at(w, up)

		return ok && !slices.ContainsFunc(hs, func(h ReadPattern) bool { return h.covers(a) })
	})
}

func samePattern(a, b ReadPattern) bool {
	return maps.Equal(a.Align, b.Align) && maps.EqualFunc(a.When, b.When, slices.Equal)
}

// gatesCovered reports whether each gate of want is one of have in the
// invocation sh, where an alignment with a root of one fork holds whichever
// root of one fork it is with (alignGate).
func gatesCovered(have, want []Gate, sh shape) bool {
	aligned := func(h, w Gate) bool {
		for u, c := range w.Align {
			if h.Align[u] != c && !sh.single[u] {
				return false
			}
		}

		for u := range h.Align {
			if w.Align[u] == "" && slices.Contains(sh.roots[w.Node], u) {
				return false
			}
		}

		return true
	}

	return !slices.ContainsFunc(want, func(w Gate) bool {
		return !slices.ContainsFunc(have, func(h Gate) bool {
			return h.Node == w.Node && slices.Equal(h.Roots, w.Roots) && aligned(h, w)
		})
	})
}

func subset[T comparable](have, want []T) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}

	return true
}

// dependencyOrder lists the nodes so each follows what it reads, the
// producers of its fork roots, its gates, the stages it zips and its
// preflights, visiting in fqid order.
func dependencyOrder(nodes map[string]TopoNode, roots []TopoRoot) []TopoNode {
	producers := map[string][]string{}
	for _, r := range roots {
		producers[r.Fqid] = r.Producers
	}

	for _, r := range roots {
		if len(r.Rows) > 0 {
			for _, o := range r.Outer {
				producers[r.Fqid] = union(slices.Clip(producers[r.Fqid]), producers[o])
			}
		}
	}

	done := map[string]bool{}
	out := make([]TopoNode, 0, len(nodes))

	var visit func(string)

	visit = func(id string) {
		n, ok := nodes[id]
		if !ok || done[id] {
			return
		}

		done[id] = true

		counted := []string{}

		for _, r := range n.Reads {
			if root, ok := CountRoot(r.Node); ok {
				counted = append(counted, root)
			} else {
				visit(r.Node)
			}
		}

		for _, r := range slices.Concat(n.Roots, counted) {
			for _, p := range producers[r] {
				visit(p)
			}
		}

		for _, gate := range n.Gates {
			visit(gate.Node)
		}

		for _, z := range n.Zips {
			visit(z.Node)
		}

		for _, pf := range n.Preflights {
			visit(pf)
		}

		out = append(out, n)
	}

	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		visit(id)
	}

	return out
}

func fqids(roots syntax.ForkRootList) []string {
	out := make([]string, len(roots))
	for i, r := range roots {
		out[i] = r.Fqid
	}

	return out
}
