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
type partner struct {
	root  *syntax.CallGraphStage
	split *syntax.SplitExp
	ref   *syntax.RefExp
	// reads are the types the inputs that read the elements take them as
	// (indexPartners).
	reads []syntax.Type
}

// zipsOf calls visit with each partner st's bindings split, and the splits
// enclosing it: none for a split of a stage output, and for an element of a
// literal a map call around st forks, the forks it is at.
func (g *Graph) zipsOf(st *syntax.CallGraphStage, visit func(p partner, ctx []splitCtx)) {
	w := bindingWalk{g: g, reader: g.readerSplitsOf(st), visit: func(*syntax.RefExp, []splitCtx) {}, zip: visit}

	for _, e := range g.typedBindings(st) {
		w.exp(e, nil)
		walkSplits(e, func(sp *syntax.SplitExp) {
			if p, ok := g.partnerOf(st, sp); ok {
				visit(p, nil)
			}
		})
	}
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
// node's posted forks.
func PartnerDir(root, node, output string) string { return root + "@" + node + "." + output }

func (p partner) dir() string { return PartnerDir(p.root.Fqid, p.ref.Id, p.ref.OutputId) }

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
// stage output other than the root's own source, of a stage forked on no
// root st is not. A partner stage forked on such a root gathers there,
// which no one element serves.
func (g *Graph) partnerOf(st *syntax.CallGraphStage, sp *syntax.SplitExp) (partner, bool) {
	ref, gate, ok := partnerSource(sp)
	if !ok || ref.Kind == syntax.KindSelf || gate != nil && gate.Kind == syntax.KindSelf {
		return partner{}, false
	}

	i := slices.IndexFunc(st.ForkRoots(), func(r *syntax.CallGraphStage) bool { return r.Call() == sp.Call })
	if i < 0 {
		return partner{}, false
	}

	root := st.ForkRoots()[i]
	if g.ownSource(root, ref) {
		return partner{}, false
	}

	up, err := g.Stage(ref.Id)
	if err != nil {
		return partner{}, false
	}

	for _, r := range up.ForkRoots() {
		if r.Fqid == root.Fqid || !slices.ContainsFunc(st.ForkRoots(), func(x *syntax.CallGraphStage) bool { return x.Fqid == r.Fqid }) {
			return partner{}, false
		}
	}

	return partner{root: root, split: sp, ref: ref}, true
}

// ownSource reports whether ref reads the stage output root's forks come
// from, whose element root's fork element carries. A root a literal's
// known length forks is fed by no stage, whichever split is its Value.
func (g *Graph) ownSource(root *syntax.CallGraphStage, ref *syntax.RefExp) bool {
	if prod, fed := g.Producer(root); !fed || prod != ref.Id {
		return false
	}

	own, ok := root.Split().Value.(*syntax.RefExp)

	return ok && own.OutputId == ref.OutputId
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
	errs := map[string][]error{}

	for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
		g.zipsOf(g.stages[fqid], func(p partner, _ []splitCtx) {
			node := p.ref.Id

			was, ok := found[node][p.dir()]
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

			p.reads = addType(was.reads, t)
			found[node][p.dir()] = p
		})
	}

	out := make(map[string]nodePartners, len(found))

	for node, byDir := range found {
		if err := errors.Join(errs[node]...); err != nil {
			out[node] = nodePartners{err: err}

			continue
		}

		list := make([]partner, 0, len(byDir))
		for _, d := range slices.Sorted(maps.Keys(byDir)) {
			list = append(list, byDir[d])
		}

		out[node] = nodePartners{list: list}
	}

	return out
}

// partnerJSON is a partner dir's record: an element at an index or key,
// or, with neither, the absent record, which tells whether the output is
// null, so that a split reads null at every index, or holds no element at
// the consumer's index.
type partnerJSON struct {
	Root   string  `json:"root"`
	Node   string  `json:"node"`
	Output string  `json:"output"`
	Index  *int    `json:"index,omitempty"`
	Key    *string `json:"key,omitempty"`
	Null   bool    `json:"null,omitempty"`
}

func partnerKey(root, node, output string) string { return root + "\x00" + node + "\x00" + output }

// writePartners writes the posting instance's elements of each output a
// partner reads: one per index of the output, named by its IndexToken
// (item), and the absent record, which holds no value, as a value record.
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

	c, err := indexedOf(v, p.root.Split().Source.CallMode())
	if err != nil {
		return err
	}

	param, err := w.r.g.elementParam(p.ref)
	if err != nil {
		return err
	}

	rec := partnerJSON{Root: p.root.Fqid, Node: p.ref.Id, Output: p.ref.OutputId}

	for _, ix := range c.indices {
		el, err := c.at(ix)
		if err != nil {
			return err
		}

		at := rec
		if ix.Mode() == syntax.ModeMapCall {
			k := ix.MapKey()
			at.Key = &k
		} else {
			n := ix.ArrayIndex()
			at.Index = &n
		}

		if err := w.item(p.dir(), IndexToken(ix), el, elementType{param: param, reads: p.reads}, valueJSON{Partner: &at}); err != nil {
			return err
		}
	}

	rec.Null = c.null

	return w.record(p.dir()+"/"+AbsentName, valueJSON{Partner: &rec})
}

// addPartner indexes a staged partner dir.
func (s *stagedStore) addPartner(dir string) error {
	var rec partnerJSON
	if err := fileio.ReadJSON(filepath.Join(dir, partnerFile), &rec); err != nil {
		return fmt.Errorf("partner element: %w", err)
	}

	return s.indexPartner(rec, elementItem{dir: dir}, dir)
}

// indexPartner indexes the partner record rec of an element, by its index,
// whose value it holds, or the absent record of its output. name names
// where it came from.
func (s *stagedStore) indexPartner(rec partnerJSON, it elementItem, name string) error {
	k := partnerKey(rec.Root, rec.Node, rec.Output)

	switch {
	case rec.Index != nil && rec.Key == nil:
		s.partners[k+"\x00"+IndexToken(ArrayIndex(*rec.Index))] = it
	case rec.Key != nil && rec.Index == nil:
		s.partners[k+"\x00"+IndexToken(MapKey(*rec.Key))] = it
	case rec.Key == nil && rec.Index == nil:
		s.absent[k] = &rec.Null
	default:
		return fmt.Errorf("partner element %s: %w: both an index and a key", name, errBadFork)
	}

	return nil
}

// partner serves a split over root of node's output at ix from the
// partner element staged for it: its value, null where the output is null,
// or errNoElement where the output has no element at ix. It is false when
// nothing for the output is staged.
func (s *stagedStore) partner(root *syntax.CallGraphStage, ref *syntax.RefExp, ix syntax.CollectionIndex) (json.RawMessage, bool, error) {
	k := partnerKey(root.Fqid, ref.Id, ref.OutputId)

	if it, ok := s.partners[k+"\x00"+IndexToken(ix)]; ok {
		raw, held, err := it.read(s.refs)
		if err == nil && !held {
			err = errNotItem
		}

		if err != nil {
			return nil, true, fmt.Errorf("partner element of %s.%s: %w", ref.Id, ref.OutputId, err)
		}

		return raw, true, nil
	}

	null, ok := s.absent[k]

	switch {
	case !ok:
		return nil, false, nil
	case *null:
		return nil, true, nil
	default:
		return nil, true, fmt.Errorf("%w: %s.%s at %s of %s", errNoElement, ref.Id, ref.OutputId, ix.GoString(), root.Fqid)
	}
}

func (emptyStore) partner(*syntax.CallGraphStage, *syntax.RefExp, syntax.CollectionIndex) (json.RawMessage, bool, error) {
	return nil, false, nil
}
