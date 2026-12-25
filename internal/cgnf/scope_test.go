package cgnf

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/internal/cg"
	"github.com/eunmann/mro2nf/test/wide"
	"github.com/google/go-cmp/cmp"
)

// TestScopeName: a sub-pipeline call's workflow has the call's name, but
// for the names its module may hold already, whatever the pipeline: those
// of the wiring and the processes, of a pipeline's parts and the emitter's
// channels and functions, Groovy's keywords and classes, and a stage's
// phases. Each of those gets an underscore, and no two calls share a name.
func TestScopeName(t *testing.T) {
	plain := []string{"SC_RNA_COUNTER", "_BASIC_SC_RNA_COUNTER", "A", "W", "WIDE", "SPLIT", "X2", "STAGES"}
	taken := []string{
		"READ", "JOIN", "GATE", "PLAN", "OUTS", "HELD", "ROWS", "STAGE", "STAGE_MAIN", "W0", "W12", "URL", "UUID", "ALIGN_SPLIT", "ALIGN_MAIN", "_MAIN", "ALIGN_JOIN",
		"new", "nodes", "node_runs", "o1_outs", "wiring0", "shq", "Align", "String", "_x", "A_", "A__", "READ_",
	}

	calls := map[string]string{}

	for _, call := range slices.Concat(plain, taken) {
		name := scopeName(call)

		if want := slices.Contains(taken, call); (name != call) != want || strings.TrimSuffix(name, "_") != strings.TrimSuffix(call, "_") && name != call+"_" {
			t.Errorf("scopeName(%s) = %s, want an underscore added: %t", call, name, want)
		}

		if other, ok := calls[name]; ok {
			t.Errorf("calls %s and %s share the name %s", other, call, name)
		}

		calls[name] = call
	}
}

// TestScopesNest: a pipeline whose calls alone outgrow a workflow is cut
// into parts, and those into parts while their own calls outgrow it, each
// within the JVM's limits, called once, by the module that includes it, and
// passing on every channel a node outside it reads.
func TestScopesNest(t *testing.T) {
	const (
		count = 150
		width = 40 // channels each node defines, which the next one reads
	)

	nodes := make([]*wiring, count)
	topo := cg.Topology{Nodes: make([]cg.TopoNode, count)}

	for i := range nodes {
		topo.Nodes[i].Fqid = fmt.Sprintf("P.S%d", i)
		w := &wiring{}

		for j := range width {
			in := "0"
			if i > 0 {
				in = w.use(fmt.Sprintf("c%d_%d", i-1, j))
			}

			w.linef("%s = A(%s%s)", w.def(fmt.Sprintf("c%d_%d", i, j)), strings.Repeat("0, ", 20), in)
		}

		nodes[i] = w
	}

	root, err := (&project{topo: topo}).scopes(nodes, &wiring{}, &wiring{})
	if err != nil {
		t.Fatal(err)
	}

	files := map[string]string{"main.nf": workflowText("", nil, root.body, nil)}
	addModules(files, root, nodes)

	bodies := workflowBodies(files)
	entry := slices.IndexFunc(bodies, func(b workflowBody) bool { return b.file == "main.nf" })
	bodies[entry].name = entryName

	checkLimits(t, bodies)
	checkWiring(t, bodies)

	checkCalledOnce(t, files, bodies)
}

// checkCalledOnce checks that each workflow but the entry's is called once,
// by a module that includes it, and one of them by another.
func checkCalledOnce(t *testing.T, files map[string]string, bodies []workflowBody) {
	t.Helper()

	calls, nested := map[string]int{}, 0

	for _, b := range bodies {
		for _, l := range b.main {
			m := call.FindStringSubmatch(l)
			if m == nil {
				continue
			}

			sub, ok := called(bodies, b, m[1])
			if !ok {
				t.Fatalf("%s calls %s, which no module it includes holds", b.file, m[1])
			}

			calls[sub.file]++

			if b.name == entryName {
				continue
			}

			nested++

			if include := "include { " + m[1] + " } from './"; !strings.Contains(files[b.file], include) {
				t.Errorf("%s calls %s but lacks %q", b.file, m[1], include)
			}
		}
	}

	for _, b := range bodies {
		if b.name != entryName && calls[b.file] != 1 {
			t.Errorf("%s is called %d times, want once", b.file, calls[b.file])
		}
	}

	if nested == 0 {
		t.Errorf("no workflow of %d is nested in a part", len(bodies)-1)
	}
}

// TestNamesSurviveGrowth: a pipeline that outgrows one workflow keeps its
// processes in it, and leaves their wiring to workflows that hold none, so
// every process of the small pipeline has the same fully qualified name in
// the grown one, whose tasks a -resume then finds.
func TestNamesSurviveGrowth(t *testing.T) {
	t.Parallel()

	_, small := emitWide(t, wide.New(2, 3, 2))
	_, grown := emitWide(t, wide.New(32, 150, 100))

	if strings.Contains(wiringNF(small), "workflow wiring0 {") {
		t.Fatal("the small pipeline is already split: shrink it")
	}

	for _, module := range []string{"main.nf", modulePath([]string{"TREE"})} {
		if !strings.Contains(grown[module], "workflow wiring0 {") {
			t.Errorf("%s of the grown pipeline is not split: grow it", module)
		}
	}

	before, after := processNames(t, workflowBodies(small)), processNames(t, workflowBodies(grown))

	for _, name := range before {
		if !slices.Contains(after, name) {
			t.Errorf("process %s is renamed or gone", name)
		}
	}
}

// TestUnwireRenamesWhatItPasses: a statement moved out of its workflow
// reads a process's output or an instance's branch as a take of its own
// name, and leaves quoted text alone.
func TestUnwireRenamesWhatItPasses(t *testing.T) {
	w := &wiring{uses: []string{"nodes"}}
	w.linef("// P.A")
	w.linef("b0 = ENABLED(nodes, [node: 'P.b0.skip'])")
	w.linef("n0 = INPUT(b0.run)")
	w.run("A_MAIN", "n0")
	w.linef("%s = POSTED(A_MAIN.out.posted, b0.skip, 'n0', 'it\\'s n0')", w.def("o0_outs"))

	l := &layout{nodes: []*wiring{w}}
	s := &scope{path: []string{"P"}, units: []*unit{{}}, nodes: []int{0}, takes: []string{"nodes"}, emits: []string{"o0_outs"}}
	l.unwire(s)

	want := []string{
		"wiring0(nodes)", "n0 = wiring0.out.n0", "b0_skip = wiring0.out.b0_skip",
		"A_MAIN(n0)",
		"wiring1(A_MAIN.out.posted, b0_skip)", "o0_outs = wiring1.out.o0_outs",
	}
	if d := cmp.Diff(want, s.body); d != "" {
		t.Errorf("statements (-want +got):\n%s", d)
	}

	got := make([][]string, len(s.wirings))
	for i, w := range s.wirings {
		got[i] = slices.Concat(w.takes, w.body, w.emits)
	}

	wirings := [][]string{
		{"nodes", "// P.A", "b0 = ENABLED(nodes, [node: 'P.b0.skip'])", "n0 = INPUT(b0.run)", "b0_skip = b0.skip", "n0", "b0_skip"},
		{"A_MAIN_posted", "b0_skip", "o0_outs = POSTED(A_MAIN_posted, b0_skip, 'n0', 'it\\'s n0')", "o0_outs"},
	}
	if d := cmp.Diff(wirings, got); d != "" {
		t.Errorf("wiring workflows (-want +got):\n%s", d)
	}
}

// TestOrderedRefusesACycle: two sub-pipelines that read each other's
// stages, which no .mro can call, are refused, not wired out of order.
func TestOrderedRefusesACycle(t *testing.T) {
	node := func(def, use string) *wiring { return &wiring{defs: []string{def}, uses: []string{use}} }
	l := &layout{nodes: []*wiring{node("a", ""), node("b", "a"), node("c", "b")}}
	units := []*unit{{sub: &scope{nodes: []int{0, 2}}}, {node: 1}}

	if _, err := l.ordered(units); !errors.Is(err, errPipelineCycle) {
		t.Errorf("ordered = %v, want %v", err, errPipelineCycle)
	}
}
