package cg

import (
	"fmt"
	"maps"
	"slices"

	"github.com/martian-lang/martian/martian/syntax"
)

// Martian gives a map call and each that splits its outs, or the collection
// it splits, one source, for which it takes one of known length
// (syntax/resolve_stage.go unifyMapSources). A call that zips a map call's
// outs with an empty list so leaves that one no fork, whatever the stage it
// maps over returns. Within another map call mrp then fails as it starts
// (core/fork.go MakeForkIds); where the call binds the list before the outs,
// the source stays the stage's, and mrp runs each fork.

// emptied fails for a root such a call leaves no fork, whose outs something
// reads: it would read none, where the stage may return some.
func (g *Graph) emptied(root *syntax.CallGraphStage) error {
	if !g.hollow(root) || !readIn(root.Parent, syntax.KindCall, root.Call().Id) {
		return nil
	}

	return fmt.Errorf("%w: an empty list zipped with the outs of a map call gives %s no fork, though it maps over what a stage returns, and mrp fails on it; in the call that zips them, bind the list before the outs",
		ErrShapeUnsupported, root.Fqid)
}

// hollow reports whether the call graph fixes at none the forks of a map call
// within another, though nothing it splits is itself empty.
func (g *Graph) hollow(n syntax.CallGraphNode) bool {
	if !zeroLength(n.Split()) {
		return false
	}

	nested := len(n.ForkRoots()) > 1

	for _, b := range n.Call().Bindings.List {
		sp, ok := b.Exp.(*syntax.SplitExp)
		if !ok {
			continue
		}

		from, fromHollow := g.splitFrom(n.GetParent(), sp)
		if !fromHollow && !mayHold(from, 0) {
			return false
		}

		nested = nested || fromHollow
	}

	return nested
}

// zeroLength reports whether the call graph fixes sp's forks at none.
func zeroLength(sp *syntax.SplitExp) bool {
	return sp != nil && sp.Source.KnownLength() && knownForks(sp.Source) == 0
}

// splitFrom is the collection a call in p splits by sp, nil for one known to
// be empty, and whether it is of a hollow call's outs. It resolves the
// binding, as Martian resolves those of a call with no fork to null.
func (g *Graph) splitFrom(p *syntax.CallGraphPipeline, sp *syntax.SplitExp) (syntax.Exp, bool) {
	ref, ok := sp.Value.(*syntax.RefExp)
	if !ok {
		return sp.Value, false
	}

	from := p.ResolvedInputs()[ref.Id]

	if ref.Kind == syntax.KindCall {
		i := slices.IndexFunc(p.GetChildren(), func(n syntax.CallGraphNode) bool { return n.Call().Id == ref.Id })
		n := p.GetChildren()[i]

		if zeroLength(n.Split()) {
			return nil, g.hollow(n)
		}

		if n.Split() != nil {
			return ref, false
		}

		from = n.ResolvedOutputs()
	}

	e, err := from.Exp.BindingPath(ref.OutputId, nil, g.types)
	if err != nil {
		return ref, false
	}

	return e, false
}

// mayHold reports whether a stage decides if e, or where rows is over 0 an
// element that many levels into it, has elements.
func mayHold(e syntax.Exp, rows int) bool {
	inRow := func(v syntax.Exp) bool { return mayHold(v, rows-1) }

	switch x := e.(type) {
	case *syntax.RefExp:
		return true
	case *syntax.DisabledExp:
		return mayHold(x.Value, rows)
	case *syntax.SplitExp:
		return mayHold(x.Value, rows+1)
	case *syntax.MergeExp:
		return rows == 0 || inRow(x.Value)
	case *syntax.ArrayExp:
		return rows > 0 && slices.ContainsFunc(x.Value, inRow)
	case *syntax.MapExp:
		return rows > 0 && slices.ContainsFunc(slices.Collect(maps.Values(x.Value)), inRow)
	default:
		return false
	}
}

// readIn reports whether p returns the value of kind and id in it, or a stage
// with a fork in it reads that.
func readIn(p *syntax.CallGraphPipeline, kind syntax.ExpKind, id string) bool {
	reads := func(b *syntax.BindStm) bool {
		return slices.ContainsFunc(b.Exp.FindRefs(), func(r *syntax.RefExp) bool { return r.Kind == kind && r.Id == id })
	}

	if def, ok := p.Callable().(*syntax.Pipeline); ok && slices.ContainsFunc(def.Ret.Bindings.List, reads) {
		return true
	}

	return slices.ContainsFunc(p.GetChildren(), func(n syntax.CallGraphNode) bool {
		if zeroLength(n.Split()) {
			return false
		}

		return slices.ContainsFunc(n.Call().Bindings.List, func(b *syntax.BindStm) bool {
			sub, ok := n.(*syntax.CallGraphPipeline)

			return reads(b) && (!ok || readIn(sub, syntax.KindSelf, b.Id))
		})
	})
}
