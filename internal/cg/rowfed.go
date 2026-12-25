package cg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/martian-lang/martian/martian/syntax"
)

// A map call over rows zipped from two stages' outs, `map call B(a = split
// S.t, b = split U.t)`, forks as S's do, and one within it over U's row has
// U's elements at forks only S's outs name. U's post does not wait for S's,
// as mrp runs the two at once: it writes the forks of every row it holds, by
// the row's own index, and the driver gives each fork of B the row at its
// index (stage.nf ROWS), failing where U holds none, as mrp does.

var errOuterRow = errors.New("the row an outer map call chooses is under one its own forks do not fix")

// rowFeeder is the stage output root's forks come from the rows of, where
// other stages' outs fix which rows those are, and false for a root whose
// one feeder enumerates its outer forks itself, or which the driver cannot
// join by row: the output's stage is forked on a root root's forks do not
// vary with, an outer root another stage forks does not choose a row of it,
// or a gate decides whether it holds that does not disable its stage.
func (g *Graph) rowFeeder(root *syntax.CallGraphStage) (splitSource, bool) {
	c, outer := g.rootCount(root), g.outerRoots(root)
	if len(c.stages) != 1 || c.joint || c.static || g.otherOuter(c.stages[0], outer) == nil {
		return splitSource{}, false
	}

	src, ok := g.forkSource(root.Split())
	if !ok || src.ref.Id != c.stages[0] ||
		slices.ContainsFunc(src.gates, func(gate syntax.Exp) bool { return !g.allGatedBy(c.stages, gate, nil) }) {
		return splitSource{}, false
	}

	own, keys := fqids(g.stages[src.ref.Id].ForkRoots()), fqids(outer)
	if !subset(keys, own) || !inOrder(src.outer, outer, own) {
		return splitSource{}, false
	}

	for i, o := range outer {
		if slices.Contains(own, o.Fqid) || slices.Contains(src.outer, o.Call()) {
			continue
		}

		if slices.ContainsFunc(g.rootCountRefs(o), func(s string) bool { return s != src.ref.Id }) || !subset(keys[:i], fqids(g.outerRoots(o))) {
			return splitSource{}, false
		}
	}

	return src, true
}

// inOrder reports whether calls are those of roots of outer in its order,
// none of them in own.
func inOrder(calls []*syntax.CallStm, outer syntax.ForkRootList, own []string) bool {
	next := 0

	for _, call := range calls {
		i := slices.IndexFunc(outer, func(o *syntax.CallGraphStage) bool { return o.Call() == call })
		if i < next || slices.Contains(own, outer[i].Fqid) {
			return false
		}

		next = i + 1
	}

	return true
}

// indexRowFed is rowFeeder of each root it holds for.
func (g *Graph) indexRowFed() map[string]splitSource {
	out := map[string]splitSource{}

	for fqid, root := range g.roots {
		if src, ok := g.rowFeeder(root); ok {
			out[fqid] = src
		}
	}

	return out
}

// joinRows makes r, the row-fed root, one the driver joins by row: it
// enumerates every root a fork of root's outer roots is under, whose
// ordinals and not the rows' name that fork, and Rows are those whose index
// tokens name the row, as rowLevel names it.
func (g *Graph) joinRows(r TopoRoot, root *syntax.CallGraphStage, src splitSource) TopoRoot {
	own := fqids(g.stages[src.ref.Id].ForkRoots())

	r.Outer = g.allOuter(root)
	r.Rows = slices.DeleteFunc(fqids(g.outerRoots(root)), func(o string) bool { return slices.Contains(own, o) })

	return r
}

// allOuter are root's outer roots, each after its own.
func (g *Graph) allOuter(root *syntax.CallGraphStage) []string {
	var out []string

	for _, o := range g.outerRoots(root) {
		out = union(union(out, g.allOuter(o)), []string{o.Fqid})
	}

	return out
}

// rowForks writes the forks of a row-fed root, whose rows src's output
// holds, under fixed, the posting instance: of every row, whether or not a
// fork of the outer roots takes it, each with a count, which tells a row of
// no forks from one the output lacks, and a record that the output was
// posted at all, as a disabled stage's is not.
func (w forkWriter) rowForks(root *syntax.CallGraphStage, src splitSource, fixed counted) error {
	dir := filepath.Join(w.dir, root.Fqid)
	if err := os.MkdirAll(dir, fileio.DirPerm); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}

	if err := w.rowLevel(root, src, fixed, counted{}, w.r.g.outerRoots(root), nil); err != nil {
		return err
	}

	return w.record(CountNode(root.Fqid)+"/"+AbsentName, valueJSON{Count: &countJSON{Root: root.Fqid}})
}

// rowLevel enumerates root's outer parts as level does, but, of an outer
// root that chooses a row of src's output, the rows the output holds, whose
// number is not the root's fork count: the parts carry none. Every part the
// posting instance's fork does not fix names its forks by index, as another
// stage's outs may fix the ordinals.
func (w forkWriter) rowLevel(root *syntax.CallGraphStage, src splitSource, fixed, prefix counted, rest syntax.ForkRootList, names []string) error {
	if len(rest) == 0 {
		return w.elements(root, fixed.fork, prefix, names)
	}

	o := rest[0]

	if i, ok := fixed.fork.rootPos(o); ok {
		return w.rowLevel(root, src, fixed, prefix.with(Part{Root: o, Index: fixed.fork[i].Index}, fixed.lens[i]), rest[1:], names)
	}

	idx, n, err := w.outerRows(o, src, fixed.fork, prefix.fork)
	if err != nil {
		return fmt.Errorf("forks of %s: %w", root.Fqid, err)
	}

	for _, ix := range idx {
		if err := w.rowLevel(root, src, fixed, prefix.with(Part{Root: o, Index: ix}, n), rest[1:], append(slices.Clip(names), IndexToken(ix))); err != nil {
			return err
		}
	}

	return nil
}

// outerRows are the indices rowLevel enumerates of outer root o under
// prefix, and o's fork count, 0 where src's output does not fix it.
func (w forkWriter) outerRows(o *syntax.CallGraphStage, src splitSource, fixed, prefix Fork) ([]syntax.CollectionIndex, int, error) {
	at := slices.Index(src.outer, o.Call())
	if at < 0 {
		idx, err := w.r.sourceIndices(o, prefix)

		return idx, len(idx), err
	}

	over := make(Fork, at)

	for i, call := range src.outer[:at] {
		p, ok := prefix.part(call)
		if !ok {
			return nil, 0, fmt.Errorf("%w: %s", errOuterRow, o.Fqid)
		}

		over[i] = p
	}

	c, _, err := w.row(refAt{src.ref, append(slices.Clip(fixed), prefix...)}, over, o)

	return c.indices, 0, err
}
