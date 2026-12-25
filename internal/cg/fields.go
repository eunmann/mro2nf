package cg

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

// fieldWriter writes the outs items of the posted instance in: their value
// records, the references of their bundles, and staged, what the task
// staged and the leaves of the bundles written so far, which a later one
// names by reference.
type fieldWriter struct {
	g      *Graph
	in     Instance
	spec   PostSpec
	staged shim.Staged
	values []string
	refs   []string
}

// writeFields writes the outs items of the posted instance a reader reads
// (postedItems): one that names no file and is small (valueRecord) as a
// record in the spec's Values file, which the driver carries as a value, and
// any other as a stamped bundle under the spec's Fields dir, <item>/,
// holding that item's value and only its files, but those it names by
// reference, whose records the spec's FieldRefs file receives: of the files
// two items share, the later names the earlier's. It returns what the task
// staged and the leaves of the bundles it wrote.
func (g *Graph) writeFields(s *stagedStore, spec PostSpec) (shim.Staged, error) {
	st, err := g.Stage(spec.Instance.Node)
	if err != nil {
		return shim.Staged{}, err
	}

	outs, err := s.outs(st, spec.Instance.Fork, "", nil)
	if err != nil {
		return shim.Staged{}, err
	}

	w := &fieldWriter{g: g, in: spec.Instance, spec: spec, staged: spec.Staged}
	decoded := map[string]any{}

	for _, it := range g.postedItems(st) {
		id := it.view.Param.Id

		if raw, ok := outs[id]; ok && decoded[id] == nil {
			if decoded[id], err = types.DecodeJSON(raw); err != nil {
				return shim.Staged{}, fmt.Errorf("decode %s output %s: %w", st.Fqid, id, err)
			}
		}

		if err := w.write(it, decoded[id]); err != nil {
			return shim.Staged{}, fmt.Errorf("write %s of %s: %w", it.name, st.Fqid, err)
		}
	}

	if err := fileio.Write(spec.FieldRefs, []byte(shim.JoinRefs(w.refs))); err != nil {
		return shim.Staged{}, fmt.Errorf("post fields: %w", err)
	}

	if err := fileio.Write(spec.Values, []byte(strings.Join(w.values, " "))); err != nil {
		return shim.Staged{}, fmt.Errorf("post fields: %w", err)
	}

	return w.staged, nil
}

// write writes the item it of v, the whole value of its output.
func (w *fieldWriter) write(it outsItem, v any) error {
	v, err := w.g.Table().Prune(v, it.view)
	if err != nil {
		return fmt.Errorf("prune: %w", err)
	}

	rec, isValue, err := w.g.valueRecord(w.in, it, v)
	if err != nil {
		return err
	}

	if isValue {
		w.values = append(w.values, rec)

		return nil
	}

	dir := filepath.Join(w.spec.Fields, it.name)

	if err := stampPosted(dir, w.in, it.name); err != nil {
		return err
	}

	opts, p := w.spec.Opts, it.view.Param
	opts.ReadAs = it.readAs()

	named, err := shim.WriteItem(dir, map[string]any{p.Id: v}, []*syntax.StructMember{p}, w.g.Table(), opts, w.staged)
	if err != nil {
		return fmt.Errorf("write bundle: %w", err)
	}

	w.refs = append(w.refs, shim.RefRecords(dir, named)...)

	if w.staged, err = w.staged.Own(dir); err != nil {
		return fmt.Errorf("index bundle: %w", err)
	}

	return nil
}

// writeGates writes to path the instances the posted instance disables, as
// GateTokens: each node with a disable binding that reads this stage, at
// every fork the binding resolves true (core/stage.go:883 Fork.disabled).
// The binding resolves at this instance's fork extended by the node's fork
// at the same index of each root aligned with one of this stage's, and by a
// fork of each other root it is forked on (gateOf), which this stage feeds
// or the entry fixes, so this post enumerates them. A binding that does not
// resolve is left to the stage it reads there, or, where no stage resolves
// it, to the node's own task, which fails on it as mrp fails the fork.
func (g *Graph) writeGates(in Instance, s store, path string) error {
	r := &resolver{g: g, st: s}

	up, err := g.Stage(in.Node)
	if err != nil {
		return err
	}

	var off []string

	for st, d := range g.gatedBy(in.Node) {
		tokens, err := g.gateTokens(r, st, d, up, in.Fork)
		if err != nil {
			return err
		}

		off = append(off, tokens...)
	}

	if err := fileio.Write(path, []byte(strings.Join(off, " "))); err != nil {
		return fmt.Errorf("post gates: %w", err)
	}

	return nil
}

// gateTokens are the GateTokens of the forks at which d, a disable binding
// of st reading up, holds under the posting instance's fork.
func (g *Graph) gateTokens(r *resolver, st *syntax.CallGraphStage, d syntax.Exp, up *syntax.CallGraphStage, fork Fork) ([]string, error) {
	gate, err := g.gateOf(st, d, up)
	if err != nil {
		return nil, err
	}

	type at struct {
		fork Fork
		ords []string
	}

	first := at{fork: fork}

	for _, p := range fork {
		if x := slices.IndexFunc(st.ForkRoots(), func(r *syntax.CallGraphStage) bool { return r.Fqid == gate.Align[p.Root.Fqid] }); x >= 0 {
			first.fork = first.fork.with(Part{Root: st.ForkRoots()[x], Index: p.Index})
		}
	}

	cur := []at{first}

	for _, root := range gate.extra {
		var next []at

		for _, a := range cur {
			outer, _ := a.fork.restrict(g.outerRoots(root))

			// d reads another stage where another fixes the forks (gateOf).
			if fixed := g.countAt(root, outer.indexMap()).stages; len(fixed) > 0 && !slices.Contains(fixed, up.Fqid) {
				continue
			}

			idx, err := r.sourceIndices(root, outer)
			if err != nil {
				return nil, fmt.Errorf("gate forks of %s on %s: %w", st.Fqid, root.Fqid, err)
			}

			for i, ix := range idx {
				next = append(next, at{fork: a.fork.with(Part{Root: root, Index: ix}), ords: append(slices.Clip(a.ords), strconv.Itoa(i))})
			}
		}

		cur = next
	}

	var out []string

	for _, a := range cur {
		if on, err := r.disables(d, a.fork); err == nil && on {
			out = append(out, GateToken(st.Fqid, gate.Gate, strings.Join(a.ords, ".")))
		}
	}

	return out, nil
}
