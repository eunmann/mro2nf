package cgnf

import (
	"errors"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/internal/cg"
	"github.com/eunmann/mro2nf/test/wide"
	"github.com/google/go-cmp/cmp"
)

// workflowBody is one workflow of a generated file: its takes, the
// statements of its main section and its emits.
type workflowBody struct {
	file, name         string
	takes, main, emits []string
}

// weight is the body's weight as the layout bounds it.
func (w workflowBody) weight() int {
	return linesWeight(w.main) + portCost*(len(w.takes)+len(w.emits))
}

// parseWorkflows lists the workflows of a generated .nf file.
func parseWorkflows(file, text string) []workflowBody {
	var (
		out     []workflowBody
		cur     *workflowBody
		section *[]string
	)

	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(line, "workflow "):
			cur = &workflowBody{file: file, name: strings.TrimSuffix(strings.TrimPrefix(line, "workflow "), " {")}
			section = &cur.main
		case cur == nil:
		case line == "}":
			out = append(out, *cur)
			cur = nil
		case line == "    take:":
			section = &cur.takes
		case line == "    main:":
			section = &cur.main
		case line == "    emit:":
			section = &cur.emits
		case strings.TrimSpace(line) != "":
			*section = append(*section, strings.TrimSpace(line))
		}
	}

	return out
}

func emitWide(t *testing.T, p wide.Pipeline) (string, map[string]string) {
	t.Helper()

	dir := t.TempDir()
	if err := p.Write(dir); err != nil {
		t.Fatal(err)
	}

	out := t.TempDir()
	opts := Options{OutDir: out, MroPaths: []string{dir}, Version: "test"}

	if err := Emit(filepath.Join(dir, "pipeline.mro"), opts); err != nil {
		t.Fatal(err)
	}

	return dir, readTree(t, out)
}

// TestEmitBoundsEveryWorkflow (#503, #541): a pipeline of over 500 stage
// calls of every shape compiles into workflows none of which outgrows the
// JVM's limits, whatever the size or the shape of its .mro pipelines: each
// sub-pipeline call is a workflow, TREE's 150 calls too, which are more than
// one holds with their wiring, and FANIN's 210 inputs reach its workflow in
// lists. Each workflow mixes the outs bundles its own units publish for
// OUTS, so the 1600 nodes OUTS_WIDE's rs reads do not outgrow the entry
// workflow. No workflow weighs more than maxWeight or takes more than
// maxTakes channels, and each defines every channel before it reads it.
// The calls of 210 and 1600 stages outgrow a workflow without their wiring
// too, so they alone are cut into parts, whose names no other project holds.
func TestEmitBoundsEveryWorkflow(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name  string
		p     wide.Pipeline
		reads int // the nodes the pipeline outs read
		parts bool
	}{
		{"calls", wide.New(32, 150, 0), 1, false},
		{"takes", wide.New(2, 150, 210), 211, true},
		{"outs", wide.Outs(1600), 1600, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			if c.p.Stages < 500 {
				t.Fatalf("the wide pipeline has %d stage calls, want at least 500", c.p.Stages)
			}

			dir, tree := emitWide(t, c.p)
			bodies := workflowBodies(tree)

			if total := checkLimits(t, bodies); total < 4*maxWeight {
				t.Errorf("the wide pipeline weighs %d, too little to need more than a few workflows", total)
			}

			checkWiring(t, bodies)
			checkPublished(t, bodies, c.reads)
			checkRuns(t, bodies)

			d := cmp.Diff(martianNames(t, dir), processNames(t, bodies))
			if c.parts != strings.Contains(d, `"W0:`) || !c.parts && d != "" {
				t.Errorf("process names (-the .mro's calls +the project's), want parts %t:\n%.2000s", c.parts, d)
			}
		})
	}
}

// TestEmitRefusesTooManyPorts: a sub-pipeline call that reads more stages
// than any workflow can take is refused by name, not emitted as a project
// the JVM cannot compile.
func TestEmitRefusesTooManyPorts(t *testing.T) {
	t.Parallel()

	src := t.TempDir()
	if err := wide.New(2, 3, 1600).Write(src); err != nil {
		t.Fatal(err)
	}

	err := Emit(filepath.Join(src, "pipeline.mro"), Options{OutDir: filepath.Join(t.TempDir(), "proj"), MroPaths: []string{src}})
	if !errors.Is(err, errPipelinePorts) || !strings.Contains(err.Error(), "FANIN") {
		t.Errorf("emit = %v, want %v of FANIN", err, errPipelinePorts)
	}
}

// martianNames are the fully qualified names of the processes of the
// pipeline.mro in dir, sorted, by the paths of its stage calls alone.
func martianNames(t *testing.T, dir string) []string {
	t.Helper()

	src, err := cg.ReadSource(filepath.Join(dir, "pipeline.mro"), []string{dir})
	if err != nil {
		t.Fatal(err)
	}

	_, topo, err := src.Witness([]string{dir})
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(topo.Nodes))

	for _, n := range topo.Nodes {
		calls := strings.Split(n.Fqid, ".")[1:]
		for i, call := range calls[:len(calls)-1] {
			calls[i] = scopeName(call)
		}

		phases := []string{"_MAIN"}
		if n.Split {
			phases = []string{"_SPLIT", "_MAIN", "_JOIN"}
		}

		for _, phase := range phases {
			names = append(names, strings.Join(calls, ":")+phase)
		}
	}

	slices.Sort(names)

	return names
}

// processNames are the fully qualified names Nextflow gives the stage
// processes of a project: the workflows that call each, from the entry
// workflow's calls on, and its own.
func processNames(t *testing.T, bodies []workflowBody) []string {
	t.Helper()

	var names []string

	var visit func(b workflowBody, prefix string)

	visit = func(b workflowBody, prefix string) {
		for _, l := range b.main {
			m := call.FindStringSubmatch(l)
			if m == nil || m[1] == "PLAN" || m[1] == "OUTS" {
				continue
			}

			if sub, ok := called(bodies, b, m[1]); ok {
				visit(sub, prefix+m[1]+":")
			} else if phase.MatchString(m[1]) {
				names = append(names, prefix+m[1])
			}
		}
	}

	visit(bodies[slices.IndexFunc(bodies, func(b workflowBody) bool { return b.name == entryName })], "")
	slices.Sort(names)

	return names
}

// entryName is the name parseWorkflows gives the entry workflow, which has
// none.
const entryName = "{"

var (
	// call matches a statement that calls a process or a workflow, which
	// assigns nothing, as a wiring workflow of stage.nf's does.
	call  = regexp.MustCompile(`^(\w+)\((.*)\)$`)
	phase = regexp.MustCompile(`_(SPLIT|MAIN|JOIN)$`)
)

// called is the workflow of the project that b calls name: one of its own
// module, or the one in the module below its own.
func called(bodies []workflowBody, b workflowBody, name string) (workflowBody, bool) {
	below := filepath.Join(filepath.Dir(b.file), name, "main.nf")
	if b.file == "main.nf" {
		below = filepath.Join(subworkflowDir, name, "main.nf")
	}

	i := slices.IndexFunc(bodies, func(x workflowBody) bool { return x.name == name && (x.file == b.file || x.file == below) })
	if i < 0 {
		return workflowBody{}, false
	}

	return bodies[i], true
}

// workflowBodies lists the workflows of a project's main.nf and its
// sub-workflow modules.
func workflowBodies(tree map[string]string) []workflowBody {
	var bodies []workflowBody

	for _, name := range slices.Sorted(maps.Keys(tree)) {
		if name == "main.nf" || strings.HasPrefix(name, subworkflowDir+"/") {
			bodies = append(bodies, parseWorkflows(name, tree[name])...)
		}
	}

	return bodies
}

// checkLimits checks that no workflow weighs more than maxWeight or takes
// more than maxTakes channels, and returns their total weight.
func checkLimits(t *testing.T, bodies []workflowBody) int {
	t.Helper()

	total := 0

	for _, b := range bodies {
		total += b.weight()

		if b.weight() > maxWeight || len(b.takes) > maxTakes {
			t.Errorf("%s: workflow %s weighs %d (max %d) and takes %d channels (max %d)", b.file, b.name, b.weight(), maxWeight, len(b.takes), maxTakes)
		}
	}

	return total
}

// TestEmitBoundsPlan (#509): PLAN writes the forks of every entry-fed root
// as one record, so neither PLAN's outputs nor the entry workflow's wiring
// of them grows with the roots: a pipeline of over 500 entry-fed roots has
// the PLAN process and the PLAN wiring of one of a few, and each of its
// workflows stays within the JVM's limits.
func TestEmitBoundsPlan(t *testing.T) {
	t.Parallel()

	few, many := wide.Roots(1, 1, 1), wide.Roots(8, 600, 3)

	fewDir, small := emitWide(t, few)
	dir, large := emitWide(t, many)

	if got := entryFedRoots(t, dir); got != many.Roots || got < 500 {
		t.Fatalf("the pipeline has %d entry-fed roots, want %d, at least 500", got, many.Roots)
	}

	if d := cmp.Diff(planOf(small["main.nf"], fewDir), planOf(large["main.nf"], dir)); d != "" {
		t.Errorf("PLAN and its wiring grow with the entry-fed roots (-%d roots +%d roots):\n%s", few.Roots, many.Roots, d)
	}

	bodies := workflowBodies(large)
	checkLimits(t, bodies)
	checkWiring(t, bodies)
}

// entryFedRoots counts the fork roots the entry values feed in the
// pipeline.mro in dir.
func entryFedRoots(t *testing.T, dir string) int {
	t.Helper()

	src, err := cg.ReadSource(filepath.Join(dir, "pipeline.mro"), []string{dir})
	if err != nil {
		t.Fatal(err)
	}

	p, err := newProject(src, Options{MroPaths: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}

	n := 0

	for _, r := range p.topo.Roots {
		if len(r.Producers) == 0 {
			n++
		}
	}

	return n
}

// planOf is main.nf's PLAN process and the statements of its entry
// workflow that read PLAN's records, with the pipeline's dir, which they
// name, left out.
func planOf(main, dir string) []string {
	main = strings.ReplaceAll(main, dir, "")
	start := strings.Index(main, "process PLAN {")
	end := start + strings.Index(main[start:], "\n}\n")
	out := strings.Split(main[start:end], "\n")

	for _, b := range parseWorkflows("main.nf", main) {
		for _, l := range b.main {
			if strings.Contains(l, "PLAN.out.") {
				out = append(out, l)
			}
		}
	}

	return out
}

// checkWiring checks that each workflow defines every channel of the
// project before it reads it, from a take, a statement or a call's emit,
// emits only channels it defines, and that each call of a sub-workflow
// passes its takes.
func checkWiring(t *testing.T, bodies []workflowBody) {
	t.Helper()

	channels := map[string]bool{}

	for _, b := range bodies {
		for _, c := range b.takes {
			channels[c] = true
		}

		for _, l := range b.main {
			if lhs, _ := assignment(l); lhs != "" {
				channels[lhs] = true
			}
		}
	}

	for _, b := range bodies {
		checkBody(t, b, bodies, channels)
	}
}

// checkBody checks b's wiring against the takes of each workflow it calls
// and the project's channels.
func checkBody(t *testing.T, b workflowBody, bodies []workflowBody, channels map[string]bool) {
	t.Helper()

	defined := map[string]bool{}
	for _, c := range b.takes {
		defined[c] = true
	}

	for _, l := range b.main {
		lhs, rhs := assignment(l)

		for _, c := range readNames(rhs) {
			if channels[c] && !defined[c] {
				t.Errorf("%s: workflow %s reads %s before it defines it: %s", b.file, b.name, c, l)
			}
		}

		if m := call.FindStringSubmatch(l); m != nil {
			if sub, ok := called(bodies, b, m[1]); ok && !slices.Equal(passed(m[2]), sub.channels()) {
				t.Errorf("%s: workflow %s calls %s(%s), which takes %v", b.file, b.name, m[1], m[2], sub.channels())
			}
		}

		defined[lhs] = true
	}

	for _, e := range b.emits {
		if !defined[e] {
			t.Errorf("%s: workflow %s emits %s, which it does not define", b.file, b.name, e)
		}
	}
}

// channels are the channels w takes: those it names of the lists it takes,
// or its takes.
func (w workflowBody) channels() []string {
	var out []string

	for _, l := range w.main {
		if lhs, rhs := assignment(l); strings.HasPrefix(rhs, "takes") {
			out = append(out, lhs)
		}
	}

	if out == nil {
		return w.takes
	}

	return out
}

// passed are the channels a call's arguments pass, lists of them too, by
// their names in the workflow called.
func passed(args string) []string {
	names := strings.FieldsFunc(args, func(c rune) bool { return strings.ContainsRune("[], ", c) })

	out := make([]string, len(names))
	for i, name := range names {
		out[i] = refOf(name).name
	}

	return out
}

var (
	identifier = regexp.MustCompile(`^\w+$`)
	quoted     = regexp.MustCompile(`'[^']*'|"[^"]*"`)
	nameRead   = regexp.MustCompile(`(?:^|[^.\w])(\w+)`)
)

// assignment is the channel a statement defines, if any, and the
// expression it evaluates.
func assignment(line string) (string, string) {
	lhs, rhs, ok := strings.Cut(line, " = ")
	if !ok || !identifier.MatchString(lhs) {
		return "", line
	}

	return lhs, rhs
}

// readNames are the names an expression reads, less quoted strings and
// members.
func readNames(expr string) []string {
	ms := nameRead.FindAllStringSubmatch(quoted.ReplaceAllString(expr, "''"), -1)

	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m[1]
	}

	return out
}

var (
	publishedNode = regexp.MustCompile(`PUBLISHED\(\w+, (\d+), `)
	publishedSub  = regexp.MustCompile(`\b(\w+)\.out\.` + publishedChannel)
)

// checkPublished checks that the n nodes the pipeline outs read each
// publish once, in the workflow that wires it, that each workflow mixes
// its sources at most maxTakes at a time and emits the mix, which its
// caller mixes once, and that OUTS reads the entry workflow's mix.
func checkPublished(t *testing.T, bodies []workflowBody, n int) {
	t.Helper()

	nodes := map[string]int{}

	for _, b := range bodies {
		mixed := map[string]int{}

		for _, l := range b.main {
			if lhs, rhs := assignment(l); lhs == publishedChannel {
				checkMix(t, b, rhs)
				countMatches(nodes, publishedNode, l)
				countMatches(mixed, publishedSub, l)
			}
		}

		for _, l := range b.main {
			m := call.FindStringSubmatch(l)
			if m == nil {
				continue
			}

			if sub, ok := called(bodies, b, m[1]); ok && slices.Contains(sub.emits, publishedChannel) != (mixed[m[1]] == 1) {
				t.Errorf("%s: %s emits %v, and workflow %s mixes what it publishes %d times", b.file, m[1], sub.emits, b.name, mixed[m[1]])
			}
		}
	}

	if len(nodes) != n || slices.ContainsFunc(slices.Collect(maps.Values(nodes)), func(k int) bool { return k != 1 }) {
		t.Errorf("%d nodes publish, some more than once (%v), want %d once each", len(nodes), nodes, n)
	}

	entry := slices.IndexFunc(bodies, func(b workflowBody) bool { return b.name == entryName })
	if entry < 0 || !slices.Contains(bodies[entry].main, "outs_in = HELD("+publishedChannel+".toList().map { xs -> ordered(xs) }, "+runsChannel+")") {
		t.Errorf("OUTS does not read the entry workflow's published mix once its nodes are done")
	}
}

// mixPart matches what a mix's statement holds between its sources.
var mixPart = regexp.MustCompile(`\.mix\(|, |\)`)

// checkRuns checks that OUTS waits for every one of the project's nodes,
// whether the pipeline outs read it or not: each workflow mixes, once each,
// the instances every node it calls takes and posts, and the mix of every
// workflow it calls that calls nodes, and emits the mix.
func checkRuns(t *testing.T, bodies []workflowBody) {
	t.Helper()

	for _, b := range bodies {
		var got, want []string

		for _, l := range b.main {
			if lhs, rhs := assignment(l); lhs == runsChannel {
				got = append(got, slices.DeleteFunc(mixPart.Split(rhs, -1), func(s string) bool { return s == "" })...)
			}

			if m := call.FindStringSubmatch(l); m != nil {
				want = append(want, runsOf(bodies, b, m[1], m[2])...)
			}
		}

		slices.Sort(got)
		slices.Sort(want)

		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("%s: workflow %s's mix of its nodes' runs (-want +got):\n%s", b.file, b.name, d)
		}

		if emits := slices.Contains(b.emits, runsChannel); emits != (len(want) > 0 && b.name != entryName) {
			t.Errorf("%s: workflow %s calls %d runs and emits their mix: %t", b.file, b.name, len(want), emits)
		}
	}
}

// runsOf are the sources b mixes for its call of name with args: what the
// first process of a node takes, what its last posts, and the mix of a
// workflow that has one.
func runsOf(bodies []workflowBody, b workflowBody, name, args string) []string {
	if sub, ok := called(bodies, b, name); ok {
		if slices.Contains(sub.emits, runsChannel) {
			return []string{name + ".out." + runsChannel}
		}

		return nil
	}

	posted := name + ".out.posted"

	switch {
	case strings.HasSuffix(name, splitPhase):
		return []string{args}
	case strings.HasSuffix(name, joinPhase):
		return []string{posted}
	case strings.HasSuffix(name, mainPhase) && strings.HasPrefix(args, "n"):
		return []string{args, posted}
	default:
		return nil
	}
}

// checkMix checks the sources b publishes, srcs: a sub-workflow emits
// them, and it mixes at most maxTakes at a time.
func checkMix(t *testing.T, b workflowBody, srcs string) {
	t.Helper()

	if b.name != entryName && !slices.Contains(b.emits, publishedChannel) {
		t.Errorf("%s: workflow %s mixes what it publishes but does not emit it", b.file, b.name)
	}

	for m := range strings.SplitSeq(srcs, ".mix(") {
		if k := len(publishedNode.FindAllString(m, -1)) + len(publishedSub.FindAllString(m, -1)); k > maxTakes {
			t.Errorf("%s: workflow %s mixes %d sources at once (max %d)", b.file, b.name, k, maxTakes)
		}
	}
}

// countMatches counts in counts each of re's first submatches in l.
func countMatches(counts map[string]int, re *regexp.Regexp, l string) {
	for _, m := range re.FindAllStringSubmatch(l, -1) {
		counts[m[1]]++
	}
}

// TestEmitBoundsEachNode: a node's wiring is a constant few lines and one
// per root, zip, gate and read of it, and of a split stage one more per
// phase and one for its split's outputs joined to its input; waiting for
// its preflights costs it none.
func TestEmitBoundsEachNode(t *testing.T) {
	dir := t.TempDir()
	if err := wide.New(2, 3, 0).Write(dir); err != nil {
		t.Fatal(err)
	}

	src, err := cg.ReadSource(filepath.Join(dir, "pipeline.mro"), []string{dir})
	if err != nil {
		t.Fatal(err)
	}

	p, err := newProject(src, Options{MroPaths: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}

	for i, n := range p.topo.Nodes {
		w, err := p.node(i, n)
		if err != nil {
			t.Fatal(err)
		}

		edges := len(n.Roots) + len(n.Zips) + len(n.Gates) + len(n.Reads)
		if n.Split {
			edges += 3
		}

		if lines := w.lines(); len(lines) > 7+edges {
			t.Errorf("%s: %d lines for %d edges:\n%s", n.Fqid, len(lines), edges, strings.Join(lines, "\n"))
		}
	}
}

// TestEmitWaitsOncePerPreflight (#512): Nextflow adds each edge of its DAG
// in time linear in the edges before it, so the project holds PLAN's
// records once per preflight, not each node's instances: one AFTER
// whatever the number of nodes below WIDE's one preflight, every one of
// which but the preflight gates on the held records.
func TestEmitWaitsOncePerPreflight(t *testing.T) {
	t.Parallel()

	after := regexp.MustCompile(`(?m)^\s*(\w+) = AFTER\(nodes, d\d+\)$`)
	gate := regexp.MustCompile(`GATE\((?:i\d+|channel\.of\(\[\[\], \[\], \[\], \[\]\]\)), (\w+), \[node: '`)

	for _, p := range []wide.Pipeline{wide.New(2, 3, 0), wide.New(32, 150, 0)} {
		_, tree := emitWide(t, p)
		nf := wiringNF(tree)

		held := after.FindAllStringSubmatch(nf, -1)
		if len(held) != 1 || strings.Count(nf, "AFTER(") != 1 {
			t.Fatalf("%d stage calls: %d AFTER calls, want 1", p.Stages, strings.Count(nf, "AFTER("))
		}

		gates := map[string]int{}
		for l := range strings.SplitSeq(nf, "\n") {
			countMatches(gates, gate, l)
		}

		if want := map[string]int{"nodes": 1, held[0][1]: p.Stages - 1}; !cmp.Equal(gates, want) {
			t.Errorf("%d stage calls: the records the nodes gate on are %v, want %v", p.Stages, gates, want)
		}
	}
}

// TestEmitReadsSharedOnce (#512): the meta every task shares reaches the
// nodes paired with PLAN's node records, which each node's GATE combines
// anyway, so no node combines it with its instances, an edge of
// Nextflow's DAG per node: of the whole project's workflows only the
// entry workflow's NODES and OUTS read it.
func TestEmitReadsSharedOnce(t *testing.T) {
	t.Parallel()

	_, tree := emitWide(t, wide.New(32, 150, 0))

	var got []string

	for _, b := range workflowBodies(tree) {
		if slices.Contains(b.takes, "shared") {
			t.Errorf("%s: workflow %s takes shared", b.file, b.name)
		}

		for _, l := range b.main {
			if _, rhs := assignment(l); slices.Contains(readNames(rhs), "shared") {
				head, _, _ := strings.Cut(l, "(")
				got = append(got, head)
			}
		}
	}

	if want := []string{"nodes = NODES", "OUTS"}; !cmp.Equal(got, want) {
		t.Errorf("the statements reading shared are %q, want %q", got, want)
	}
}
