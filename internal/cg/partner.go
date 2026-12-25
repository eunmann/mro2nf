package cg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/martian-lang/martian/martian/syntax"
)

// AbsentName names, among a partner's element dirs, the record of the
// indices it has no element at; no index token (IndexToken) is one.
const AbsentName = "none"

var errPartnerSources = errors.New("splits of one output over one root disagree")

// partner is a split over a fork root of a stage output other than the one
// the root's forks come from: a map call zipping several outputs, of one
// stage or of several, or a disable binding splitting one. The stage's post
// writes the output's elements one per index, and an instance gets only
// the one at its own index (zip_runtime). A stage a runtime gate
// disables is read through the gate, `split Q.o unless G.f`: an instance
// reads the gate, and the element only where the gate holds Q enabled
// (#494).
//
// Where the split is of a row of a nested output, one map call's rows split
// again within another, outer are the calls that chose the row, the
// outermost collection's first: the elements are those of every row, and an
// instance gets only the one at its own index of each.
type partner struct {
	root  *syntax.CallGraphStage
	outer syntax.ForkRootList
	split *syntax.SplitExp
	ref   *syntax.RefExp
	// reads are the members nodes take of the elements, and nodes the elements
	// each of those nodes reads (indexPartners).
	reads []elementRead
	nodes map[string]Elements
}

// zipsOf calls visit with each partner st's bindings split, and the splits
// enclosing it: none for a split of a stage output, and for an element of a
// literal a map call around st forks, the forks it is at.
func (g *Graph) zipsOf(st *syntax.CallGraphStage, visit func(p partner, ctx []splitCtx)) {
	w := bindingWalk{g: g, reader: g.readerSplitsOf(st), visit: func(readRef, []splitCtx) {}, zip: visit}

	for _, e := range g.typedBindings(st) {
		w.exp(e, nil)
		g.elementSplits(st, e.exp, func(sp *syntax.SplitExp) {
			if p, ok := g.partnerOf(st, sp); ok {
				visit(p, nil)
			}
		})
	}
}

// elementSplits calls visit on every split in e, a binding of st, but those
// within a split a staged element serves: the element is taken from the
// output, so what those would read of it st does not.
func (g *Graph) elementSplits(st *syntax.CallGraphStage, e syntax.Exp, visit func(*syntax.SplitExp)) {
	walkSplits(e, func(sp *syntax.SplitExp) bool {
		visit(sp)

		return !g.servedSplit(st, sp) && !g.servedLiteral(st, sp)
	})
}

// servedSplit reports whether a staged element serves sp, a split in a
// binding of st: a partner element, or the fork element of st's root on
// sp's call.
func (g *Graph) servedSplit(st *syntax.CallGraphStage, sp *syntax.SplitExp) bool {
	if _, ok := g.partnerOf(st, sp); ok {
		return true
	}

	src, ok := splitSourceOf(sp.Value)
	r := rootOn(st, sp.Call)

	return ok && r != nil && g.ownSource(r, src)
}

// servedLiteral reports whether staged elements serve sp, a split of the
// rows of a literal's collections, at every element of the literal that
// reads a stage: each is a partner of the row (bindingWalk.nested).
func (g *Graph) servedLiteral(st *syntax.CallGraphStage, sp *syntax.SplitExp) bool {
	rows := false

	var served func(v syntax.Exp, outers []*syntax.SplitExp) bool

	each := func(v syntax.Exp, outers []*syntax.SplitExp) bool {
		return served(v, outers[:len(outers)-1])
	}

	served = func(v syntax.Exp, outers []*syntax.SplitExp) bool {
		switch x := v.(type) {
		case *syntax.SplitExp:
			return served(x.Value, append(slices.Clip(outers), x))
		case *syntax.ArrayExp:
			if len(outers) > 0 {
				return !slices.ContainsFunc(x.Value, func(e syntax.Exp) bool { return !each(e, outers) })
			}
		case *syntax.MapExp:
			if len(outers) > 0 {
				return !slices.ContainsFunc(slices.Collect(maps.Values(x.Value)), func(e syntax.Exp) bool { return !each(e, outers) })
			}
		}

		if len(v.FindRefs()) == 0 {
			return true
		}

		rows = rows || len(outers) > 0

		for _, o := range slices.Backward(outers) {
			row := *o
			row.Value = v
			v = &row
		}

		at := *sp
		at.Value = v
		_, ok := g.partnerOf(st, &at)

		return ok
	}

	return served(sp.Value, nil) && rows
}

// splitSource is the stage output a split takes its elements from: ref,
// within the splits of the calls outer, the outermost collection's first,
// each of which chose a row of it, and within gates, which disable it.
type splitSource struct {
	ref   *syntax.RefExp
	outer []*syntax.CallStm
	gates []syntax.Exp
}

// splitSourceOf is the stage output v is or is a row of, and false for a v that
// is neither: a literal, a merge, or an entry input.
func splitSourceOf(v syntax.Exp) (splitSource, bool) {
	switch x := v.(type) {
	case *syntax.RefExp:
		return splitSource{ref: x}, x.Kind != syntax.KindSelf
	case *syntax.DisabledExp:
		s, ok := splitSourceOf(x.Value)
		s.gates = append(s.gates, x.Disabled)

		return s, ok
	case *syntax.SplitExp:
		s, ok := splitSourceOf(x.Value)
		s.outer = append(s.outer, x.Call)

		return s, ok
	default:
		return splitSource{}, false
	}
}

// same reports whether s and o are the same rows of the same output,
// whatever disables them.
func (s splitSource) same(o splitSource) bool {
	return s.ref.Id == o.ref.Id && s.ref.OutputId == o.ref.OutputId && slices.Equal(s.outer, o.outer)
}

// partnerSource is the stage output a split reads, and the gate it reads
// it through: `split Q.o`, or `split Q.o unless G.f`.
func partnerSource(sp *syntax.SplitExp) (*syntax.RefExp, *syntax.RefExp, bool) {
	switch v := sp.Value.(type) {
	case *syntax.RefExp:
		return v, nil, true
	case *syntax.DisabledExp:
		ref, rok := v.Value.(*syntax.RefExp)
		gate, gok := v.Disabled.(*syntax.RefExp)

		return ref, gate, rok && gok
	default:
		return nil, nil, false
	}
}

// PartnerDir names the dir of root's partner elements of node's output, in
// node's posted forks: those of the output's own elements, or, of a row
// depth calls chose, of every row's.
func PartnerDir(root, node, output string, depth int) string {
	return Elements{Of: partnerName(root, node, output, depth)}.Dir()
}

// partnerName names root's partner elements of node's output, whichever
// members of them a node takes (Elements), at any length.
func partnerName(root, node, output string, depth int) string {
	at := "@"
	if depth > 0 {
		at += strconv.Itoa(depth) + "@"
	}

	return root + at + node + "." + output
}

func (p partner) name() string {
	return partnerName(p.root.Fqid, p.ref.Id, p.ref.OutputId, len(p.outer))
}

// tokens name the indices path alike in a partner's element dirs and in its
// consumers' forks: the IndexToken of each, the outermost collection's
// first. They need no PathName, whose hash the driver, which joins tokens
// of its own, could not match: Martian compiles no map within a map, so at
// most one is a key's, and takes twice the time and memory for each map call
// nested in another, so the rest are few (TestIndexNamesFit).
func tokens(path []syntax.CollectionIndex) string {
	out := make([]string, len(path))
	for i, ix := range path {
		out[i] = IndexToken(ix)
	}

	return strings.Join(out, ".")
}

// IndexToken names a fork index alike in a partner's element dirs and in
// its consumers' forks: an array position in decimal, or the hex SHA-256 of
// a map key, which no file name limit or character in the key breaks.
func IndexToken(ix syntax.CollectionIndex) string {
	if ix.Mode() == syntax.ModeMapCall {
		sum := sha256.Sum256([]byte(ix.MapKey()))

		return hex.EncodeToString(sum[:])
	}

	return strconv.Itoa(ix.ArrayIndex())
}

// partnerOf is the partner sp is in st: a split over one of st's roots of a
// stage output other than the root's own source, or of a row of one that
// others of st's roots chose, of a stage forked on no root st is not, nor
// on any of those. A partner stage forked on such a root gathers there,
// which no one element serves.
func (g *Graph) partnerOf(st *syntax.CallGraphStage, sp *syntax.SplitExp) (partner, bool) {
	src, ok := splitSourceOf(sp.Value)
	root := rootOn(st, sp.Call)

	if !ok || root == nil || g.ownSource(root, src) {
		return partner{}, false
	}

	p := partner{root: root, split: sp, ref: src.ref}
	split := []string{root.Fqid}

	for _, call := range src.outer {
		o := rootOn(st, call)
		if o == nil {
			return partner{}, false
		}

		p.outer = append(p.outer, o)
		split = append(split, o.Fqid)
	}

	up, err := g.Stage(src.ref.Id)
	if err != nil {
		return partner{}, false
	}

	mine := fqids(st.ForkRoots())

	return p, !slices.ContainsFunc(up.ForkRoots(), func(r *syntax.CallGraphStage) bool {
		return slices.Contains(split, r.Fqid) || !slices.Contains(mine, r.Fqid)
	})
}

// ownSource reports whether src is the stage output, or the row of one,
// root's forks come from, whose element root's fork element carries. A root
// a literal's known length forks is fed by no stage, whichever split is its
// Value, and an output read through a gate is a partner's.
func (g *Graph) ownSource(root *syntax.CallGraphStage, src splitSource) bool {
	if prod, fed := g.Producer(root); !fed || prod != src.ref.Id || len(src.gates) > 0 {
		return false
	}

	own, ok := splitSourceOf(root.Split().Value)

	return ok && len(own.gates) == 0 && own.same(src) && g.splitsForkSource(root.Split())
}

// splitsForkSource reports whether sp splits the output it forks over, not
// another zipped with it.
func (g *Graph) splitsForkSource(sp *syntax.SplitExp) bool {
	own, ok := splitSourceOf(sp.Value)
	src, forks := g.forkSource(sp)

	return !ok || forks && own.same(src)
}

// literalRefs are the stage outputs root's forks come from where its split
// source is a literal of collections that map calls around it split: each
// element's fork elements carry its output's elements, read through the
// gate that disables its stage too, if any. It is none where any element is
// neither such an output nor fixed by the call graph.
func (g *Graph) literalRefs(root *syntax.CallGraphStage) []*syntax.RefExp {
	sp := root.Split()
	if sp == nil || len(g.rootCountRefs(root)) == 0 {
		return nil
	}

	if _, ok := sp.Value.(*syntax.SplitExp); !ok {
		return nil
	}

	var out []*syntax.RefExp

	whole := true

	literalLeaves(sp.Value, 0, func(v syntax.Exp, splits int) syntax.Exp {
		ref, gate, ok := partnerSource(&syntax.SplitExp{Value: v})

		switch {
		case splits == 0 && ok && (gate == nil || g.allGatedBy([]string{ref.Id}, gate, nil)):
			out = append(out, ref)
		case len(v.FindRefs()) > 0:
			whole = false
		}

		return v
	})

	if !whole {
		return nil
	}

	return out
}

// ownLiteral is what a split over root of v reads beside root's fork
// element, the gates of v's elements, where v is the literal root's own
// forks come from (literalRefs).
func (g *Graph) ownLiteral(root *syntax.CallGraphStage, v syntax.Exp) (syntax.Exp, bool) {
	if len(g.literalRefs(root)) == 0 || !sameSource(v, root.Split().Value) {
		return nil, false
	}

	return literalLeaves(v, 0, func(v syntax.Exp, _ int) syntax.Exp {
		if d, ok := v.(*syntax.DisabledExp); ok {
			return &syntax.DisabledExp{Disabled: d.Disabled, Value: &syntax.NullExp{}}
		}

		return &syntax.NullExp{}
	}), true
}

// literalLeaves is e with each element of the literal its enclosing splits,
// splits of them and those e starts with, fork replaced by what leaf gives
// it. Where they split anything but a literal, leaf gets that, and how many
// of them are left.
func literalLeaves(e syntax.Exp, splits int, leaf func(syntax.Exp, int) syntax.Exp) syntax.Exp {
	switch x := e.(type) {
	case *syntax.SplitExp:
		out := *x
		out.Value = literalLeaves(x.Value, splits+1, leaf)

		return &out
	case *syntax.ArrayExp:
		if splits == 0 {
			break
		}

		out := *x
		out.Value = make([]syntax.Exp, len(x.Value))

		for i, v := range x.Value {
			out.Value[i] = literalLeaves(v, splits-1, leaf)
		}

		return &out
	case *syntax.MapExp:
		if splits == 0 {
			break
		}

		out := *x
		out.Value = make(map[string]syntax.Exp, len(x.Value))

		for _, k := range slices.Sorted(maps.Keys(x.Value)) {
			out.Value[k] = literalLeaves(x.Value[k], splits-1, leaf)
		}

		return &out
	}

	return leaf(e, splits)
}

// sameSource reports whether a and b, collections two splits over one call
// read, are the same: the same stage outputs in the same places. What reads
// none the call graph holds either way.
func sameSource(a, b syntax.Exp) bool {
	switch x := a.(type) {
	case *syntax.RefExp:
		y, ok := b.(*syntax.RefExp)

		return ok && sameRef(x, y)
	case *syntax.SplitExp:
		y, ok := b.(*syntax.SplitExp)

		return ok && x.Call == y.Call && sameSource(x.Value, y.Value)
	case *syntax.DisabledExp:
		y, ok := b.(*syntax.DisabledExp)

		return ok && sameSource(x.Disabled, y.Disabled) && sameSource(x.Value, y.Value)
	case *syntax.ArrayExp:
		y, ok := b.(*syntax.ArrayExp)

		return ok && slices.EqualFunc(x.Value, y.Value, sameSource)
	case *syntax.MapExp:
		y, ok := b.(*syntax.MapExp)

		return ok && maps.EqualFunc(x.Value, y.Value, sameSource)
	default:
		return len(a.FindRefs()) == 0 && len(b.FindRefs()) == 0
	}
}

// partners are the partners of node's outputs over every root, one per
// root and output, in dir order.
func (g *Graph) partners(node string) ([]partner, error) {
	np := g.partnered[node]

	return np.list, np.err
}

// nodePartners are one node's partners, or the error of splits of one of
// its outputs over one root that disagree.
type nodePartners struct {
	list []partner
	err  error
}

// indexPartners finds the partners of every node's outputs in one scan of
// every stage's bindings.
func (g *Graph) indexPartners() map[string]nodePartners {
	found := map[string]map[string]partner{}
	taken := map[string]map[string][]syntax.Type{}
	errs := map[string][]error{}

	for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
		g.zipsOf(g.stages[fqid], func(p partner, _ []splitCtx) {
			node := p.ref.Id

			was, ok := found[node][p.name()]
			if ok && !sameRef(was.ref, p.ref) {
				errs[node] = append(errs[node], fmt.Errorf("%w: %s.%s over %s", errPartnerSources, p.ref.Id, p.ref.OutputId, p.root.Fqid))
			}

			if found[node] == nil {
				found[node] = map[string]partner{}
			}

			t, err := g.readAs(g.stages[fqid], p.split)
			if err != nil {
				errs[node] = append(errs[node], err)
			}

			if !ok {
				taken[p.name()] = map[string][]syntax.Type{}
			}

			taken[p.name()][fqid] = addType(taken[p.name()][fqid], t)
			found[node][p.name()] = p
		})
	}

	return g.partnersRead(found, taken, errs)
}

// partnersRead are the partners found of each node, by dir, whose elements
// the nodes of taken read as the types it gives, or the node's errors.
func (g *Graph) partnersRead(found map[string]map[string]partner, taken map[string]map[string][]syntax.Type, errs map[string][]error) map[string]nodePartners {
	out := make(map[string]nodePartners, len(found))

	for node, byDir := range found {
		list := make([]partner, 0, len(byDir))

		for _, d := range slices.Sorted(maps.Keys(byDir)) {
			p := byDir[d]

			t, err := g.elementOfRef(p.ref, len(p.outer))
			if err != nil {
				errs[node] = append(errs[node], err)
			}

			p.reads, p.nodes = g.elementReads(d, []syntax.Type{t}, taken[d])
			list = append(list, p)
		}

		if err := errors.Join(errs[node]...); err != nil {
			out[node] = nodePartners{err: err}

			continue
		}

		out[node] = nodePartners{list: list}
	}

	return out
}

// partnerJSON is a partner dir's record: the element at the indices At, the
// outermost collection's first, of an output whose elements Depth calls
// chose the row of; or, with fewer indices, the absent record of the
// collection there, which holds no element at the consumer's next index.
// Null is whether the output itself is null, so that a split reads null at
// every index.
type partnerJSON struct {
	Root   string      `json:"root"`
	Node   string      `json:"node"`
	Output string      `json:"output"`
	Depth  int         `json:"depth,omitempty"`
	At     []indexJSON `json:"at,omitempty"`
	Null   bool        `json:"null,omitempty"`
}

// element reports whether rec is an element's record, not an absent one.
func (rec partnerJSON) element() bool { return len(rec.At) == rec.Depth+1 }

// key names the partner dir rec is of, and the indices path in it.
func (rec partnerJSON) key(path string) string {
	return PartnerDir(rec.Root, rec.Node, rec.Output, rec.Depth) + "\x00" + path
}

// writePartners writes the posting instance's elements of each output a
// partner reads: one per index of the output, or of each row of it, named
// by its IndexTokens (item), and the absent record of the output and of
// each row, which holds no value, as a value record.
func (w forkWriter) writePartners(node string, fork Fork) error {
	ps, err := w.r.g.partners(node)
	if err != nil {
		return err
	}

	for _, p := range ps {
		if err := w.partner(p, fork); err != nil {
			return fmt.Errorf("elements of %s.%s over %s: %w", p.ref.Id, p.ref.OutputId, p.root.Fqid, err)
		}
	}

	return nil
}

func (w forkWriter) partner(p partner, fork Fork) error {
	v, err := w.r.resolveRef(p.ref, nil, fork)
	if err != nil {
		return err
	}

	as, err := w.r.g.elementsAs(p.ref, len(p.outer), p.reads)
	if err != nil {
		return err
	}

	return w.partnerRow(p, v, as, nil)
}

// partnerRow writes the partner elements of v, p's output or the row of it
// at the indices path, as each of as, and its absent record beside each.
func (w forkWriter) partnerRow(p partner, v json.Marshaler, as []elementAs, path []syntax.CollectionIndex) error {
	over := append(slices.Clone(p.outer), p.root)[len(path)]

	mode := over.Split().Source.CallMode()
	if mode == syntax.ModeUnknownMapCall {
		// over has no fork to read an element, or the post that expands its
		// forks fails (unexpanded).
		return nil
	}

	c, err := indexedOf(v, mode)
	if err != nil {
		return err
	}

	rec := partnerJSON{Root: p.root.Fqid, Node: p.ref.Id, Output: p.ref.OutputId, Depth: len(p.outer)}

	for _, ix := range c.indices {
		el, err := c.at(ix)
		if err != nil {
			return err
		}

		at := append(slices.Clip(path), ix)

		if len(at) <= len(p.outer) {
			if err := w.partnerRow(p, el, as, at); err != nil {
				return err
			}

			continue
		}

		held := rec
		held.At = encodeIndices(at)

		if err := w.items(as, tokens(at), el, valueJSON{Partner: &held}); err != nil {
			return err
		}
	}

	rec.At, rec.Null = encodeIndices(path), c.null && len(path) == 0

	for _, a := range as {
		if err := w.record(a.dir+"/"+absentName(path), valueJSON{Partner: &rec}); err != nil {
			return err
		}
	}

	return nil
}

// absentName names the absent record of the collection at the indices path.
func absentName(path []syntax.CollectionIndex) string {
	if len(path) == 0 {
		return AbsentName
	}

	return tokens(path) + "." + AbsentName
}

// addPartner indexes a staged partner dir.
func (s *stagedStore) addPartner(dir string) error {
	var rec partnerJSON
	if err := fileio.ReadJSON(filepath.Join(dir, partnerFile), &rec); err != nil {
		return fmt.Errorf("partner element: %w", err)
	}

	return s.indexPartner(rec, elementItem{dir: dir}, dir)
}

// indexPartner indexes the partner record rec of an element, by its
// indices, whose value it holds, or the absent record of a collection. name
// names where it came from.
func (s *stagedStore) indexPartner(rec partnerJSON, it elementItem, name string) error {
	path, err := decodeIndices(rec.At)
	if err != nil {
		return fmt.Errorf("partner element %s: %w", name, err)
	}

	if rec.element() {
		s.partners[rec.key(tokens(path))] = it
	} else {
		s.absent[rec.key(tokens(path))] = &rec.Null
	}

	return nil
}

// partner serves a split over root of ref's output, or of a row of it, at
// the indices path, the outermost collection's first, from the partner
// element staged for it: its value, null where the output is null, or
// errNoElement where a collection on the way has no element there. It is
// false when nothing for the output is staged.
func (s *stagedStore) partner(root *syntax.CallGraphStage, ref *syntax.RefExp, path []syntax.CollectionIndex) (json.RawMessage, bool, error) {
	rec := partnerJSON{Root: root.Fqid, Node: ref.Id, Output: ref.OutputId, Depth: len(path) - 1}

	if it, ok := s.partners[rec.key(tokens(path))]; ok {
		raw, held, err := it.read(s.refs)
		if err == nil && !held {
			err = errNotItem
		}

		if err != nil {
			return nil, true, fmt.Errorf("partner element of %s.%s: %w", ref.Id, ref.OutputId, err)
		}

		return raw, true, nil
	}

	for n := range path {
		null, ok := s.absent[rec.key(tokens(path[:n]))]

		switch {
		case !ok:
		case *null:
			return nil, true, nil
		default:
			return nil, true, fmt.Errorf("%w: %s.%s at %s of %s", errNoElement, ref.Id, ref.OutputId, tokens(path), root.Fqid)
		}
	}

	return nil, false, nil
}

func (emptyStore) partner(*syntax.CallGraphStage, *syntax.RefExp, []syntax.CollectionIndex) (json.RawMessage, bool, error) {
	return nil, false, nil
}
