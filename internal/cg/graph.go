// Package cg resolves the values of stage instances on Martian's compiled call
// graph (syntax.MakePipelineCallGraph): each instance's _args, its disabled
// state, its fork set, and the pipeline outs. It mirrors mrp's runtime
// resolution (martian/core resolve.go, fork.go and stage.go at the commit
// go.mod pins) through Martian's exported API, and it is the one Go path that
// builds a stage instance's _args.
package cg

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/core"
	"github.com/martian-lang/martian/martian/syntax"
)

var (
	errNoCall      = errors.New("no top-level call")
	errUnknownNode = errors.New("unknown call graph node")
	// errCompilerPanic is a panic of Martian's compiler: its parser or its
	// call-graph builder.
	errCompilerPanic = errors.New("martian compiler panicked")
)

// Graph is a compiled invocation's call graph, indexed by stage and by fork
// root. A fork root can be a pipeline's map call, which is no stage node.
type Graph struct {
	ast      *syntax.Ast
	mroPaths []string
	root     *syntax.CallGraphPipeline
	types    *syntax.TypeLookup
	stages   map[string]*syntax.CallGraphStage
	roots    map[string]*syntax.CallGraphStage
	outer    map[string]syntax.ForkRootList
	// idle are the roots no stage node is forked on (addIdleRoots).
	idle map[string]bool
	// splitRoots are the fork roots by their own split, which two
	// instances of one sub-pipeline, sharing their calls, do not share.
	splitRoots map[*syntax.SplitExp]*syntax.CallGraphStage
	counts     map[*syntax.SplitExp]rootCount
	// rowFed are the row-fed roots, each with the output whose rows its
	// forks come from (rowFeeder).
	rowFed    map[string]splitSource
	partnered map[string]nodePartners
	own       ownReads
	// counted are the roots whose counts a stage node reads (countedBy).
	counted func() map[string]bool
}

// Load compiles the entry .mro at entry as mrp compiles the invocation it
// reads under the path it was given (cmd/mrp/main.go:
// ReadFile(invocationPath), then core/runtime.go instantiatePipeline:
// ParseSourceBytes, then MakePipelineCallGraph), with call, when set, in
// place of the entry's own call: the run's call PLAN rebuilt
// (Source.RebuildCall) over the entry's declarations is the invocation
// PLAN compiled. A call that holds the declarations itself, those of an
// entry whose environment variables the transpile expanded, is that
// invocation whole.
func Load(entry, call string, mroPaths []string) (*Graph, error) {
	if len(mroPaths) == 0 {
		mroPaths = []string{filepath.Dir(entry)}
	}

	if strings.HasSuffix(call, expandedMark) {
		return Compile([]byte(call), entry, mroPaths)
	}

	raw, err := os.ReadFile(entry)
	if err != nil {
		return nil, fmt.Errorf("read invocation: %w", err)
	}

	if call != "" {
		decls, _, err := splitEntry(raw, entry, mroPaths)
		if err != nil {
			return nil, err
		}

		raw = []byte(withCall(decls, call))
	}

	return Compile(raw, entry, mroPaths)
}

// Compile compiles the invocation source src as Load compiles a file named
// name (core/runtime.go instantiatePipeline: ParseSourceBytes, then
// MakePipelineCallGraph).
func Compile(src []byte, name string, mroPaths []string) (*Graph, error) {
	var p syntax.Parser

	_, _, ast, err := p.ParseSourceBytes(src, name, mroPaths, false)
	if err != nil {
		return nil, fmt.Errorf("compile %s: %w", name, err)
	}

	return graphOf(ast, name, mroPaths)
}

func graphOf(ast *syntax.Ast, name string, mroPaths []string) (*Graph, error) {
	if ast.Call == nil {
		return nil, fmt.Errorf("compile %s: %w", name, errNoCall)
	}

	root, err := callGraph(ast, name)
	if err != nil {
		return nil, err
	}

	g := &Graph{
		ast:      ast,
		mroPaths: mroPaths,
		root:     root,
		types:    &ast.TypeTable,
		stages:   map[string]*syntax.CallGraphStage{},
		roots:    map[string]*syntax.CallGraphStage{},
		outer:    map[string]syntax.ForkRootList{},
		idle:     map[string]bool{},

		splitRoots: map[*syntax.SplitExp]*syntax.CallGraphStage{},
		counts:     map[*syntax.SplitExp]rootCount{},
	}

	closure := root.NodeClosure()

	for _, fqid := range slices.Sorted(maps.Keys(closure)) {
		st, ok := closure[fqid].(*syntax.CallGraphStage)
		if !ok {
			continue
		}

		g.stages[fqid] = st

		for i, r := range st.ForkRoots() {
			g.roots[r.Fqid] = r
			g.splitRoots[r.Split()] = r
			g.addOuter(r, st.ForkRoots()[:i])
		}
	}

	for _, r := range g.sortedRoots() {
		if sp := r.Split(); sp != nil && !sp.Source.KnownLength() {
			g.counts[sp] = g.countSplit(sp)
		}
	}

	g.addCountedRoots()
	g.addIdleRoots()

	g.rowFed = g.indexRowFed()
	g.partnered = g.indexPartners()

	g.counted = sync.OnceValue(g.indexCounted)

	if g.own, err = g.indexOwnReads(); err != nil {
		return nil, fmt.Errorf("compile %s: %w", name, err)
	}

	return g, nil
}

// callGraph is ast's call graph. Martian's builder has panicked on
// invocations mrp cannot run either (a map call over a null in a literal map,
// before 50ad6c0); a panic is that invocation's compile error, so the witness
// falls back from it as from any invocation mrp refuses.
func callGraph(ast *syntax.Ast, name string) (*syntax.CallGraphPipeline, error) {
	var (
		root *syntax.CallGraphPipeline
		err  error
	)

	if p := recovered(func() { root, err = ast.MakePipelineCallGraph("", ast.Call) }); p != nil {
		return nil, fmt.Errorf("call graph of %s: %w: %v (%T)", name, errCompilerPanic, p, p)
	}

	if err != nil {
		return nil, fmt.Errorf("call graph of %s: %w", name, err)
	}

	return root, nil
}

// recovered runs f and returns what it panicked with, nil when it returned.
func recovered(f func()) any {
	var p any

	func() {
		defer func() { p = recover() }()

		f()
	}()

	return p
}

// Invocation is the run's invocation as mrp records it in every job's
// _jobinfo: the top-level call, its bindings and its .mro file
// (core/runtime.go:352 BuildDataForAst in instantiatePipeline).
func (g *Graph) Invocation() (*core.InvocationData, error) {
	inv, err := core.BuildDataForAst(g.ast)
	if err != nil {
		return nil, fmt.Errorf("invocation data: %w", err)
	}

	return inv, nil
}

// Table is the file-leaf walk over the invocation's compiled types.
func (g *Graph) Table() *types.Table { return types.NewTable(g.types) }

// Params are the callable's parameters of role (types.Params).
func (g *Graph) Params(callable, role string) ([]*syntax.StructMember, error) {
	c := g.ast.Callables.Table[callable]
	if c == nil {
		return nil, fmt.Errorf("%w: %q", errNoCallable, callable)
	}

	ps, err := types.Params(c, role)
	if err != nil {
		return nil, fmt.Errorf("params of %s: %w", callable, err)
	}

	return ps, nil
}

// MroPaths are the include paths the invocation compiled with, mrp's
// MROPATH (cmd/mrp/configure.go:247).
func (g *Graph) MroPaths() []string { return g.mroPaths }

// Stages are the call graph's stage nodes, in no order.
func (g *Graph) Stages() iter.Seq[*syntax.CallGraphStage] { return maps.Values(g.stages) }

// Stage returns the stage node fqid.
func (g *Graph) Stage(fqid string) (*syntax.CallGraphStage, error) {
	st, ok := g.stages[fqid]
	if !ok {
		return nil, fmt.Errorf("stage %s: %w", fqid, errUnknownNode)
	}

	return st, nil
}

// Producer returns the stage whose outs decide root's fork set at run time,
// the one stage rootCountRefs finds, and false for a root whose forks the
// call graph already fixes, a source of known length or one whose count
// reads no stage, or whose forks several stages fix, each under its own
// outer forks. mrp expands such a root once that stage completes
// (core/fork.go:1582 expandForkFromRef).
func (g *Graph) Producer(root *syntax.CallGraphStage) (string, bool) {
	refs := g.rootCountRefs(root)
	if len(refs) != 1 {
		return "", false
	}

	return refs[0], true
}

// rootCountRefs are the stages whose outs fix root's fork count: none for a
// split source of known length, else those its compiled source reads where
// mrp expands the root's forks from it.
func (g *Graph) rootCountRefs(root *syntax.CallGraphStage) []string {
	return g.rootCount(root).stages
}

// rootCount is what counting a root's forks reads, as mrp expands them from
// its compiled source (countWalk): the stages whose outs fix the count, the
// disable gates it evaluates on the way, and every reference it reads, the
// gates' too. The gates of over are those no writer of the root's forks holds
// the value of (countWalk.gated): each writes the forks as if they were open,
// and they disable the nodes forked on the root in its place (disables).
type rootCount struct {
	fixing

	gates []syntax.Exp
	over  []syntax.Exp
	reads []countRead

	// borrowed is the map call whose forks mrp takes for the root's
	// (forksAs), nil for a root of its own forks. mrp then finds no fork of
	// the root's own (core/resolve.go:495 getParts, "circular fork sources"):
	// it logs that and gathers nothing from the forks it ran, so a run here
	// may have the root only where a gate disables it (Graph.resolvable).
	borrowed *syntax.CallGraphStage
}

// countRead is a reference counting a root's forks reads, at the elements
// within of the literals the calls around the root split: of the collection
// the forks come from, or, where gate, of a disable gate around it.
type countRead struct {
	ref    *syntax.RefExp
	within []literalAt
	gate   bool
}

// literalAt is the element at idx, the ordinal ord of n, of a literal call
// splits, keys its elements where it is a map.
type literalAt struct {
	call *syntax.CallStm
	idx  syntax.CollectionIndex
	keys map[string]syntax.Exp
	ord  int
	n    int
}

// fixing are the stages whose outs fix a root's fork count, over every fork
// of the roots it varies with. Joint is whether one such fork's count can
// read several of them, so no one stage's post can enumerate its forks;
// static whether one's reads none and can fork, which the call graph fixes.
type fixing struct {
	stages        []string
	joint, static bool
}

// or is the count of a fork that either f or o fixes.
func (f fixing) or(o fixing) fixing {
	return fixing{stages: union(slices.Clip(f.stages), o.stages), joint: f.joint || o.joint, static: f.static || o.static}
}

// under is f where the stages gate decide whether it holds at all.
func (f fixing) under(gate []string) fixing {
	stages := union(slices.Clip(gate), f.stages)

	return fixing{stages: stages, joint: f.joint || len(stages) > 1}
}

// rootCount is root's, none for a source of known length. Every
// root's split is counted once, when the graph is built; any other is
// counted where it is asked for.
func (g *Graph) rootCount(root *syntax.CallGraphStage) rootCount {
	sp := root.Split()
	if sp == nil || sp.Source.KnownLength() {
		return rootCount{}
	}

	if c, ok := g.counts[sp]; ok {
		return c
	}

	return g.countSplit(sp)
}

func (g *Graph) countSplit(sp *syntax.SplitExp) rootCount {
	return g.countSplitAt(sp, nil)
}

// countSplitAt is countSplit at the forks at names, as mrp expands sp under
// a fork of the calls it varies with.
func (g *Graph) countSplitAt(sp *syntax.SplitExp, at map[*syntax.CallStm]syntax.CollectionIndex) rootCount {
	w := countWalk{g: g, sp: sp, at: at}

	return rootCount{fixing: w.source(g.expandedSource(sp)), gates: w.gates, over: w.over, reads: w.reads, borrowed: w.borrowed}
}

// expandedSource is the source mrp expands sp's forks from, of sp as it
// resolves its binding (core/fork.go:1392 expandForkPart). Where sp splits a
// merge of another map call's outs that is the source the merge is over, and
// where it splits a row that row, though the compiled source can name another
// map call's stage for either.
func (g *Graph) expandedSource(sp *syntax.SplitExp) syntax.MapCallSource {
	exp, err := sp.BindingPath("", map[*syntax.CallStm]syntax.CollectionIndex{}, g.types)
	if s, ok := exp.(*syntax.SplitExp); ok && err == nil && s.Call == sp.Call {
		return s.Source
	}

	return sp.Source
}

// countWalk walks the compiled source of split sp case for case as mrp
// expands its forks from it (core/fork.go:1412 expandForkPartFromSource,
// 1441 expandForkPartFromExp, 1491 expandForkPartFromSplit), returning the
// stages whose outs fix the fork count and collecting in gates and over the
// disable gates mrp evaluates on the way (rootCount) and in reads the
// references it reads. Of a literal another call splits it walks the element
// at that call's index in at, or each where at has none, within naming it.
type countWalk struct {
	g     *Graph
	sp    *syntax.SplitExp
	at    map[*syntax.CallStm]syntax.CollectionIndex
	gates []syntax.Exp
	over  []syntax.Exp
	reads []countRead

	borrowed *syntax.CallGraphStage

	within []literalAt
}

func (w *countWalk) source(src syntax.MapCallSource) fixing {
	switch s := src.(type) {
	case *syntax.MergeExp:
		if s.ForkNode != nil {
			return w.ref(s.ForkNode)
		}

		return w.source(s.MergeOver)
	case *syntax.MapCallSet:
		return w.source(s.Master)
	case syntax.Exp:
		return w.exp(s)
	case *syntax.BoundReference:
		return w.ref(s.Exp)
	default:
		return fixing{static: true}
	}
}

// exp counts from the value e: a literal's length reads no stage, whatever
// its elements read, and a split over another call's forks counts the
// elements it splits into.
func (w *countWalk) exp(e syntax.Exp) fixing {
	switch x := e.(type) {
	case *syntax.RefExp:
		return w.ref(x)
	case *syntax.MergeExp:
		return w.source(x)
	case *syntax.DisabledExp:
		if d, ok := x.Disabled.(*syntax.SplitExp); ok && d.Call == w.sp.Call {
			return w.exp(d.Value)
		}

		return w.gated(x, true, func() fixing { return w.exp(x.Value) })
	case *syntax.SplitExp:
		if x.Call == w.sp.Call {
			return w.exp(x.Value)
		}

		return w.elements(x.Value, []*syntax.CallStm{x.Call})
	default:
		return fixing{static: !emptyExp(w.sp, e)}
	}
}

// gated counts a disable-wrapped value, of which mrp reads its gate and
// inner, its value; only its value's stages count when the gate disables
// each of them too, since only an instance that runs posts, which holds the
// gate false, and when the gate is over the root (overRoot), as it may be
// only where mrp expands the value once the gate is open, expands.
func (w *countWalk) gated(x *syntax.DisabledExp, expands bool, inner func() fixing) fixing {
	gate := refIDs(x.Disabled)
	if len(gate) == 0 {
		return inner()
	}

	for _, r := range x.Disabled.FindRefs() {
		w.reads = append(w.reads, countRead{ref: r, within: w.within, gate: true})
	}

	f := inner()
	if expands && w.overRoot(f, x.Disabled) {
		w.over = append(w.over, x.Disabled)

		return f
	}

	w.gates = append(w.gates, x.Disabled)

	if len(f.stages) > 0 && w.g.allGatedBy(f.stages, x.Disabled, nil) {
		return f
	}

	return f.under(gate)
}

// overRoot reports whether gate, about a value that fixes f, disables the
// nodes forked on the root in place of the forks f's stages post: another
// stage decides it, so no one post holds both, and it is about the whole
// source, at indices of the calls the root varies with, so it resolves at a
// fork of any such node. Each of f's stages is forked on those calls alone,
// so one instance posts all the forks a gate is about. Of a source of
// unknown kind mrp expands no fork.
func (w *countWalk) overRoot(f fixing, gate syntax.Exp) bool {
	if len(f.stages) == 0 || f.static || f.joint || len(w.within) > 0 ||
		!f.under(refIDs(gate)).joint || w.g.allGatedBy(f.stages, gate, nil) ||
		w.sp.Source.CallMode() == syntax.ModeUnknownMapCall {
		return false
	}

	calls := map[*syntax.CallStm]bool{}
	splitCalls(gate, calls)

	for _, id := range f.stages {
		for _, r := range w.g.stages[id].ForkRoots() {
			calls[r.Call()] = true
		}
	}

	outer := forkCalls(w.sp)
	maps.DeleteFunc(calls, func(c *syntax.CallStm, _ bool) bool { return outer[c] && c != w.sp.Call })

	return len(calls) == 0
}

// elements counts the collections splits over calls, the outermost
// collection's first, fork e into (core/fork.go:1532
// expandForkSplitInnerPart): each element of a literal, or else e's.
func (w *countWalk) elements(e syntax.Exp, calls []*syntax.CallStm) fixing {
	if len(calls) == 0 {
		return w.exp(e)
	}

	var out fixing

	switch x := e.(type) {
	case *syntax.ArrayExp:
		if ix, ok := w.index(calls[0]); ok && ix.ArrayIndex() >= 0 && ix.ArrayIndex() < len(x.Value) {
			return w.elements(x.Value[ix.ArrayIndex()], calls[1:])
		}

		for i, v := range x.Value {
			out = out.or(w.element(v, calls[1:], literalAt{call: calls[0], idx: ArrayIndex(i), ord: i, n: len(x.Value)}))
		}
	case *syntax.MapExp:
		if ix, ok := w.index(calls[0]); ok && x.Value[ix.MapKey()] != nil {
			return w.elements(x.Value[ix.MapKey()], calls[1:])
		}

		for i, k := range slices.Sorted(maps.Keys(x.Value)) {
			out = out.or(w.element(x.Value[k], calls[1:], literalAt{call: calls[0], idx: MapKey(k), keys: x.Value, ord: i, n: len(x.Value)}))
		}
	case *syntax.DisabledExp:
		// mrp takes no element of a merge a gate is about (core/fork.go:1532
		// expandForkSplitInnerPart), so it expands the forks only disabled.
		_, merged := ungated(x).(*syntax.MergeExp)
		out = w.gated(x, !merged, func() fixing { return w.elements(x.Value, calls) })
	case *syntax.SplitExp:
		if x.Call == w.sp.Call {
			return w.exp(x)
		}

		out = w.elements(x.Value, append([]*syntax.CallStm{x.Call}, calls...))
	default:
		out = w.exp(e)
	}

	return out
}

// element is elements of e, the literal element at.
func (w *countWalk) element(e syntax.Exp, calls []*syntax.CallStm, at literalAt) fixing {
	outer := w.within
	w.within = append(slices.Clip(outer), at)

	defer func() { w.within = outer }()

	return w.elements(e, calls)
}

// index is the index at fixes call's fork at, if it does.
func (w *countWalk) index(call *syntax.CallStm) (syntax.CollectionIndex, bool) {
	ix := w.at[call]

	return ix, ix != nil && ix.IndexSource() == nil
}

// ref is the stage a reference reads, none for an entry input, and records
// the reference among those the count reads.
func (w *countWalk) ref(ref *syntax.RefExp) fixing {
	if ref == nil || ref.Kind == syntax.KindSelf {
		return fixing{static: true}
	}

	if root := w.g.forksAs(w.sp, ref); root != nil {
		w.borrowed = root

		if sp := root.Split(); sp != nil && !sp.Source.KnownLength() {
			return w.source(w.g.expandedSource(sp))
		}

		return fixing{static: true}
	}

	w.reads = append(w.reads, countRead{ref: ref, within: w.within})

	return fixing{stages: []string{ref.Id}}
}

// forksAs is the map call whose forks mrp takes for sp's, where sp's source
// is a reference to a stage at every fork of one map call sp does not vary
// with (core/fork.go:1582 expandForkFromRef, getUnmatchedForkParts), nil for
// any other reference.
func (g *Graph) forksAs(sp *syntax.SplitExp, ref *syntax.RefExp) *syntax.CallGraphStage {
	st, ok := g.stages[ref.Id]
	if !ok {
		return nil
	}

	varies := map[*syntax.CallStm]bool{}
	splitCalls(sp.Value, varies)

	var out []*syntax.CallGraphStage

	for _, r := range st.ForkRoots() {
		if ix := ref.Forks[r.Call()]; !varies[r.Call()] && ix != nil && ix.IndexSource() != nil {
			out = append(out, r)
		}
	}

	if len(out) != 1 {
		return nil
	}

	return out[0]
}

// forkSource is the stage output, or the row of one, sp forks over, which a
// split zipped with others may not split itself, and false for a source that
// is neither.
func (g *Graph) forkSource(sp *syntax.SplitExp) (splitSource, bool) {
	src := g.expandedSource(sp)
	if set, ok := src.(*syntax.MapCallSet); ok {
		src = set.Master
	}

	if bound, ok := src.(*syntax.BoundReference); ok {
		src = bound.Exp
	}

	if e, ok := src.(syntax.Exp); ok {
		return splitSourceOf(e)
	}

	return splitSource{}, false
}

// countAt is rootCount at the forks at names, every fork of the others.
func (g *Graph) countAt(root *syntax.CallGraphStage, at map[*syntax.CallStm]syntax.CollectionIndex) rootCount {
	sp := root.Split()
	if len(at) == 0 || sp == nil || sp.Source.KnownLength() {
		return g.rootCount(root)
	}

	return g.countSplitAt(sp, at)
}

// writers are the stages whose posts write forks of root, and whether PLAN
// writes any (writes): the stages whose outs fix its forks and, where the
// call graph fixes some, those whose outs fix the forks of the innermost
// outer root the call graph does not fix there, or PLAN where it fixes
// each. A stage that fixes an outer fork runs wherever that fork does, so
// the forks under it run though the stages that fix the others are disabled.
func (g *Graph) writers(root *syntax.CallGraphStage) ([]string, bool) {
	c := g.rootCount(root)
	out := slices.Clip(c.stages)

	if len(c.stages) > 0 && !c.static {
		return out, false
	}

	for _, o := range slices.Backward(g.outerRoots(root)) {
		oc := g.rootCount(o)
		out = union(out, oc.stages)

		if len(oc.stages) > 0 && !oc.static {
			return out, false
		}
	}

	return out, true
}

// writes reports whether node's post, or PLAN where node is "", writes
// root's forks under outer (writers).
func (g *Graph) writes(node string, root *syntax.CallGraphStage, outer Fork) bool {
	at := outer.indexMap()

	if stages := g.countAt(root, at).stages; len(stages) > 0 {
		return slices.Contains(stages, node)
	}

	for _, o := range slices.Backward(g.outerRoots(root)) {
		if stages := g.countAt(o, at).stages; len(stages) > 0 {
			return slices.Contains(stages, node)
		}
	}

	return node == ""
}

// allGatedBy reports whether every stage of fqids has gate, as it is at the
// fork at, among its disable bindings there.
func (g *Graph) allGatedBy(fqids []string, gate syntax.Exp, at Fork) bool {
	ref, ok := gate.(*syntax.RefExp)
	if !ok {
		return false
	}

	for _, id := range fqids {
		st, ok := g.stages[id]
		if !ok || !slices.ContainsFunc(st.Disabled(), func(d syntax.Exp) bool {
			if len(at) > 0 {
				b, err := d.BindingPath("", at.indexMap(), g.types)
				if err != nil {
					return false
				}

				d = b
			}

			dr, ok := d.(*syntax.RefExp)

			return ok && sameRef(ref, dr)
		}) {
			return false
		}
	}

	return true
}

// disables are the gates that disable st's forks: its disable bindings and
// those over the roots it is forked on (rootCount.over).
func (g *Graph) disables(st *syntax.CallGraphStage) []syntax.Exp {
	out := slices.Clip(st.Disabled())

	for _, root := range st.ForkRoots() {
		out = append(out, g.rootCount(root).over...)
	}

	return out
}

// union is a with each of b it lacks appended.
func union(a, b []string) []string {
	for _, s := range b {
		if !slices.Contains(a, s) {
			a = append(a, s)
		}
	}

	return a
}

func (g *Graph) forkRoot(fqid string) (*syntax.CallGraphStage, error) {
	r, ok := g.roots[fqid]
	if !ok {
		return nil, fmt.Errorf("fork root %s: %w", fqid, errUnknownNode)
	}

	return r, nil
}

// addOuter adds to root's outer roots those of before, the fork roots ahead
// of root in a stage's fork, that root's fork set depends on. Every stage's
// fork orders the roots it shares with another stage alike, so the stages
// agree on the order, and visiting them sorted fixes it when one stage lacks
// a root another has.
func (g *Graph) addOuter(root *syntax.CallGraphStage, before syntax.ForkRootList) {
	sp := root.Split()
	if sp == nil || sp.Source.KnownLength() {
		return
	}

	deps := forkCalls(sp)

	for _, o := range before {
		if deps[o.Call()] && !slices.ContainsFunc(g.outer[root.Fqid], func(c *syntax.CallGraphStage) bool { return c.Fqid == o.Fqid }) {
			g.outer[root.Fqid] = append(g.outer[root.Fqid], o)
		}
	}
}

// outerRoots are the map calls root's fork set varies with, outermost
// first: those its split is forked on (forkCalls), none when the source's
// length is known. A root's fork elements are keyed by these and root alone,
// whatever else a stage forked on root is forked on.
func (g *Graph) outerRoots(root *syntax.CallGraphStage) syntax.ForkRootList {
	return g.outer[root.Fqid]
}

// forkCalls are the map calls the fork set of sp's call varies with: those
// its value is forked on and those its source is, which is the collection of
// another argument where sp's own may be disabled.
func forkCalls(sp *syntax.SplitExp) map[*syntax.CallStm]bool {
	calls := map[*syntax.CallStm]bool{}
	splitCalls(sp.Value, calls)

	if src, ok := sp.Source.(syntax.Exp); ok {
		splitCalls(src, calls)
	}

	return calls
}

// splitCalls adds the map calls e is forked on to out, as Martian's
// unexported findSplitCalls finds a stage's fork roots in its inputs
// (syntax/resolve_stage.go:789): every split's call, and each call a ref is
// forked on at an index not yet fixed, less the calls a merge gathers.
// TestSplitCallsAreMartians holds it to the fork roots Martian compiles.
func splitCalls(e syntax.Exp, out map[*syntax.CallStm]bool) {
	switch x := e.(type) {
	case *syntax.SplitExp:
		out[x.Call] = true
		splitCalls(x.Value, out)
	case *syntax.MergeExp:
		had := out[x.GetCall()]
		splitCalls(x.Value, out)

		if !had {
			delete(out, x.GetCall())
		}
	case *syntax.ArrayExp:
		for _, v := range x.Value {
			splitCalls(v, out)
		}
	case *syntax.MapExp:
		for _, v := range x.Value {
			splitCalls(v, out)
		}
	case *syntax.DisabledExp:
		splitCalls(x.Value, out)
		splitCalls(x.Disabled, out)
	case *syntax.RefExp:
		for c, ix := range x.Forks {
			if ix != nil && ix.IndexSource() != nil {
				out[c] = true
			}
		}
	}
}

// ungated is e less the gates about it.
func ungated(e syntax.Exp) syntax.Exp {
	for d, ok := e.(*syntax.DisabledExp); ok; d, ok = e.(*syntax.DisabledExp) {
		e = d.Value
	}

	return e
}

// refIDs are the stages whose outs e takes values from, or a split in it its
// forks, less those that only fix the forks it reads another at.
func refIDs(e syntax.Exp) []string {
	var out []string

	eachRef(e, func(id string) {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	})

	return out
}

// eachRef calls fn with the stage of each reference FindRefs finds in e but
// for those of the sources a reference's fork indices name, and a merge's fork
// node, whose forks it gathers its value over.
func eachRef(e syntax.Exp, fn func(id string)) {
	switch x := e.(type) {
	case *syntax.RefExp:
		fn(x.Id)
	case *syntax.ArrayExp:
		for _, v := range x.Value {
			eachRef(v, fn)
		}
	case *syntax.MapExp:
		for _, k := range slices.Sorted(maps.Keys(x.Value)) {
			eachRef(x.Value[k], fn)
		}
	case *syntax.DisabledExp:
		eachRef(x.Disabled, fn)
		eachRef(x.Value, fn)
	case *syntax.MergeExp:
		eachRef(x.Value, fn)
	case *syntax.SplitExp:
		eachRef(x.Value, fn)
		sourceRef(x.Source, fn)
	}
}

// sourceRef is eachRef of the source of a split's forks.
func sourceRef(src syntax.MapCallSource, fn func(id string)) {
	switch x := src.(type) {
	case *syntax.MapCallSet:
		switch m := x.Master.(type) {
		case *syntax.RefExp:
			fn(m.Id)
		case *syntax.BoundReference:
			fn(m.Exp.Id)
		}
	case *syntax.ArrayExp, *syntax.MapExp:
	case syntax.Exp:
		eachRef(x, fn)
	}
}
