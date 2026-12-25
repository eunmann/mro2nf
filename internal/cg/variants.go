package cg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/martian-lang/martian/martian/core"
	"github.com/martian-lang/martian/martian/syntax"
)

// lessening is one way an entry value holds less than the witness's, which
// can leave a node reading constants alone, and so forked on fewer roots:
// the input id's witness value with one of its false flags true (raises),
// with all but its flags null, with its elements null, or null, the last two
// of which leave no flag to raise (drops).
type lessening struct {
	id     string
	apply  func(any) any
	raises bool
	drops  bool
}

// lessenings are the lessenings of the witness invocation values, those of
// an input in the order that each holds less than the ones before it.
func (s Source) lessenings(values map[string]any) []lessening {
	var out []lessening

	for _, id := range slices.Sorted(maps.Keys(values)) {
		if slices.Contains(s.Invocation.SplitArgs, id) {
			continue
		}

		flags := falseFlags(values[id])
		for _, at := range flags {
			out = append(out, lessening{id: id, apply: func(v any) any { return withFlag(v, at) }, raises: true})
		}

		switch values[id].(type) {
		case []any, map[string]any:
			if len(flags) > 0 {
				out = append(out, lessening{id: id, apply: flagsAlone})
			}

			out = append(out, lessening{id: id, apply: withNullElements, drops: true})
		}

		out = append(out, lessening{id: id, apply: func(any) any { return nil }, drops: true})
	}

	return out
}

// decodeArgs is args decoded, numbers as written.
func decodeArgs(args core.LazyArgumentMap) (map[string]any, error) {
	out := make(map[string]any, len(args))

	for id, raw := range args {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()

		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("decode the witness value of %s: %w", id, err)
		}

		out[id] = v
	}

	return out, nil
}

// variant is an invocation of the witness's call with some lessenings
// applied: its topology, and the disable bindings of each stage node that
// runs at some fork (gates).
type variant struct {
	topo  Topology
	gates map[string]string
}

// variant is the invocation values with each of less applied, but those that
// drop a flag another raises, and false where mrp refuses it or the project
// cannot run it.
func (s Source) variant(values map[string]any, less []lessening, mroPaths []string) (variant, bool) {
	values = maps.Clone(values)

	for _, l := range less {
		if !l.drops || !slices.ContainsFunc(less, func(o lessening) bool { return o.raises && o.id == l.id }) {
			values[l.id] = l.apply(values[l.id])
		}
	}

	args := make(core.LazyArgumentMap, len(values))

	for id, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			return variant{}, false
		}

		args[id] = raw
	}

	g, err := s.compileArgs(args, mroPaths)
	if err != nil {
		return variant{}, false
	}

	return variantOf(g)
}

// gateText is the gates that disable st as text, by the outputs they read
// whatever the forks of those.
func (g *Graph) gateText(st *syntax.CallGraphStage) string {
	var b strings.Builder

	for _, d := range g.disables(st) {
		b.WriteString(d.GoString() + "\n")
	}

	return b.String()
}

func variantOf(g *Graph) (variant, bool) {
	topo, err := g.wiring()
	if err != nil {
		return variant{}, false
	}

	v := variant{topo: topo, gates: map[string]string{}}

	sh := shapeOf(topo)
	for _, n := range topo.Nodes {
		if !sh.runsNowhere(n) {
			v.gates[n.Fqid] = g.gateText(g.stages[n.Fqid])
		}
	}

	return v, true
}

// addVariants adds to t, the topology of the witness g of the invocation
// args, what each variant of it holds that it lacks (Topology.withVariant):
// args with one lessening, which can make a gate fix whether a collection is
// null (rt_gate_split) or disable a stage and leave a node reading only it
// forked on fewer roots (witness_flag_disables); args with every lessening
// that leaves some node's gates alone (narrowed); and the witness with
// nested collections of one length, which Martian expands at their
// compile-time forks: a merge's (merge_unforked_pipeline), or a root's,
// which the entry then fixes (witness_known_inner).
func (s Source) addVariants(t *Topology, g *Graph, args core.LazyArgumentMap, mroPaths []string) error {
	if _, u, err := s.witnessArgs(mroPaths, witnessLike{uniform: true}); err == nil {
		if v, ok := variantOf(u); ok {
			*t = t.withVariant(v.topo)
		}
	}

	values, err := decodeArgs(args)
	if err != nil {
		return err
	}

	var (
		less   []lessening
		single []variant
	)

	for _, l := range s.lessenings(values) {
		if v, ok := s.variant(values, []lessening{l}, mroPaths); ok {
			less, single = append(less, l), append(single, v)
			*t = t.withVariant(v.topo)
		}
	}

	witness, _ := variantOf(g)
	for _, set := range narrowed(*t, witness, single) {
		if v, ok := s.widest(values, less, set, mroPaths); ok {
			*t = t.withVariant(v.topo)
		}
	}

	byID := make(map[string]TopoNode, len(t.Nodes))
	for _, n := range t.Nodes {
		byID[n.Fqid] = n
	}

	t.Nodes = dependencyOrder(byID, t.Roots)

	return nil
}

// rowFlagged is the witness whose flags differ element to element and its
// topology, where that forks a node on more roots than t, the topology of the
// one whose flags are all false, and covers t: a call that takes nothing of
// its fork but a flag runs once where the flags agree, and at each fork where
// they do not.
func (s Source) rowFlagged(t Topology, mroPaths []string) (*Graph, Topology, bool) {
	args, g, err := s.witnessArgs(mroPaths, witnessLike{rowFlags: true})
	if err != nil {
		return nil, Topology{}, false
	}

	rt, err := g.wiring()
	if err != nil {
		return nil, Topology{}, false
	}

	roots := map[string]int{}
	for _, n := range t.Nodes {
		roots[n.Fqid] = len(n.Roots)
	}

	if !slices.ContainsFunc(rt.Nodes, func(n TopoNode) bool { return len(n.Roots) > roots[n.Fqid] }) {
		return nil, Topology{}, false
	}

	rt = rt.withVariant(t)
	if rt.Covers(t) != nil || s.addVariants(&rt, g, args, mroPaths) != nil {
		return nil, Topology{}, false
	}

	return g, rt, true
}

// narrowed are the sets of lessenings, by their indices in single, that
// fork the nodes of t on the fewest roots. A node's inputs turn constant one
// by one, each under lessenings of its own, and the more hold the fewer
// roots are left, so of the 2^n invocations n lessenings give, the one that
// decides whether a node collapses holds every one but those that touch
// the node's own gates or stop it running. A node needs that one set, and
// nodes with the same gates share it. A set of one is a variant of its own
// already, and a node on no root, or known to collapse, needs none.
func narrowed(t Topology, witness variant, single []variant) [][]int {
	var out [][]int

	for _, n := range t.Nodes {
		if len(n.Roots) == 0 || n.Collapsible {
			continue
		}

		var set []int

		for i, v := range single {
			if gates, runs := v.gates[n.Fqid]; runs && gates == witness.gates[n.Fqid] {
				set = append(set, i)
			}
		}

		if len(set) > 1 && !slices.ContainsFunc(out, func(o []int) bool { return slices.Equal(o, set) }) {
			out = append(out, set)
		}
	}

	return out
}

// widest is the variant of values with every lessening of set applied, or,
// where mrp refuses that invocation, with each it still accepts beside the
// ones before it.
func (s Source) widest(values map[string]any, less []lessening, set []int, mroPaths []string) (variant, bool) {
	all := make([]lessening, len(set))
	for i, x := range set {
		all[i] = less[x]
	}

	if v, ok := s.variant(values, all, mroPaths); ok {
		return v, true
	}

	var (
		kept []lessening
		best variant
	)

	for _, l := range all {
		if v, ok := s.variant(values, append(slices.Clip(kept), l), mroPaths); ok {
			kept, best = append(kept, l), v
		}
	}

	return best, len(kept) > 1
}

// falseFlags are the paths of the false flags of v, a decoded JSON value:
// the member of each object on the way to them, through every element of an
// array.
func falseFlags(v any) [][]string {
	switch x := v.(type) {
	case bool:
		if !x {
			return [][]string{nil}
		}
	case []any:
		var out [][]string

		for _, e := range x {
			for _, p := range falseFlags(e) {
				if !slices.ContainsFunc(out, func(o []string) bool { return slices.Equal(o, p) }) {
					out = append(out, p)
				}
			}
		}

		return out
	case map[string]any:
		var out [][]string

		for _, k := range slices.Sorted(maps.Keys(x)) {
			for _, p := range falseFlags(x[k]) {
				out = append(out, append([]string{k}, p...))
			}
		}

		return out
	}

	return nil
}

// withFlag is v with the flags at the path at (falseFlags) true.
func withFlag(v any, at []string) any {
	switch x := v.(type) {
	case bool:
		return x || len(at) == 0
	case []any:
		return eachElement(x, func(e any) any { return withFlag(e, at) })
	case map[string]any:
		if len(at) == 0 {
			return x
		}

		out := maps.Clone(x)
		if e, ok := x[at[0]]; ok {
			out[at[0]] = withFlag(e, at[1:])
		}

		return out
	default:
		return v
	}
}

// flagsAlone is v with every value null but its flags and the arrays and
// objects that hold one.
func flagsAlone(v any) any {
	switch x := v.(type) {
	case bool:
		return x
	case []any, map[string]any:
		if !holdsFlag(x) {
			return nil
		}

		return eachElement(x, flagsAlone)
	default:
		return nil
	}
}

// withNullElements is v, an array or an object, with every element or
// member null.
func withNullElements(v any) any { return eachElement(v, func(any) any { return nil }) }

// holdsFlag reports whether v is a flag or holds one.
func holdsFlag(v any) bool {
	switch x := v.(type) {
	case bool:
		return true
	case []any:
		return slices.ContainsFunc(x, holdsFlag)
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(x)), holdsFlag)
	default:
		return false
	}
}

// eachElement is v, an array or an object, with f applied to each element or
// member.
func eachElement(v any, f func(any) any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = f(e)
		}

		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = f(e)
		}

		return out
	default:
		return v
	}
}
