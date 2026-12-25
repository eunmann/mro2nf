package cg

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/martian-lang/martian/martian/syntax"
)

// A merge gathers the forks of a map call, whose indices mrp finds by
// resolving the collection the call splits. A task that did so would stage
// the collection, every file of it, to learn a number. Instead the post
// that writes a root's forks writes their indices too, a count record per
// fork of the root's outer roots, and a reader is given the counts of the
// forks it gathers (CountNode) in place of the collection. The gates mrp
// evaluates on the way it still reads: of a collection a gate disables no
// post writes a count, and its reader finds the forks none by the gate, as
// mrp does, or, holding neither a count nor a disabling gate, fails.

// countSuffix ends the name of a root's count records' dir, and of the
// node a read of them names; no fqid holds an @.
const countSuffix = "@count"

// CountNode is the node a Read of root's counts names, whose instances are
// the forks of root's outer roots (TopoRoot.Outer).
func CountNode(root string) string { return root + countSuffix }

// CountRoot is the root whose counts a read of node reads (CountNode), and
// false for a read of a stage's outs.
func CountRoot(node string) (string, bool) { return strings.CutSuffix(node, countSuffix) }

// countJSON is a count record: the indices of Root's forks under the fork
// Outer of its outer roots, an array's by their number and a map's by its
// keys.
type countJSON struct {
	Root  string     `json:"root"`
	Outer []partJSON `json:"outer"`
	N     int        `json:"n,omitempty"`
	Keys  []string   `json:"keys,omitempty"`
}

// countKey names the fork outer of root's outer roots among a task's
// staged counts.
func countKey(root string, outer Fork) string { return stagedKey(root, outer) }

// countedBy is the root whose counts serve the read r of the collection
// root's forks come from, and false where the collection itself is read: of
// a gate, or of a stage whose post does not write root's forks once per
// fork of its outer roots.
func (g *Graph) countedBy(root *syntax.CallGraphStage, r countRead) (*syntax.CallGraphStage, bool) {
	own, forked := g.roots[root.Fqid]
	st, staged := g.stages[r.ref.Id]

	if r.gate || !forked || !staged {
		return nil, false
	}

	if stages, _ := g.writers(own); !slices.Contains(stages, st.Fqid) {
		return nil, false
	}

	outer := fqids(g.outerRoots(own))

	return own, !slices.ContainsFunc(st.ForkRoots(), func(x *syntax.CallGraphStage) bool { return !slices.Contains(outer, x.Fqid) })
}

// addCountedRoots adds to the graph's roots each map call no stage is forked
// on whose forks a stage's binding gathers, a sub-pipeline whose outs none of
// its own stages fork, and one stage's post can count: its reader is given
// their count, not the collection. Of any other it reads the collection.
func (g *Graph) addCountedRoots() {
	for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
		st := g.stages[fqid]

		for _, b := range g.typedBindings(st) {
			eachMerge(b.exp, func(x *syntax.MergeExp) {
				root, ok := g.mergeCounted(x, st.ForkRoots())
				if !ok || g.roots[root.Fqid] != nil {
					return
				}

				if outer, ok := g.countable(root); ok {
					g.addRoot(root, outer)
				}
			})
		}
	}
}

// addIdleRoots adds to the graph's roots each map call around a stage that
// runs whose forks no stage is forked on: the invocation leaves what the
// stage reads of a fork the same at every one, such as the outs of an inner
// map call it prunes, so mrp runs the stage once. The project, wired for the
// witness, runs it at the call's first fork (PlanNode.Collapse), so the forks
// are written all the same.
func (g *Graph) addIdleRoots() {
	for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
		if alwaysOff(g.stages[fqid]) {
			continue
		}

		var around syntax.ForkRootList

		for p := g.stages[fqid].GetParent(); p != nil; p = p.GetParent() {
			if p.Split() != nil {
				around = append(around, &p.CallGraphStage)
			}
		}

		slices.Reverse(around)

		for i, root := range around {
			if g.roots[root.Fqid] != nil {
				continue
			}

			if outer, ok := g.enumerable(root, around[:i]); ok {
				g.addRoot(root, outer)
				g.idle[root.Fqid] = true
			}
		}
	}
}

// enumerable are the outer roots of root, a map call inside those of around
// that no stage is forked on, and whether PLAN or the post of one stage can
// enumerate its forks.
func (g *Graph) enumerable(root *syntax.CallGraphStage, around syntax.ForkRootList) (syntax.ForkRootList, bool) {
	sp := root.Split()
	if sp.Source.KnownLength() {
		return nil, true
	}

	if len(g.countSplit(sp).stages) > 0 {
		return g.countable(root)
	}

	deps := forkCalls(sp)
	delete(deps, root.Call())

	outer := slices.DeleteFunc(slices.Clone(around), func(o *syntax.CallGraphStage) bool {
		return !deps[o.Call()] || g.roots[o.Fqid] == nil
	})

	return outer, len(outer) == len(deps)
}

// addRoot adds root, a map call whose forks vary with outer, to the graph's.
func (g *Graph) addRoot(root *syntax.CallGraphStage, outer syntax.ForkRootList) {
	g.roots[root.Fqid], g.splitRoots[root.Split()], g.outer[root.Fqid] = root, root, outer

	if sp := root.Split(); !sp.Source.KnownLength() {
		g.counts[sp] = g.countSplit(sp)
	}
}

// alwaysOff reports whether the invocation disables st at every fork.
func alwaysOff(st *syntax.CallGraphStage) bool {
	return slices.ContainsFunc(st.Disabled(), func(d syntax.Exp) bool {
		b, ok := d.(*syntax.BoolExp)

		return ok && b.Value
	})
}

// countable are the outer roots of root, a map call no stage is forked on,
// and whether the post of one stage, forked on no other, can count its forks.
func (g *Graph) countable(root *syntax.CallGraphStage) (syntax.ForkRootList, bool) {
	sp := root.Split()
	if sp == nil || sp.Source.KnownLength() {
		return nil, false
	}

	c := g.countSplit(sp)
	if len(c.stages) != 1 || c.static || c.joint {
		return nil, false
	}

	deps := forkCalls(sp)
	delete(deps, root.Call())

	var outer syntax.ForkRootList

	for _, r := range g.stages[c.stages[0]].ForkRoots() {
		if deps[r.Call()] {
			outer = append(outer, r)
		} else {
			return nil, false
		}
	}

	return outer, len(outer) == len(deps)
}

// eachMerge calls fn with each merge in e.
func eachMerge(e syntax.Exp, fn func(*syntax.MergeExp)) {
	switch x := e.(type) {
	case *syntax.MergeExp:
		fn(x)
		eachMerge(x.Value, fn)
	case *syntax.SplitExp:
		eachMerge(x.Value, fn)
	case *syntax.DisabledExp:
		eachMerge(x.Disabled, fn)
		eachMerge(x.Value, fn)
	case *syntax.ArrayExp:
		for _, v := range x.Value {
			eachMerge(v, fn)
		}
	case *syntax.MapExp:
		for _, k := range slices.Sorted(maps.Keys(x.Value)) {
			eachMerge(x.Value[k], fn)
		}
	}
}

// indexCounted are the roots whose counts a stage node reads, or the driver,
// joining rows (rowForks).
func (g *Graph) indexCounted() map[string]bool {
	out := map[string]bool{}

	for root := range g.rowFed {
		out[root] = true
	}

	for _, st := range g.stages {
		items, _ := g.stageReads(st)
		for node := range items {
			if root, ok := CountRoot(node); ok {
				out[root] = true
			}
		}
	}

	return out
}

// count writes the count of root's forks at idx under the fork outer, where
// a node reads it: a value record, or, of a map with more keys than one
// holds, a dir. It is named as a fork of root would be, the ordinals names
// of the outer roots the producer does not fix and a last one, which names
// no fork.
func (w forkWriter) count(root *syntax.CallGraphStage, outer Fork, names []string, idx []syntax.CollectionIndex) error {
	if !w.r.g.counted()[root.Fqid] {
		return nil
	}

	rec := countJSON{Root: root.Fqid, Outer: outer.encode()}

	for _, ix := range idx {
		if ix.Mode() == syntax.ModeMapCall {
			rec.Keys = append(rec.Keys, ix.MapKey())
		} else {
			rec.N++
		}
	}

	name := strings.Join(append(slices.Clip(names), ordinal(0, 1)), ".")

	_, ok, err := small(rec)
	if err != nil {
		return err
	}

	if ok {
		return w.record(CountNode(root.Fqid)+"/"+name, valueJSON{Count: &rec})
	}

	if err := fileio.WriteJSON(filepath.Join(w.dir, CountNode(root.Fqid), name, countFile), rec); err != nil {
		return fmt.Errorf("write count: %w", err)
	}

	return nil
}

// addCountDir indexes the count record in dir.
func (s *stagedStore) addCountDir(dir string) error {
	var rec countJSON
	if err := fileio.ReadJSON(filepath.Join(dir, countFile), &rec); err != nil {
		return fmt.Errorf("count record: %w", err)
	}

	return s.addCount(rec, dir)
}

// addCount indexes rec, the count record name names.
func (s *stagedStore) addCount(rec countJSON, name string) error {
	outer, err := s.g.decodeFork(rec.Outer)
	if err != nil {
		return fmt.Errorf("count record %s: %w", name, err)
	}

	idx := make([]syntax.CollectionIndex, 0, rec.N+len(rec.Keys))
	for i := range rec.N {
		idx = append(idx, ArrayIndex(i))
	}

	for _, k := range rec.Keys {
		idx = append(idx, MapKey(k))
	}

	s.counts[countKey(rec.Root, outer)] = idx

	return nil
}

func (s *stagedStore) count(root *syntax.CallGraphStage, outer Fork) ([]syntax.CollectionIndex, bool) {
	idx, ok := s.counts[countKey(root.Fqid, outer)]

	return idx, ok
}

func (emptyStore) count(*syntax.CallGraphStage, Fork) ([]syntax.CollectionIndex, bool) {
	return nil, false
}
