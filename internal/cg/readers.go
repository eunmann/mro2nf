package cg

import (
	"iter"
	"maps"
	"slices"

	"github.com/martian-lang/martian/martian/syntax"
)

// postReaders is what a node's post writes for the nodes that read its
// outs, beyond its own spec: the outs items a reader reads (postedItems);
// per root its outs fix the forks of, the root and the outer roots whose
// forks it enumerates; each partner of its outputs; each disable binding
// whose value it posts, with the roots that binding is forked on beyond
// the node's. A task's cache key holds it, so a re-transpile that changes
// it re-runs the node, whose cached post would write for the old readers.
type postReaders struct {
	Outs     []itemKey `json:"outs"`
	Roots    []fedRoot `json:"roots"`
	Partners []rootZip `json:"partners"`
	Gates    []gateKey `json:"gates"`
}

// itemKey is an outs item and how its files differ from its declared type's
// (types.Table.Narrows): what decides its content, whatever else changes in
// its readers' types.
type itemKey struct {
	Name    string   `json:"name"`
	Narrows []string `json:"narrows,omitempty"`
}

// rootKey is a fork root: its split, in Martian's JSON form of a call
// graph, the collection type its readers read, which that form omits, and
// the roots its forks vary with.
type rootKey struct {
	Fqid  string           `json:"fqid"`
	Split *syntax.SplitExp `json:"split"`
	Type  string           `json:"type"`
	Outer []string         `json:"outer"`
}

// fedRoot is a root whose forks the post writes, the types its fork
// elements are read as, by dir, which decide the files each holds, whether a
// node gets the forks without them (BareDir), whether one reads their count
// (countedBy), and whether the post writes them by row (rowForks).
type fedRoot struct {
	Root    rootKey             `json:"root"`
	Outer   []rootKey           `json:"outer"`
	Reads   map[string][]string `json:"reads"`
	Bare    bool                `json:"bare"`
	Counted bool                `json:"counted"`
	Rows    bool                `json:"rows"`

	reads []elementRead
}

// rootZip is a partner: its dir, its split and the types it is read as, by
// the dir of the elements read so.
type rootZip struct {
	Name  string              `json:"name"`
	Root  string              `json:"root"`
	Split *syntax.SplitExp    `json:"split"`
	Reads map[string][]string `json:"reads"`

	reads []elementRead
}

func readNames(reads []elementRead) map[string][]string {
	out := make(map[string][]string, len(reads))
	for _, r := range reads {
		out[r.dir] = typeNames(r.types)
	}

	return out
}

type gateKey struct {
	Node    string            `json:"node"`
	Binding syntax.Exp        `json:"binding"`
	Roots   []rootKey         `json:"roots"`
	Align   map[string]string `json:"align,omitempty"`
}

func (g *Graph) postReaders(st *syntax.CallGraphStage) (postReaders, error) {
	out := postReaders{Outs: []itemKey{}, Roots: []fedRoot{}, Partners: []rootZip{}, Gates: []gateKey{}}

	for _, it := range g.postedItems(st) {
		out.Outs = append(out.Outs, itemKey{Name: it.name, Narrows: it.narrows})
	}

	for _, root := range g.writtenBy(st.Fqid) {
		reads := g.own.reads[root.Fqid]
		_, rows := g.rowFed[root.Fqid]

		out.Roots = append(out.Roots, fedRoot{
			Root: g.rootKey(root), Outer: g.rootKeys(g.outerRoots(root)), Reads: readNames(reads), reads: reads,
			Bare: g.own.bare[root.Fqid], Counted: g.counted()[root.Fqid], Rows: rows,
		})
	}

	ps, err := g.partners(st.Fqid)
	if err != nil {
		return postReaders{}, err
	}

	for _, p := range ps {
		out.Partners = append(out.Partners, rootZip{Name: p.name(), Root: p.root.Fqid, Split: p.split, Reads: readNames(p.reads), reads: p.reads})
	}

	for gated, d := range g.gatedBy(st.Fqid) {
		gate, err := g.gateOf(gated, d, st)
		if err != nil {
			return postReaders{}, err
		}

		out.Gates = append(out.Gates, gateKey{Node: gated.Fqid, Binding: d, Roots: g.rootKeys(gate.extra), Align: gate.Align})
	}

	return out, nil
}

func (g *Graph) rootKey(root *syntax.CallGraphStage) rootKey {
	sp := root.Split()

	return rootKey{Fqid: root.Fqid, Split: sp, Type: splitType(sp), Outer: fqids(g.outerRoots(root))}
}

func (g *Graph) rootKeys(roots syntax.ForkRootList) []rootKey {
	out := make([]rootKey, len(roots))
	for i, r := range roots {
		out[i] = g.rootKey(r)
	}

	return out
}

func splitType(sp *syntax.SplitExp) string {
	if sp == nil || sp.Type == nil {
		return ""
	}

	return sp.Type.String()
}

// fedBy are the roots whose forks node's outs fix, all or those under some
// outer forks, in fqid order.
func (g *Graph) fedBy(node string) []*syntax.CallGraphStage {
	var out []*syntax.CallGraphStage

	for _, root := range g.sortedRoots() {
		if slices.Contains(g.rootCountRefs(root), node) {
			out = append(out, root)
		}
	}

	return out
}

// writtenBy are the roots node's post writes forks of (writers), in fqid
// order.
func (g *Graph) writtenBy(node string) []*syntax.CallGraphStage {
	return slices.DeleteFunc(g.sortedRoots(), func(root *syntax.CallGraphStage) bool {
		stages, _ := g.writers(root)

		return !slices.Contains(stages, node)
	})
}

// gatedBy yields each gate that disables a stage (disables), of the stages in
// fqid order, that reads node's outs: node's post posts its value where they
// alone fix it.
func (g *Graph) gatedBy(node string) iter.Seq2[*syntax.CallGraphStage, syntax.Exp] {
	return func(yield func(*syntax.CallGraphStage, syntax.Exp) bool) {
		for _, fqid := range slices.Sorted(maps.Keys(g.stages)) {
			st := g.stages[fqid]

			for _, d := range g.disables(st) {
				if slices.Contains(refIDs(d), node) && !yield(st, d) {
					return
				}
			}
		}
	}
}
