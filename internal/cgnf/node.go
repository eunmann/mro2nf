package cgnf

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/eunmann/mro2nf/internal/cg"
)

// wiring is a run of workflow statements: its steps, the stage module
// aliases they call, the channels they define and read, which tie it to the
// runs before and after it, and a node's sources of runsChannel.
type wiring struct {
	steps      []step
	incs       []string
	uses, defs []string
	runs       []string
}

// step is statements that call no process, or the statements that call one
// process or sub-workflow, calls.
type step struct {
	lines []string
	calls string
}

func (w *wiring) linef(format string, args ...any) {
	if n := len(w.steps); n == 0 || w.steps[n-1].calls != "" {
		w.steps = append(w.steps, step{})
	}

	last := &w.steps[len(w.steps)-1]
	last.lines = append(last.lines, fmt.Sprintf(format, args...))
}

// run calls process with the channel in.
func (w *wiring) run(process, in string) {
	w.steps = append(w.steps, step{lines: []string{process + "(" + in + ")"}, calls: process})
}

func (w *wiring) lines() []string {
	var out []string
	for _, st := range w.steps {
		out = append(out, st.lines...)
	}

	return out
}

// use is channel name, which w reads.
func (w *wiring) use(name string) string {
	if !slices.Contains(w.uses, name) {
		w.uses = append(w.uses, name)
	}

	return name
}

// def is channel name, which w defines.
func (w *wiring) def(name string) string {
	w.defs = append(w.defs, name)

	return name
}

// The channels a node defines for the nodes after it.
func outsOf(i int) string  { return "o" + strconv.Itoa(i) + "_outs" }
func forksOf(i int) string { return "o" + strconv.Itoa(i) + "_forks" }
func gatesOf(i int) string { return "o" + strconv.Itoa(i) + "_gates" }
func doneOf(i int) string  { return "d" + strconv.Itoa(i) }

// The positions of a node's outs dirs and of its fork dirs in what its
// posting task emits (stage.nf postFlags), each before their value records
// and refs.
const (
	postedOuts  = 1
	postedForks = 4
)

// entryForks is the channel of PLAN's record of the forks of every
// entry-fed root, a map by root.
const entryForks = "entry_forks"

// seed is the instance forkOn extends by the first of a node's roots.
const seed = "channel.of([[], [], [], []])"

// entryRoot is the channel of root's own forks of entryForks.
func entryRoot(w *wiring, root string) string {
	return fmt.Sprintf("ENTRY_ROOT(%s, %s)", w.use(entryForks), gstr(root))
}

// node wires node i: its instances, enumerated root by root from the fork
// elements and records its roots' feeders write, of which those the
// invocation's node is not forked on run at one fork only (ALIASES); its
// gates, which the
// driver evaluates once its preflights are done so a disabled instance
// runs no task; the outs its enabled instances stage, item by item; its
// process call; its outputs, each file one names by reference resolved
// against what its posting task staged, and a disabled instance standing
// in with none; and, of a preflight, PLAN's records held until it is done.
func (p *project) node(i int, n cg.TopoNode) (*wiring, error) {
	meta, err := p.nodeMeta(n)
	if err != nil {
		return nil, err
	}

	w := &wiring{}
	w.linef("// %s", n.Fqid)

	reads := make([]readArgs, len(n.Reads))
	for x, r := range n.Reads {
		reads[x] = p.read(w, i, n, r)
	}

	first := "[]"
	if len(reads) > 0 {
		first = reads[0].mine
	}

	inst := p.instances(w, i, n)
	p.gate(w, i, n, inst, meta, first)

	run, fields := readAll(w, i, reads)
	proc := stageProcess(n.Fqid)
	in := p.input(w, n, run, fields)

	taken, sources := fmt.Sprintf("n%d", i), fmt.Sprintf("SOURCES(n%d)", i)
	if n.Split {
		splitTriad(w, i, proc, in)
		proc += joinPhase
		taken, sources = fmt.Sprintf("s%d", i), fmt.Sprintf("JOIN_SOURCES(j%d)", i)
	} else {
		proc += mainPhase
		w.incs = append(w.incs, "STAGE as "+proc)
		w.linef("n%d = %s", i, in)
		w.run(proc, fmt.Sprintf("n%d", i))
	}

	w.runs = []string{taken, proc + ".out.posted"}

	if holds := p.holdsAt(i); len(holds) > 0 {
		done := w.def(doneOf(i))
		w.linef("%s = DONE(%s.out.posted)", done, proc)

		for _, h := range holds {
			w.linef("%s = AFTER(%s, %s)", w.def(nodesAfter(h)), w.use(nodesAfter(h[:len(h)-1])), done)
		}
	}

	p.posted(w, i, n, proc, sources, p.aliases(w, i, n, inst, meta))

	return w, nil
}

// aliases is the channel of collapsible node i's instances, inst, that run
// no job of their own (ALIASES), where a node reads what it posts; "" for
// a node no invocation forks on fewer of its roots.
func (p *project) aliases(w *wiring, i int, n cg.TopoNode, inst, meta string) string {
	outs, forks, gates := p.consumed(n.Fqid)
	if !n.Collapsible || (!outs && !forks && !gates) {
		return ""
	}

	w.linef("a%d = ALIASES(%s, %s, %s)", i, inst, w.use(nodesAfter(p.preflightsOf(n))), meta)

	return fmt.Sprintf("a%d", i)
}

// posted wires what node i's tasks, proc, posted for the nodes that read
// it: its outs, its forks and its gates, each instance's own or, where it
// runs no job, its representative's (aliases, ALIASED).
func (p *project) posted(w *wiring, i int, n cg.TopoNode, proc, sources, aliases string) {
	aliased := func(items string) string {
		if aliases == "" {
			return items
		}

		return fmt.Sprintf("ALIASED(%s, %s)", items, aliases)
	}

	outs, forks, gates := p.consumed(n.Fqid)
	if outs || forks {
		w.linef("r%d = %s", i, sources)
	}

	for _, o := range []struct {
		used bool
		name string
		at   int
	}{{outs, outsOf(i), postedOuts}, {forks, forksOf(i), postedForks}} {
		if o.used {
			w.linef("%s = %s", w.def(o.name), aliased(fmt.Sprintf("POSTED(%s.out.posted, b%d.skip, r%d, %d)", proc, i, i, o.at)))
		}
	}

	if gates {
		w.linef("%s = %s", w.def(gatesOf(i)), aliased(fmt.Sprintf("GATES(%s.out.posted, b%d.skip)", proc, i)))
	}
}

// readAll wires node i's reads of its enabled instances: a READ each, and
// a REKEY before each that joins on other roots than the read before it.
// It returns the channel of the instances with every read, and the fields
// of the reads since they were last keyed.
func readAll(w *wiring, i int, reads []readArgs) (string, string) {
	run := fmt.Sprintf("b%d.run", i)

	since := make([]string, 0, len(reads))

	for x, r := range reads {
		if x > 0 && r.mine != reads[x-1].mine {
			run = fmt.Sprintf("REKEY(%s, [%s], %s)", run, strings.Join(since, ", "), r.mine)
			since = since[:0]
		}

		w.linef("u%d = READ(%s, %s)", i, run, r.src)
		run = "u" + strconv.Itoa(i)
		since = append(since, r.fields)
	}

	return run, "[" + strings.Join(since, ", ") + "]"
}

// input is the channel of node i's enabled instances, run, as its process
// takes them, with the outputs fields gives each read since they were last
// keyed, each with the entry files it reads: those PLAN lists for its fork
// of the node's roots PLAN writes, or, where a stage writes that fork, of
// those PLAN alone writes (cg.PlanFiles).
func (p *project) input(w *wiring, n cg.TopoNode, run, fields string) string {
	if !p.readers[n.Fqid] {
		return fmt.Sprintf("INPUT(%s, %s)", run, fields)
	}

	var fed, every []int

	for x, r := range n.Roots {
		root := p.roots[r]
		if len(root.Producers) == 0 {
			fed = append(fed, x)
		}

		if len(root.Producers) == 0 || root.Entry {
			every = append(every, x)
		}
	}

	at := ilist(fed)
	if len(every) > len(fed) {
		at = ilist(every) + ", " + at
	}

	return fmt.Sprintf("INPUT_ENTRY(%s, %s, [%s], %s)", run, w.use("entry"), at, fields)
}

// instances is the expression of node i's instances: root by root, each
// with the partner elements it zips. Each step is assigned to i<i>, which
// it returns, or the seed channel when the node has no step.
func (p *project) instances(w *wiring, i int, n cg.TopoNode) string {
	inst := seed
	step := func(expr string) {
		w.linef("i%d = %s", i, expr)
		inst = "i" + strconv.Itoa(i)
	}

	zr := zipRoots(n)
	for _, root := range n.Roots {
		step(p.forkOn(w, inst, n, root, zr))
	}

	for _, z := range n.Zips {
		step(p.zip(w, inst, z, n, zr))
	}

	return inst
}

// nodesAfter is the channel of PLAN's node records held until every
// preflight of pfs, node indices in ascending order, is done; nodes itself
// for none.
func nodesAfter(pfs []int) string {
	if len(pfs) == 0 {
		return "nodes"
	}

	ids := make([]string, len(pfs))
	for x, i := range pfs {
		ids[x] = strconv.Itoa(i)
	}

	return "nodes_after_" + strings.Join(ids, "_")
}

// preflightsOf are the node indices of n's preflights, ascending.
func (p *project) preflightsOf(n cg.TopoNode) []int {
	out := make([]int, len(n.Preflights))
	for x, pf := range n.Preflights {
		out[x] = p.index[pf]
	}

	slices.Sort(out)

	return out
}

// holdsAt are the prefixes of every node's preflights that end at
// preflight i, each held once, after the prefix before it, whatever the
// number of nodes that wait for it. Nextflow adds each edge of its DAG in
// time linear in the edges before it, so a hold per node would make the
// launch quadratic in the nodes.
func (p *project) holdsAt(i int) [][]int {
	var out [][]int

	for _, n := range p.topo.Nodes {
		pfs := p.preflightsOf(n)

		at := slices.Index(pfs, i)
		if at >= 0 && !slices.ContainsFunc(out, func(h []int) bool { return slices.Equal(h, pfs[:at+1]) }) {
			out = append(out, pfs[:at+1])
		}
	}

	return out
}

// zipRoots are node n's roots, in its order, that one of its zips splits
// over, or takes a row at: an instance carries the index token of its fork
// of each.
func zipRoots(n cg.TopoNode) []string {
	var out []string

	for _, r := range n.Roots {
		if slices.ContainsFunc(n.Zips, func(z cg.Zip) bool { return slices.Contains(z.Path(), r) }) {
			out = append(out, r)
		}
	}

	return out
}

// positions are the positions in roots of each of xs, -1 for one it lacks.
func positions(roots, xs []string) []int {
	out := make([]int, len(xs))
	for x, r := range xs {
		out[x] = slices.Index(roots, r)
	}

	return out
}

// allElements are root's fork elements any node reads, in the order of their
// dirs.
func (p *project) allElements(root string) []cg.Elements {
	var out []cg.Elements

	for _, n := range p.topo.Nodes {
		for _, e := range n.Elements {
			if e.Of == root && !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	}

	slices.SortFunc(out, func(a, b cg.Elements) int { return strings.Compare(a.Dir(), b.Dir()) })

	return out
}

// forkOn extends node n's instances, inst, by one of its roots. An
// entry-fed root's forks are PLAN's records, passed as values; a stage-fed
// root's are the element items its producers posted, each those of its own
// outer forks, with the element where n reads it, and PLAN's records where an
// invocation's entry can fix some (TopoRoot.Entry), which no producer posts.
// A root in zr takes its index token.
func (p *project) forkOn(w *wiring, inst string, n cg.TopoNode, root string, zr []string) string {
	r := p.roots[root]

	dirs := cg.ElementDirs(n.Elements, root)
	for _, d := range []string{cg.BareDir(root), root} {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}

	srcs := make([]string, 0, len(r.Producers)+1)
	for _, prod := range r.Producers {
		srcs = append(srcs, p.elements(w, r, prod, dirs, r.Keyed))
	}

	if len(r.Producers) == 0 || r.Entry {
		srcs = append(srcs, entryRoot(w, root))
	}

	src := srcs[0]
	if len(srcs) > 1 {
		src += ".mix(" + strings.Join(srcs[1:], ", ") + ")"
	}

	return fmt.Sprintf("FORK(%s, %s, %s, %t)", inst, src, ilist(positions(n.Roots, r.Outer)), slices.Contains(zr, root))
}

// zip adds to node n's instances, inst, z.Node's partner element at the
// index tokens of their forks of z's roots (cg.Zip.Path), to those within
// one of z's patterns where it has any.
func (p *project) zip(w *wiring, inst string, z cg.Zip, n cg.TopoNode, zr []string) string {
	q := p.index[z.Node]

	limits := make([]string, len(z.Patterns))
	for x, rp := range z.Patterns {
		limits[x] = limitsArg(n, rp)
	}

	return fmt.Sprintf("ZIP(%s, %s, %s, %s, %s, %s, [%s])", inst, w.use(forksOf(q)), ilist(positions(n.Roots, p.topo.Nodes[q].Roots)),
		glist(z.Dirs()), ilist(positions(zr, z.Path())), gstr(cg.AbsentName), strings.Join(limits, ", "))
}

// elements is the channel of the fork items of r its producer fqid posted
// in dirs, one per fork, of the first dir that holds it: an outer root the
// producer is forked on takes the producer's ordinal for it, any other the
// ordinal the item's name carries.
func (p *project) elements(w *wiring, r cg.TopoRoot, fqid string, dirs []string, keyed bool) string {
	forks, at := p.postedForks(w, r, fqid)

	return fmt.Sprintf("ELEMENTS(%s, %s, %s, %t)", forks, glist(dirs), at, keyed)
}

// postedForks is the channel of the forks fqid, a producer of r, posted, and
// the positions of r's outer roots among those fqid is forked on: of a root
// posted by row, those rows gives each fork of the outer roots, keyed by it.
func (p *project) postedForks(w *wiring, r cg.TopoRoot, fqid string) (string, string) {
	if len(r.Rows) > 0 {
		return p.rows(w, r), ilist(positions(r.Outer, r.Outer))
	}

	prod := p.index[fqid]

	return w.use(forksOf(prod)), ilist(positions(p.topo.Nodes[prod].Roots, r.Outer))
}

// rows is the channel of the forks of r, which its producer posts by row
// (cg.TopoRoot.Rows), each fork of its outer roots with those of its row: the
// outer forks enumerated as a node's are (forkOn), then given the row their
// index tokens of r's Rows name. The first node to read r defines it, for
// all.
func (p *project) rows(w *wiring, r cg.TopoRoot) string {
	at := slices.IndexFunc(p.topo.Roots, func(x cg.TopoRoot) bool { return x.Fqid == r.Fqid })
	name := fmt.Sprintf("rows%d", at)

	if p.joined[r.Fqid] {
		return w.use(name)
	}

	p.joined[r.Fqid] = true

	prod := p.index[r.Producers[0]]
	inst := seed

	for _, o := range r.Outer {
		w.linef("f%d = %s", at, p.forkOn(w, inst, cg.TopoNode{Roots: r.Outer, Elements: p.allElements(o)}, o, r.Rows))
		inst = fmt.Sprintf("f%d", at)
	}

	dirs := append([]string{cg.CountNode(r.Fqid), cg.BareDir(r.Fqid)}, cg.ElementDirs(p.allElements(r.Fqid), r.Fqid)...)

	w.linef("%s = ROWS(%s, %s, %s, %s, %s)", w.def(name), inst, w.use(forksOf(prod)), ilist(positions(r.Outer, p.topo.Nodes[prod].Roots)),
		glist(dirs), gstr(r.Fqid))

	return name
}

// counts is the channel of root's count records (cg.CountNode), keyed by
// the ordinals of its outer roots as a node's outs are by the node's.
func (p *project) counts(w *wiring, root string) string {
	r := p.roots[root]

	srcs := make([]string, len(r.Producers))
	for x, prod := range r.Producers {
		forks, at := p.postedForks(w, r, prod)
		srcs[x] = fmt.Sprintf("COUNTS(%s, %s, %s)", forks, gstr(cg.CountNode(root)), at)
	}

	src := srcs[0]
	if len(srcs) > 1 {
		src += ".mix(" + strings.Join(srcs[1:], ", ") + ")"
	}

	return src
}

// gate decides each of node i's instances, inst, enabled or disabled,
// b<i>.run or b<i>.skip, from PLAN's record of the node, and the gate
// values each stage whose outs gate it posted at the fork they share or the
// gate aligns (cg.Gate), keyed by the instance's ordinals of the gate's own
// roots. Each instance carries
// on as its d the meta of its tasks, planned from the record and the
// node's own meta. PLAN's records reach it once its preflights are done,
// so no instance of it is gated before. An instance is keyed by its
// ordinals of the roots of the stage its first gate joins on, and again,
// by REGATE, only before a gate joining on other roots; an enabled
// instance leads with its ordinals, at positions at, of the roots its
// first read joins on.
func (p *project) gate(w *wiring, i int, n cg.TopoNode, inst, meta, at string) {
	keys := make([]string, len(n.Gates))
	for x, gp := range n.Gates {
		mine, _, _ := p.joinOn(n, p.rootsOf(gp.Node), gp.Align)
		keys[x] = ilist(mine)
	}

	first := "[]"
	if len(keys) > 0 {
		first = keys[0]
	}

	gated := fmt.Sprintf("GATE(%s, %s, %s, %s)", inst, w.use(nodesAfter(p.preflightsOf(n))), meta, first)
	since := make([]string, 0, len(n.Gates))

	for x, gp := range n.Gates {
		w.linef("g%d = %s", i, gated)

		in := fmt.Sprintf("g%d", i)
		if x > 0 && keys[x] != keys[x-1] {
			in = fmt.Sprintf("REGATE(%s, [%s], %s)", in, strings.Join(since, ", "), keys[x])
			since = since[:0]
		}

		gated = fmt.Sprintf("GATED(%s, %s)", in, w.use(gatesOf(p.index[gp.Node])))
		since = append(since, fmt.Sprintf("[%s, %s]", ilist(positions(n.Roots, gp.Roots)), gstr(cg.GateToken(n.Fqid, gp, ""))))
	}

	w.linef("b%d = ENABLED(%s, [%s], %s)", i, gated, strings.Join(since, ", "), at)
}

// readArgs is what an instance reads of one node: the channel READ
// combines, the positions in the reader's key of the roots that channel is
// keyed by, and the outputs it reads of its items.
type readArgs struct {
	src, mine, fields string
}

// read is what READ takes for each enabled instance of node i to read of
// node r.Node, the instances of it r's patterns give it (cg.ReadPattern).
// With one pattern and no limit, the channel is the upstream's outs, keyed
// by its whole key, when node i shares every root of it or aligns it with
// one of its own, whose ordinal it then joins on, so an instance stages the
// one upstream instance it reads; or a gather of the outputs it reads of
// every instance under the roots it shares and aligns, ordered by the
// upstream's key, not by completion, which waits for all of the upstream,
// as mrp waits for every fork of a node a node reads. With more, or a
// limit, it is the instances each instance's patterns give it (NEEDS). A
// read of a root's counts always gathers: a disabled producer posts none.
func (p *project) read(w *wiring, i int, n cg.TopoNode, r cg.Read) readArgs {
	upRoots := p.rootsOf(r.Node)
	fields := fieldsArg(r.Fields)
	counted, isCount := cg.CountRoot(r.Node)

	var outs string
	if isCount {
		outs = p.counts(w, counted)
	} else {
		outs = w.use(outsOf(p.index[r.Node]))
	}

	if len(r.Patterns) > 1 || (len(r.Patterns) == 1 && r.Patterns[0].When != nil) {
		all := make([]int, len(n.Roots))
		for x := range all {
			all[x] = x
		}

		return readArgs{fmt.Sprintf("NEEDS(b%d.run, %s, %s, %s)", i, outs, p.patternsArg(n, upRoots, r.Patterns), fields), ilist(all), allFields}
	}

	var align map[string]string
	if len(r.Patterns) == 1 {
		align = r.Patterns[0].Align
	}

	mine, theirs, gather := p.joinOn(n, upRoots, align)
	if gather || isCount {
		return readArgs{fmt.Sprintf("GATHER(b%d.run, %s, %s, %s, %s)", i, outs, ilist(mine), ilist(theirs), fields), ilist(mine), allFields}
	}

	return readArgs{outs, ilist(mine), fields}
}

// rootsOf are the roots the items of node, a stage node or a root's counts
// (cg.CountNode), are keyed by.
func (p *project) rootsOf(node string) []string {
	if root, ok := cg.CountRoot(node); ok {
		return p.roots[root].Outer
	}

	return p.topo.Nodes[p.index[node]].Roots
}

// joinOn are the positions in node n's key, mine, and in the key of an
// upstream node forked on up, theirs, of each root of up that n shares or
// align pairs with one of its own, in up's order, and whether up has a root
// that is neither, which a read gathers.
func (p *project) joinOn(n cg.TopoNode, up []string, align map[string]string) ([]int, []int, bool) {
	var mine, theirs []int

	gather := false

	for x, root := range up {
		at := slices.Index(n.Roots, root)
		if aligned, ok := align[root]; ok {
			at = slices.Index(n.Roots, aligned)
		}

		if at >= 0 {
			mine, theirs = append(mine, at), append(theirs, x)
		} else {
			gather = true
		}
	}

	return mine, theirs, gather
}

// patternsArg is NEEDS's patterns of node n's read of an upstream node
// forked on up, each [limits, mine, theirs]: the limits a list of [position
// in n's key, ordinals], and the positions in n's key and in the upstream's
// of the roots the pattern joins on (joinOn).
func (p *project) patternsArg(n cg.TopoNode, up []string, ps []cg.ReadPattern) string {
	out := make([]string, len(ps))

	for x, rp := range ps {
		mine, theirs, _ := p.joinOn(n, up, rp.Align)
		out[x] = fmt.Sprintf("[%s, %s, %s]", limitsArg(n, rp), ilist(mine), ilist(theirs))
	}

	return "[" + strings.Join(out, ", ") + "]"
}

// limitsArg is the limits of node n's pattern rp, each [position in n's
// key, ordinals].
func limitsArg(n cg.TopoNode, rp cg.ReadPattern) string {
	limits := make([]string, 0, len(rp.When))

	for _, root := range slices.Sorted(maps.Keys(rp.When)) {
		limits = append(limits, fmt.Sprintf("[%d, %s]", slices.Index(n.Roots, root), ilist(rp.When[root])))
	}

	return "[" + strings.Join(limits, ", ") + "]"
}

// allFields is the fields argument of a step that takes every output.
const allFields = "null"

// fieldsArg is the fields argument of a step that takes the outputs
// fields, every output where fields is nil.
func fieldsArg(fields []string) string {
	if fields == nil {
		return allFields
	}

	return glist(fields)
}

// splitTriad runs split node i's instances, in: its split, a main per
// chunk the split returned, and its join over every chunk's outs, j<i>,
// each task staging the instance's inputs, which the chunks and the join
// read joined to the split's outputs once, x<i>.
func splitTriad(w *wiring, i int, proc, in string) {
	split, chunk, join := proc+splitPhase, proc+mainPhase, proc+joinPhase
	w.incs = append(w.incs, fmt.Sprintf("STAGE_SPLIT as %s ; STAGE_MAIN as %s ; STAGE_JOIN as %s", split, chunk, join))
	w.linef("s%d = %s", i, in)
	w.run(split, fmt.Sprintf("s%d", i))
	w.linef("x%d = SPLITS(%s.out.split, s%d)", i, split, i)
	w.run(chunk, fmt.Sprintf("CHUNKS(x%d)", i))
	w.linef("j%d = JOIN(x%d, %s.out.chunk)", i, i, chunk)
	w.run(join, fmt.Sprintf("j%d", i))
}
