package cg

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/martian-lang/martian/martian/core"
	"github.com/martian-lang/martian/martian/syntax"
)

// elementField is the one field of a fork element's bundle payload.
const elementField = "value"

// stagedStore serves the instance outs bundles, fork elements, partner
// elements and counts one task staged, and those it got as value records, each
// identified by its own record, their leaves named by reference among the
// leaves it staged by reference, refs. An instance's outs come as the outs
// items its post wrote (items, by the instance and then the item's name), or
// whole: one bundle, or, for the instance a task posts, as its job wrote
// them (addOuts), their leaves the job's own paths.
type stagedStore struct {
	g           *Graph
	refs        shim.Refs
	items       map[string]map[string]*stagedOuts
	whole       map[string]core.LazyArgumentMap
	forks       map[string][]Fork
	elements    map[string]elementItem
	partners    map[string]elementItem
	absent      map[string]*bool
	counts      map[string][]syntax.CollectionIndex
	stagedElems []Element
}

// stagedOuts is an outs item a task staged, refs the leaves its bundle names
// by reference, and its payload once read.
type stagedOuts struct {
	elementItem

	refs    shim.Refs
	payload core.LazyArgumentMap
}

// outs is the item's payload: its output alone, under the output's id.
func (it *stagedOuts) outs(id string) (core.LazyArgumentMap, error) {
	if it.payload != nil {
		return it.payload, nil
	}

	if it.value != nil {
		it.payload = core.LazyArgumentMap{id: it.value}

		return it.payload, nil
	}

	payload, err := readPayload(it.refs, it.dir)
	if err != nil {
		return nil, err
	}

	it.payload = payload

	return payload, nil
}

// readPayload is the payload of the bundle at dir, its leaves named by
// reference among refs.
func readPayload(refs shim.Refs, dir string) (core.LazyArgumentMap, error) {
	raw, err := refs.ReadBundle(dir)
	if err != nil {
		return nil, fmt.Errorf("staged item: %w", err)
	}

	var payload core.LazyArgumentMap
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode staged item %s: %w", dir, err)
	}

	return payload, nil
}

// elementItem is where a staged item's value is: the bundle dir the task
// staged, or the value its value record carried.
type elementItem struct {
	dir   string
	value json.RawMessage
}

// read is a fork or partner element's value, its leaves named by reference
// among refs, and false for a dir that holds no bundle: a fork element of a
// root no stage feeds, whose collection is in the call graph.
func (it elementItem) read(refs shim.Refs) (json.RawMessage, bool, error) {
	if it.value != nil {
		return it.value, true, nil
	}

	if !shim.IsBundle(it.dir) {
		return nil, false, nil
	}

	payload, err := readPayload(refs, it.dir)
	if err != nil {
		return nil, false, err
	}

	v, ok := payload[elementField]

	return v, ok, nil
}

func stagedKey(fqid string, f Fork) string { return fqid + "\x00" + f.key() }

// stage indexes the staged items under dirs, the value records values and
// the fork records recs, and the leaves staged by reference, refs. Each dir
// is an item (an instance bundle, a fork element or a partner element) or
// holds items as its subdirectories.
func (g *Graph) stage(dirs, values []string, refs shim.Refs, recs ...Element) (*stagedStore, error) {
	s := &stagedStore{
		g:        g,
		refs:     refs,
		items:    map[string]map[string]*stagedOuts{},
		whole:    map[string]core.LazyArgumentMap{},
		forks:    map[string][]Fork{},
		elements: map[string]elementItem{},
		partners: map[string]elementItem{},
		absent:   map[string]*bool{},
		counts:   map[string][]syntax.CollectionIndex{},
	}

	for _, el := range recs {
		s.addElement(el, elementItem{})
	}

	for _, d := range dirs {
		if err := s.addTree(d); err != nil {
			return nil, err
		}
	}

	for _, v := range values {
		if err := s.addValue(v); err != nil {
			return nil, err
		}
	}

	return s, nil
}

// addOuts indexes outs as the whole outs of the instance in.
func (s *stagedStore) addOuts(in Instance, outs core.LazyArgumentMap) {
	k := s.addInstance(in)
	s.whole[k] = maps.Clone(outs)

	if s.whole[k] == nil {
		s.whole[k] = core.LazyArgumentMap{}
	}
}

// addItem indexes the outs item named name of the instance in.
func (s *stagedStore) addItem(in Instance, name string, it *stagedOuts) {
	s.items[s.addInstance(in)][name] = it
}

// addAll indexes the outs of each instance of node from's task staged.
func (s *stagedStore) addAll(from *stagedStore, node string) {
	for _, f := range from.forks[node] {
		k := s.addInstance(Instance{Node: node, Fork: f})
		maps.Copy(s.items[k], from.items[k])

		if outs, ok := from.whole[k]; ok {
			s.whole[k] = outs
		}
	}
}

// addInstance records the instance whose outs the task staged a part of,
// and returns its key.
func (s *stagedStore) addInstance(in Instance) string {
	k := stagedKey(in.Node, in.Fork)

	if s.items[k] == nil {
		s.items[k] = map[string]*stagedOuts{}
		s.forks[in.Node] = append(s.forks[in.Node], in.Fork)
	}

	return k
}

func (s *stagedStore) addTree(dir string) error {
	if itemKind(dir) != "" {
		return s.add(dir)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("scan staged %s: %w", dir, err)
	}

	for _, e := range entries {
		if err := s.add(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}

	return nil
}

func (s *stagedStore) add(dir string) error {
	switch itemKind(dir) {
	case instanceFile:
		in, name, err := s.g.readInstance(dir)
		if err != nil {
			return err
		}

		if name != "" {
			s.addItem(in, name, &stagedOuts{dir: dir, refs: s.refs})

			return nil
		}

		outs, err := readPayload(s.refs, dir)
		if err != nil {
			return err
		}

		s.addOuts(in, outs)
	case elementFile:
		el, err := s.g.ReadElement(dir)
		if err != nil {
			return err
		}

		s.addElement(el, elementItem{dir: dir})
	case partnerFile:
		return s.addPartner(dir)
	case countFile:
		return s.addCountDir(dir)
	default:
		return fmt.Errorf("staged %s: %w", dir, errNotItem)
	}

	return nil
}

// addElement indexes a fork element, where it holds its value, or none for
// a fork record that carries no value.
func (s *stagedStore) addElement(el Element, it elementItem) {
	root := el.Fork[len(el.Fork)-1].Root
	if it.dir != "" || it.value != nil {
		s.elements[stagedKey(root.Fqid, el.Fork)] = it
	}

	s.stagedElems = append(s.stagedElems, el)
}

// outs serves a read from the whole outs, or from the items it reads
// (itemsOf), each of which the task must have staged: a read of what no post
// wrote for it fails. A stage without outputs has the same empty outs at
// every instance, which no item carries.
func (s *stagedStore) outs(st *syntax.CallGraphStage, f Fork, path string, t syntax.Type) (core.LazyArgumentMap, error) {
	k := stagedKey(st.Fqid, f)
	if m, ok := s.whole[k]; ok {
		return m, nil
	}

	items, err := s.g.itemsOf(st, path, t)
	if err != nil {
		return nil, err
	}

	out := core.LazyArgumentMap{}

	for _, want := range items {
		it, ok := s.items[k][want.name]
		if !ok {
			return nil, fmt.Errorf("outs item %s of %s at fork %s: %w", want.name, st.Fqid, f, ErrNotStaged)
		}

		payload, err := it.outs(want.view.Param.Id)
		if err != nil {
			return nil, fmt.Errorf("outs of %s: %w", st.Fqid, err)
		}

		maps.Copy(out, payload)
	}

	return out, nil
}

// outsItems are the bundles of the staged outs items.
func (s *stagedStore) outsItems() []string {
	var out []string

	for _, items := range s.items {
		for _, it := range items {
			if it.dir != "" {
				out = append(out, it.dir)
			}
		}
	}

	slices.Sort(out)

	return out
}

// agrees reports whether f and outer give every root they share the same
// index.
func agrees(f, outer Fork) bool {
	for _, o := range outer {
		if p, ok := f.rootPart(o.Root); ok && !indexEqual(p.Index, o.Index) {
			return false
		}
	}

	return true
}

func (s *stagedStore) element(root *syntax.CallGraphStage, f Fork) (json.RawMessage, bool, error) {
	it, ok := s.elements[stagedKey(root.Fqid, f)]
	if !ok {
		return nil, false, nil
	}

	v, ok, err := it.read(s.refs)
	if err != nil {
		return nil, false, fmt.Errorf("fork element of %s: %w", root.Fqid, err)
	}

	return v, ok, nil
}

// emptyStore is a task with nothing staged: what the call graph alone fixes.
type emptyStore struct{}

func (emptyStore) outs(st *syntax.CallGraphStage, f Fork, _ string, _ syntax.Type) (core.LazyArgumentMap, error) {
	return nil, fmt.Errorf("outs of %s at fork %s: %w", st.Fqid, f, ErrNotStaged)
}

func (emptyStore) element(*syntax.CallGraphStage, Fork) (json.RawMessage, bool, error) {
	return nil, false, nil
}
