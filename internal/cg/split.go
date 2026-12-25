package cg

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/eunmann/mro2nf/internal/mrcore"
	"github.com/martian-lang/martian/martian/syntax"
)

// stagedElement serves a split from an element a stage's post wrote (Post),
// so an instance never reads the whole collection: the root's fork element
// when the split reads the root's own source, else the partner element of
// the output it reads (partner); of a split of a row, the element of the
// row at fork. It filters the element to t as Path filters each element of
// the collection to t's array or map (syntax ArrayType.FilterJson and
// TypedMapType.FilterJson filter element-wise).
func (r *resolver) stagedElement(e *syntax.SplitExp, t syntax.Type, fork Fork, p Part) (json.Marshaler, bool, error) {
	if ref, gate, ok := partnerSource(e); ok {
		if v, ok, err := r.literalElement(ref, gate, t, fork, p); err != nil || ok {
			return v, ok, err
		}
	}

	src, ok := splitSourceOf(e.Value)
	if !ok {
		return nil, false, nil
	}

	if r.g.ownSource(p.Root, src) {
		return r.ownElement(src, t, fork, p)
	}

	return r.partnerElement(src, t, fork, p)
}

// literalElement serves a split of the literal of collections p's root's
// forks come from (literalRefs) at the element fork names, ref read through
// gate, when set, from the root's fork element: where the gate disables
// ref's stage, the split resolves as the gated value.
func (r *resolver) literalElement(ref, gate *syntax.RefExp, t syntax.Type, fork Fork, p Part) (json.Marshaler, bool, error) {
	if !slices.ContainsFunc(r.g.literalRefs(p.Root), func(x *syntax.RefExp) bool { return x.Id == ref.Id && x.OutputId == ref.OutputId }) {
		return nil, false, nil
	}

	if gate != nil {
		if off, err := r.disables(gate, fork); err != nil || off {
			return nil, false, err
		}
	}

	return r.ownElement(splitSource{ref: ref}, t, fork, p)
}

// ownElement serves a split of src from the fork element of p's root,
// where src is the root's own source at fork.
func (r *resolver) ownElement(src splitSource, t syntax.Type, fork Fork, p Part) (json.Marshaler, bool, error) {
	outer, ok := fork.restrict(r.g.outerRoots(p.Root))
	if !ok {
		return nil, false, nil
	}

	own, ok, err := r.ownSource(p.Root, outer)
	if err != nil || !ok || !own.same(src) || !sameRef(src.ref, own.ref) {
		return nil, false, err
	}

	raw, ok, err := r.st.element(p.Root, outer.with(p))
	if err != nil || !ok {
		return nil, ok, err
	}

	return r.filterElement(raw, t, p)
}

// partnerElement serves a split of src from its partner element at fork,
// p's root its own, read through src's gates: where one disables the
// output's stage, the element is null, as mrp reads one of a value a gate
// disables.
func (r *resolver) partnerElement(src splitSource, t syntax.Type, fork Fork, p Part) (json.Marshaler, bool, error) {
	for _, gate := range src.gates {
		if off, err := r.disables(gate, fork); err != nil || off {
			return nil, off, err
		}
	}

	path := make([]syntax.CollectionIndex, 0, len(src.outer)+1)

	for _, call := range src.outer {
		o, ok := fork.part(call)
		if !ok {
			return nil, false, nil
		}

		path = append(path, o.Index)
	}

	raw, ok, err := r.st.partner(p.Root, src.ref, append(path, p.Index))
	if err != nil || !ok || raw == nil {
		return nil, ok, err
	}

	return r.filterElement(raw, t, p)
}

// filterElement filters a staged element of p's root to t.
func (r *resolver) filterElement(raw json.RawMessage, t syntax.Type, p Part) (json.Marshaler, bool, error) {
	v, fatal, err := t.FilterJson(raw, r.g.types)
	if err != nil && fatal {
		return nil, false, fmt.Errorf("filter fork element of %s to %s: %w", p.Root.Fqid, t, err)
	}

	return v, true, nil
}

func sameRef(a, b *syntax.RefExp) bool {
	if a.Id != b.Id || a.OutputId != b.OutputId || len(a.Forks) != len(b.Forks) {
		return false
	}

	for c, ai := range a.Forks {
		bi, ok := b.Forks[c]
		if !ok || !sameIndex(ai, bi) {
			return false
		}
	}

	return true
}

// sameIndex reports whether two references' indices of one call are the
// same: both absent, both concrete and equal, or both left to the fork the
// reference resolves at, over the same source, whose index Martian has not
// resolved and which has no concrete value to read.
func sameIndex(a, b syntax.CollectionIndex) bool {
	switch {
	case a == nil || b == nil:
		return a == nil && b == nil
	case a.IndexSource() != nil || b.IndexSource() != nil:
		return a.IndexSource() == b.IndexSource()
	default:
		return indexEqual(a, b)
	}
}

// indexed is a resolved collection decoded once, so that taking the element
// of each of its N forks costs O(1), not a decode of the whole: a post or a
// gate enumerating every fork would otherwise be O(N²).
type indexed struct {
	mode syntax.CallMode
	null bool
	arr  []json.RawMessage
	m    map[string]json.RawMessage
	// indices are the collection's fork indices in mrp's order.
	indices []syntax.CollectionIndex
}

// indexedOf decodes v as the collection a split of mode forks over: an
// array, or a map for a map call. Its indices are those core ranges a fork
// over it by (mrcore.ForkRange), which fails on one of another mode.
func indexedOf(v json.Marshaler, mode syntax.CallMode) (indexed, error) {
	raw, err := marshal(v)
	if err != nil {
		return indexed{}, err
	}

	c := indexed{mode: mode, null: isNull(raw)}

	switch {
	case c.null:
	case mode == syntax.ModeMapCall:
		if err := json.Unmarshal(raw, &c.m); err != nil {
			return indexed{}, fmt.Errorf("decode map collection: %w", err)
		}
	case mode == syntax.ModeArrayCall:
		if err := json.Unmarshal(raw, &c.arr); err != nil {
			return indexed{}, fmt.Errorf("decode array collection: %w", err)
		}
	}

	var obj json.Marshaler
	if v != nil {
		obj = raw
	}

	if c.indices, err = mrcore.ForkRange(mode, obj); err != nil {
		return indexed{}, fmt.Errorf("fork range: %w", err)
	}

	for i, ix := range c.indices {
		c.indices[i] = concrete(ix)
	}

	return c, nil
}

// at is the element at ix (core/resolve.go getElement, getArrayElement,
// getMapElement): null in a null collection, and null with errNoElement past
// an array's end or for a key a map lacks.
func (c indexed) at(ix syntax.CollectionIndex) (json.Marshaler, error) {
	switch {
	case c.null:
		return nil, nil
	case ix.Mode() != c.mode:
		return nil, fmt.Errorf("%w: %s index into a %s collection", errShape, ix.Mode().String(), c.mode.String())
	case c.mode == syntax.ModeMapCall:
		el, ok := c.m[ix.MapKey()]
		if !ok {
			return nil, fmt.Errorf("%w: map key %q not found", errNoElement, ix.MapKey())
		}

		return el, nil
	case ix.ArrayIndex() < 0 || ix.ArrayIndex() >= len(c.arr):
		return nil, fmt.Errorf("%w: array index %d >= %d", errNoElement, ix.ArrayIndex(), len(c.arr))
	default:
		return c.arr[ix.ArrayIndex()], nil
	}
}

// sourceIndices are root's fork indices under outer as Martian core
// expands them, from what the task that writes them staged, the gates over
// root and its outer roots (rootCount.over) open; ErrNotStaged where that
// does not hold the source the count reads.
func (r *resolver) sourceIndices(root *syntax.CallGraphStage, outer Fork) ([]syntax.CollectionIndex, error) {
	outers := r.g.outerRoots(root)

	r.open = slices.Clone(r.g.rootCount(root).over)
	for _, o := range outers {
		r.open = append(r.open, r.g.rootCount(o).over...)
	}

	defer func() { r.open = nil }()

	idx, err := r.core().Indices(root, outers, coreFork(outer))
	if errors.Is(err, mrcore.ErrUnresolved) {
		return nil, fmt.Errorf("indices of %s: %w: %w", root.Fqid, ErrNotStaged, err)
	}

	if err != nil {
		return nil, r.unexpanded(root, outer, fmt.Errorf("indices of %s: %w", root.Fqid, err))
	}

	for i, ix := range idx {
		idx[i] = concrete(ix)
	}

	return idx, nil
}

// ownSource is the output, or the row of one, root's split source reads
// under outer, as the post of its producer there reads it: the specialized
// source, unwrapped of the gates that disable the producer too, when that
// is a reference to a producer's outs or splits of one; false for any other
// source, whose elements no one stage's outs hold.
func (r *resolver) ownSource(root *syntax.CallGraphStage, outer Fork) (splitSource, bool, error) {
	prods := r.g.rootCountRefs(root)
	if len(prods) == 0 || !r.g.splitsForkSource(root.Split()) {
		return splitSource{}, false, nil
	}

	s, err := r.sourceExp(root, outer)
	if err != nil {
		return splitSource{}, false, err
	}

	v := s.Value
	for d, ok := v.(*syntax.DisabledExp); ok && r.g.allGatedBy(refIDs(d.Value), d.Disabled, outer); d, ok = v.(*syntax.DisabledExp) {
		v = d.Value
	}

	src, ok := splitSourceOf(v)

	return src, ok && len(src.gates) == 0 && slices.Contains(prods, src.ref.Id), nil
}

// sourceExp specializes root's split for outer, as core Fork.expandForkPart
// does before it expands a fork from the split's source (core/fork.go:1392).
// A split the specialization removes has a null source.
func (r *resolver) sourceExp(root *syntax.CallGraphStage, outer Fork) (*syntax.SplitExp, error) {
	sp := root.Split()

	exp, err := sp.BindingPath("", outer.indexMap(), r.g.types)
	if err != nil {
		return nil, fmt.Errorf("specialize source of %s: %w", root.Fqid, err)
	}

	s, ok := exp.(*syntax.SplitExp)
	if !ok {
		return &syntax.SplitExp{Value: &syntax.NullExp{}, Type: sp.Type, Call: sp.Call, Source: sp.Source}, nil
	}

	return s, nil
}
