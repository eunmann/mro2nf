package cg

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/martian-lang/martian/martian/syntax"
)

// standInSkipped are the fixtures and corpus entries the stand-in cannot
// run, by why.
func standInSkipped() map[string]string {
	return map[string]string{
		"split_gate_entry": "it zips entry collections with SRC's outs, whose keys and lengths no stand-in knows",
		"forkdisabled":     "GATED zips the entry's xs with FLAGS's skips, whose length no stand-in knows",
		"post_outer_fork":  "SRC's post fails, as mrp does (TestPostFailsUnderAnOuterForkItDoesNotHold)",
		"witness_known_inner": "its witness's rows differ in length, where ROW's post fails as mrp's run panics " +
			"(map filtering an array); its literal is TestMrpDiff's",
		"gated_split_source": "mrp runs it only with GATE on, which a stand-in holds off (TestSplitOfABareReference)",
		"gated_sub_source":   "it runs only with GATE on, which a stand-in holds off (TestKindlessSource)",
		"gated_sibling_rows": "mrp runs it only with GATE on, which a stand-in holds off (TestPostOfAGatedSiblingRow)",
		"gated_row_chain":    "mrp runs it only with GATE on, which a stand-in holds off (TestReadOfAGatedChain)",
	}
}

// TestStandInStagesOnlyWhatItReads holds every instance of every fixture to
// mrp's data movement: an mrp job reads, of each node its bindings read,
// the outs of the forks its resolution reads, so an instance may be given
// no more instances of a node than its resolution reads, or one where it
// reads none, the instance a value the gate holds disabled would read, and
// a node's instances no fork or partner element none of them reads. It
// runs each fixture's literal invocation and its witness's, whose
// collections all fork, and of different lengths where nested.
func TestStandInStagesOnlyWhatItReads(t *testing.T) {
	var found []string

	// unread are the elements a node's instances are given, true until one
	// of them reads its own: one alone may be given an element a gate holds
	// off.
	unread := map[string]bool{}

	for _, e := range sweepEntries(t) {
		if _, skip := standInSkipped()[e.name]; skip {
			continue
		}

		src, err := ReadSource(e.mro, e.mroPath)
		if err != nil {
			t.Fatalf("%s: %v", e.label, err)
		}

		witness, _, err := src.Witness(e.mroPath)
		if err != nil {
			t.Fatalf("%s: witness: %v", e.label, err)
		}

		literal, err := Load(e.mro, "", e.mroPath)
		if err != nil {
			t.Fatalf("%s: %v", e.label, err)
		}

		for kind, g := range map[string]*Graph{"literal": literal, "witness": witness} {
			name := e.label + " " + kind

			t.Run(name, func(t *testing.T) {
				s := standInOf(t, g)
				s.audit = func(a stagingAudit) {
					st, err := g.Stage(a.node.Fqid)
					if err != nil {
						t.Fatal(err)
					}

					gated := gatedValueReads(g, st)
					maps.Copy(gated, countGates(g, a.given))
					found = append(found, overstaged(name, a, gated)...)

					noteUnread(unread, name, a)
				}

				s.stages()
			})
		}
	}

	for k, un := range unread {
		if un {
			found = append(found, k)
		}
	}

	slices.Sort(found)

	for _, f := range found {
		t.Error(f)
	}
}

// noteUnread adds to unread the elements the audited instance is given, true
// where neither it nor an instance of its node noted before reads its own.
func noteUnread(unread map[string]bool, name string, a stagingAudit) {
	for el, given := range a.elements {
		if !given {
			continue
		}

		k := fmt.Sprintf("%s: %s is given elements of %s and reads none", name, a.node.Fqid, el)
		was, seen := unread[k]
		unread[k] = (was || !seen) && !a.elementsRead[el]
	}
}

// overstaged are the reads of the audited instance that give it an outs item
// its resolution does not read, but of a node gated reads, or more
// instances of a node than its resolution reads, or, of a node gated
// reads, than one where it reads none: a disable-wrapped value whose gate
// holds it off at run time reads none of the one instance the driver gives
// it. Any other node it is given and reads none of is a read only the
// topology makes, as counting a merge's forks under a split aligned to
// them was (#614): the instance's _args hold none of it.
func overstaged(name string, a stagingAudit, gated map[string]bool) []string {
	var out []string

	for _, node := range slices.Sorted(maps.Keys(a.given)) {
		allowed := a.resolved[node]
		if gated[node] {
			allowed = max(1, allowed)
		}

		if a.given[node] > allowed {
			out = append(out, fmt.Sprintf("%s: %s at %s is given %d instances of %s and reads %d", name, a.node.Fqid, a.fork, a.given[node], node, a.resolved[node]))
		}
	}

	for _, it := range slices.Sorted(maps.Keys(a.items)) {
		if node, _, _ := strings.Cut(it, " "); !a.itemsRead[it] && !gated[node] {
			out = append(out, fmt.Sprintf("%s: %s at %s is given %s and does not read it", name, a.node.Fqid, a.fork, it))
		}
	}

	return out
}

// countGates are the nodes gating the collections whose counts are among
// the nodes given: an instance reads the gate only where it holds the
// collection off, and no stage posted its count.
func countGates(g *Graph, given map[string]int) map[string]bool {
	out := map[string]bool{}

	for node := range given {
		if root, ok := CountRoot(node); ok {
			for _, r := range g.countAt(g.roots[root], nil).reads {
				if r.gate {
					out[r.ref.Id] = true
				}
			}
		}
	}

	return out
}

// gatedValueReads are the nodes st's bindings read within a disable-wrapped
// value.
func gatedValueReads(g *Graph, st *syntax.CallGraphStage) map[string]bool {
	out := map[string]bool{}

	var walk func(e syntax.Exp)

	walk = func(e syntax.Exp) {
		switch x := e.(type) {
		case *syntax.DisabledExp:
			for _, r := range x.Value.FindRefs() {
				out[r.Id] = true
			}

			walk(x.Value)
		case *syntax.SplitExp:
			walk(x.Value)
		case *syntax.MergeExp:
			walk(x.Value)
		case *syntax.ArrayExp:
			for _, v := range x.Value {
				walk(v)
			}
		case *syntax.MapExp:
			for _, v := range x.Value {
				walk(v)
			}
		}
	}

	for _, e := range g.typedBindings(st) {
		walk(e.exp)
	}

	return out
}
