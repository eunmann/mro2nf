package cgnf

import (
	"fmt"
	"strings"
	"testing"
)

// TestScopesNest: when the calls of the sub-workflows themselves outgrow
// the entry workflow, runs of sub-workflows are sub-workflows too, each
// within the JVM's limits, called once, by a module that includes it, and
// passing on every channel a node outside it reads. No pipeline of the
// other tests is that large.
func TestScopesNest(t *testing.T) {
	const (
		count = 150
		width = 40 // channels each node defines, which the next one reads
	)

	nodes := make([]*wiring, count)

	for i := range nodes {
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

	root := (&project{}).scopes(nodes, &wiring{}, &wiring{})
	files := map[string]string{}
	addModules(files, root, nodes)

	var b strings.Builder

	b.WriteString("workflow {\n    main:\n")
	writeUnits(&b, root, nodes)
	b.WriteString("}\n")

	files["main.nf"] = b.String()
	bodies := workflowBodies(files)

	checkLimits(t, bodies)
	checkWiring(t, bodies)

	callers := map[string][]string{}

	for _, b := range bodies {
		for _, l := range b.main {
			if m := subCall.FindStringSubmatch(l); m != nil {
				callers[m[1]] = append(callers[m[1]], b.file)
			}
		}
	}

	nested := 0

	for _, b := range bodies {
		if b.name == "{" {
			continue
		}

		by := callers[b.name]
		if len(by) != 1 {
			t.Fatalf("workflow %s is called by %v, want one caller", b.name, by)
		}

		if by[0] == "main.nf" {
			continue
		}

		nested++

		if include := "include { " + b.name + " } from './" + b.name + ".nf'\n"; !strings.Contains(files[by[0]], include) {
			t.Errorf("%s calls %s but lacks %q", by[0], b.name, include)
		}
	}

	if nested == 0 {
		t.Errorf("%d of %d workflows are nested in a sub-workflow, want some", nested, len(bodies)-1)
	}
}
