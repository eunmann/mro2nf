package cg

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/eunmann/mro2nf/internal/mrcore"
	"github.com/martian-lang/martian/martian/syntax"
)

// A map call over what a sub-pipeline or a stage returns, which a stage's
// flag may disable, has a source Martian gives no kind, an array's or a map's
// (syntax/ref_expression.go RefExp.CallMode), so core cannot expand its forks
// (core/fork.go expandForkFromObj) once the collection is there. Where the flag
// is on, the call has none, and a stage reads what it gathers as null, but
// core gives the pipeline outs no value for it.

// kindless fails for a root over such a source that no run finishes with,
// whatever the flag is: it runs, and the pipeline outs hold what it gathers.
func (g *Graph) kindless(root *syntax.CallGraphStage) error {
	sp := root.Split()
	if sp == nil || sp.Source.CallMode() != syntax.ModeUnknownMapCall {
		return nil
	}

	src, ok := sp.Source.(*syntax.DisabledExp)
	if !ok {
		return nil
	}

	if _, ok := ungated(src).(*syntax.RefExp); !ok {
		return nil
	}

	if outs := g.root.ResolvedOutputs(); outs != nil && gathers(outs.Exp, root, nil) {
		return kindlessForks(root)
	}

	return nil
}

// gathers reports whether e, below gates, holds what root gathers at some
// fork of the map calls around it, whatever the stages' outs are.
func gathers(e syntax.Exp, root *syntax.CallGraphStage, gates []syntax.Exp) bool {
	in := func(v syntax.Exp) bool { return gathers(v, root, gates) }

	switch x := e.(type) {
	case *syntax.MergeExp:
		if x.Call.Fqid == root.Fqid {
			return enabledSomewhere(gates)
		}

		return knownForks(x.MergeOver) > 0 && in(x.Value)
	case *syntax.DisabledExp:
		return gathers(x.Value, root, append(slices.Clone(gates), x.Disabled))
	case *syntax.ArrayExp:
		return slices.ContainsFunc(x.Value, in)
	case *syntax.MapExp:
		return slices.ContainsFunc(slices.Collect(maps.Values(x.Value)), in)
	default:
		return false
	}
}

// enabledSomewhere reports whether the launch values enable what all of gates
// are about at some fork: each does at one, and at most one of them does not
// at every fork, as two that do not may each disable where the other enables.
func enabledSomewhere(gates []syntax.Exp) bool {
	varying := map[string]bool{}

	for _, gate := range gates {
		_, off, forks := launchFlag(gate)
		if off == 0 {
			return false
		}

		if off < forks {
			varying[gate.GoString()] = true
		}
	}

	return len(varying) <= 1
}

// unexpanded is err, what expanding root's forks under outer failed with. For
// a source of no kind it is nil where the launch values disable root at every
// fork under outer, whose forks mrp never expands, and else names root.
func (r *resolver) unexpanded(root *syntax.CallGraphStage, outer Fork, err error) error {
	if !errors.Is(err, mrcore.ErrForkMode) && !errors.Is(err, mrcore.ErrPanic) ||
		root.Split().Source.CallMode() != syntax.ModeUnknownMapCall {
		return err
	}

	for _, d := range root.Disabled() {
		at, err := d.BindingPath("", outer.indexMap(), r.g.types)
		if err != nil {
			return fmt.Errorf("specialize the gate of %s at fork %s: %w", root.Fqid, outer, err)
		}

		if on, _, forks := launchFlag(at); on == forks {
			return nil
		}
	}

	return kindlessForks(root)
}

func kindlessForks(root *syntax.CallGraphStage) error {
	return fmt.Errorf("%w: %s maps over what a call returns that a stage's output can disable, and Martian cannot expand its forks once that ran; "+
		"call both in one sub-pipeline and disable that, or pass the collection through a stage and map over what that returns",
		ErrShapeUnsupported, root.Fqid)
}

// launchFlag counts the forks of gate, a disable binding: those the launch
// values disable, those they enable, and all, a stage's outs deciding the
// rest.
func launchFlag(gate syntax.Exp) (int, int, int) {
	var on, off, forks int

	literalLeaves(gate, 0, func(e syntax.Exp, _ int) syntax.Exp {
		forks++

		if b, ok := e.(*syntax.BoolExp); ok && b.Value {
			on++
		} else if ok {
			off++
		}

		return e
	})

	return on, off, forks
}
