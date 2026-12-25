package cg

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

// maxItemName bounds an outs item's name, which names a file.
const maxItemName = 200

// outsItem is one part of a stage's outs that readers read, which a post
// writes for them and the driver selects by name: an output, or the member
// of one a dotted path names, taken as a type whose files are not the
// declared one's where typed, narrows how they differ (types.Table.Narrows).
// It holds that output less the files no reader of the item reads
// (types.Table.Prune), so a reader of one member stages no other member's
// files.
type outsItem struct {
	name    string
	view    types.View
	narrows []string
}

// itemsOf are the outs items of st a reference to path, taken as a t, reads:
// where path is "", the whole call, every output but one that holds files
// and that t has no member for. An output without files is among them
// whatever t is, so what st posts, and its cached task, does not hang on
// which of those its readers' types name. A path that names no output of st
// gives none.
func (g *Graph) itemsOf(st *syntax.CallGraphStage, path string, t syntax.Type) ([]outsItem, error) {
	params, err := g.Params(st.Call().DecId, types.RoleOut)
	if err != nil {
		return nil, fmt.Errorf("out params of %s: %w", st.Fqid, err)
	}

	id, members, dotted := strings.Cut(path, ".")

	var out []outsItem

	for _, p := range params {
		v := types.View{Param: p, As: t}

		if path == "" {
			as, reads, err := g.takenAs(p, t)
			if err != nil {
				return nil, fmt.Errorf("output %s of %s: %w", p.Id, st.Fqid, err)
			}

			if !reads {
				continue
			}

			v.As = as
		} else if p.Id != id {
			continue
		}

		if dotted {
			v.Path = strings.Split(members, ".")
		}

		it, err := g.outsItem(v)
		if err != nil {
			return nil, fmt.Errorf("item %s of %s: %w", path, st.Fqid, err)
		}

		out = append(out, it)
	}

	return out, nil
}

// takenAs is the type a reader taking a whole call as a t takes its output p
// as, nil for the declared one, and whether it reads p at all.
func (g *Graph) takenAs(p *syntax.StructMember, t syntax.Type) (syntax.Type, bool, error) {
	taken, ok := t.(*syntax.StructType)
	if !ok {
		return g.elementOf(t), true, nil
	}

	for _, m := range taken.Members {
		if m.Id == p.Id {
			return g.types.Get(m.Tname), true, nil
		}
	}

	files, err := g.Table().HasFiles(p.Tname)
	if err != nil {
		return nil, false, fmt.Errorf("type: %w", err)
	}

	return nil, !files, nil
}

// outsItem is the item v's reader reads, whose name every reader of the same
// files of the same member shares.
func (g *Graph) outsItem(v types.View) (outsItem, error) {
	narrows, err := g.Table().Narrows(v)
	if err != nil {
		return outsItem{}, fmt.Errorf("type: %w", err)
	}

	name := strings.Join(append([]string{v.Param.Id}, v.Path...), ".")

	if len(narrows) > 0 {
		name += "@" + typeFileName(v.As)
	} else {
		v.As = nil
	}

	if len(name) > maxItemName {
		sum := sha256.Sum256([]byte(name))
		name = hex.EncodeToString(sum[:])
	}

	return outsItem{name: name, view: v, narrows: narrows}, nil
}

// readAs is how it's readers take its files, where not as declared.
func (it outsItem) readAs() []types.View {
	if it.view.As == nil {
		return nil
	}

	return []types.View{it.view}
}

// typeFileName is t's name without the brackets a glob or a shell reads: no
// Martian name holds a '-'.
func typeFileName(t syntax.Type) string {
	return strings.NewReplacer("[]", "-array", "<", "-of-", ">", "-end").Replace(typeName(t))
}

// readItems are the outs items a reader reads, by node and name. A root's
// counts (CountNode) have none.
type readItems map[string]map[string]outsItem

// add records the items ref reads, and returns their names. Of one whose
// items the graph cannot tell it records its node alone: its reader fails
// telling them (stagedStore.outs).
func (r readItems) add(g *Graph, ref readRef) []string {
	if ref.exp.Kind == syntax.KindSelf {
		return nil
	}

	if r[ref.exp.Id] == nil {
		r[ref.exp.Id] = map[string]outsItem{}
	}

	st, ok := g.stages[ref.exp.Id]
	if !ok {
		return nil
	}

	items, err := g.itemsOf(st, ref.exp.OutputId, ref.typ)
	if err != nil {
		return nil
	}

	names := make([]string, len(items))
	for i, it := range items {
		r[ref.exp.Id][it.name] = it
		names[i] = it.name
	}

	return names
}

// reads lists r by node, each item at the instances patterns gives it, or at
// every one where patterns is nil.
func (r readItems) reads(patterns *readPatterns) []Read {
	all := itemPatterns{}

	for node, items := range r {
		all[node] = map[string][]ReadPattern{}

		names := slices.Collect(maps.Keys(items))
		if _, count := CountRoot(node); count {
			names = []string{""}
		}

		for _, name := range names {
			var ps []ReadPattern
			if patterns != nil {
				ps = patterns.ofItem(node, name)
			}

			all[node][name] = ps
		}
	}

	return all.reads()
}

// postedItems are the outs items of st a reader reads, a stage node's
// bindings or the pipeline outs, by name. A post writes these alone: no task
// stages any other.
func (g *Graph) postedItems(st *syntax.CallGraphStage) []outsItem {
	all := g.outsReads()[st.Fqid]
	if all == nil {
		all = map[string]outsItem{}
	}

	for _, reader := range g.stages {
		items, _ := g.stageReads(reader)
		maps.Copy(all, items[st.Fqid])
	}

	out := make([]outsItem, 0, len(all))
	for _, name := range slices.Sorted(maps.Keys(all)) {
		out = append(out, all[name])
	}

	return out
}

// outsReads are the outs items the pipeline outs read.
func (g *Graph) outsReads() readItems {
	items := readItems{}

	ro := g.root.ResolvedOutputs()
	if ro == nil || ro.Exp == nil {
		return items
	}

	w := bindingWalk{g: g, visit: func(ref readRef, _ []splitCtx) { items.add(g, ref) }}
	w.exp(boundExp{g.retype(ro.Exp, ro.Type), ro.Type}, nil)

	return items
}
