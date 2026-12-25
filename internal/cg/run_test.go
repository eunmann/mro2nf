package cg

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/core"
	"github.com/martian-lang/martian/martian/syntax"
)

// standIn runs a fixture's literal invocation as the generated main.nf runs
// it, in dependency order, every enabled instance's outs a type-correct
// stand-in for the stage's. Each instance gets the records of its
// entry-fed roots' forks as values, and the items its stage-fed roots'
// producers posted: the elements of their forks, the partner element at
// its index of each output it zips, and the outputs it reads of every
// instance of each node it reads. It stages the items that are dirs,
// linked below one dir as a task stages them, and gets the value records
// as values.
type standIn struct {
	t        *testing.T
	g        *Graph
	dir      string
	seq      int
	fields   map[string][]string
	values   map[string][]string
	posted   map[string][]postedOuts
	elems    map[string]map[string]elemItem
	partners map[string][]postedPartner
	// audit, when set, receives each enabled instance with, of each node it
	// reads, how many instances the driver gives it and how many its
	// resolution reads; a disabled instance runs no task, so the driver
	// stages it nothing.
	audit func(a stagingAudit)
}

// stagingAudit is one enabled instance of node at fork, whose ordinal of
// each root ords holds: of each node it reads, a root's counts' too
// (CountNode), the instances the driver gives it (given) and how many of
// them its resolution reads (resolved); and the same of each root's fork
// element, by the root, and each partner's, by its dir, in elements and
// elementsRead.
type stagingAudit struct {
	node     TopoNode
	fork     Fork
	ords     map[string]int
	given    map[string]int
	resolved map[string]int

	elements, elementsRead map[string]bool

	// items are the outs items the driver gives the instance, and itemsRead
	// those its resolution reads, each once per instance of its node
	// (itemAt).
	items, itemsRead map[string]bool
}

// itemAt names the outs item name of node's instance at f.
func itemAt(node, name string, f Fork) string {
	return node + " " + name + " at " + f.String()
}

// postedOuts are one instance's posted outs: its fork, its outputs' bundle
// dirs and their value records.
type postedOuts struct {
	fork           Fork
	fields, values []string
}

// postedPartner is one instance's partner element items of one output, by
// name, and its fork.
type postedPartner struct {
	items map[string]string
	fork  Fork
}

// elemItem is a fork element item, the fork it records, whether the entry
// fixed it, so a task gets it as a fork record, and whether it is the bare
// record of a fork (BareDir).
type elemItem struct {
	item  string
	el    Element
	entry bool
	bare  bool
}

func newStandIn(t *testing.T, mro string) *standIn {
	t.Helper()

	g, err := Load(mro, "", []string{filepath.Dir(mro)})
	if err != nil {
		t.Fatal(err)
	}

	return standInOf(t, g)
}

// standInOf runs g's invocation.
func standInOf(t *testing.T, g *Graph) *standIn {
	t.Helper()

	return &standIn{
		t: t, g: g, dir: t.TempDir(),
		fields: map[string][]string{}, values: map[string][]string{}, posted: map[string][]postedOuts{},
		elems: map[string]map[string]elemItem{}, partners: map[string][]postedPartner{},
	}
}

func (s *standIn) next(name string) string {
	s.seq++

	return filepath.Join(s.dir, strconv.Itoa(s.seq), name)
}

// collect indexes the fork element items the instance at fork posted into
// forks, <root>/<ordinal>/ dirs and their value records, the bare fork
// records beside them, and the partner element items and counts.
func (s *standIn) collect(forks string, entry bool, fork Fork) {
	s.t.Helper()

	items, err := filepath.Glob(filepath.Join(forks, "*", "*"))
	if err != nil {
		s.t.Fatal(err)
	}

	if raw, err := os.ReadFile(forkValues(forks)); err == nil {
		items = append(items, strings.Fields(string(raw))...)
	}

	partners := map[string]map[string]string{}

	for _, it := range items {
		path, _, _ := strings.Cut(it, ":")
		dir := filepath.Base(filepath.Dir(path))

		if root, ok := CountRoot(dir); ok {
			// The record that a row-fed root's output was posted is no count.
			if filepath.Base(path) != AbsentName {
				s.count(root, it)
			}

			continue
		}

		if _, rest, partner := strings.Cut(dir, "@"); partner && !strings.HasPrefix("@"+rest, someMembers) && !strings.HasSuffix(dir, BareDir("")) {
			if partners[dir] == nil {
				partners[dir] = map[string]string{}
			}

			partners[dir][filepath.Base(path)] = it

			continue
		}

		el := itemElement(s.t, s.g, it)
		if s.elems[dir] == nil {
			s.elems[dir] = map[string]elemItem{}
		}

		s.elems[dir][el.Fork.key()] = elemItem{item: it, el: el, entry: entry, bare: strings.HasSuffix(dir, BareDir(""))}
	}

	for dir, byName := range partners {
		s.partners[dir] = append(s.partners[dir], postedPartner{items: byName, fork: fork})
	}
}

// count indexes item, a count record of root's forks, as an instance of the
// counts' node (CountNode) at the fork it records.
func (s *standIn) count(root, item string) {
	s.t.Helper()

	var (
		rec countJSON
		out postedOuts
		err error
	)

	if filepath.IsAbs(item) {
		out.fields = []string{item}
		err = fileio.ReadJSON(filepath.Join(item, countFile), &rec)
	} else {
		var v valueJSON

		out.values = []string{item}
		_, v, err = decodeValue(item)
		rec = *v.Count
	}

	if err == nil {
		out.fork, err = s.g.decodeFork(rec.Outer)
	}

	if err != nil {
		s.t.Fatal(err)
	}

	s.posted[CountNode(root)] = append(s.posted[CountNode(root)], out)
}

// forks are root's forks as ELEMENTS gives them to node n: each with its
// element where n reads it, else without, or as its producer posted it
// where that is the other way alone; in a fixed order.
func (s *standIn) forks(n TopoNode, root string) []elemItem {
	dirs := []string{root, BareDir(root)}

	for _, d := range slices.Backward(ElementDirs(n.Elements, root)) {
		dirs = append(dirs, d)
	}

	all := map[string]elemItem{}
	for _, d := range dirs {
		maps.Copy(all, s.elems[d])
	}

	out := make([]elemItem, 0, len(all))
	for _, k := range slices.Sorted(maps.Keys(all)) {
		out = append(out, all[k])
	}

	return out
}

// read is the posted output bundles and value records of every instance of
// each node reads names: the named outputs, or all of them.
func (s *standIn) read(reads []Read) ([]string, []string) {
	var dirs, values []string

	for _, r := range reads {
		for _, d := range s.fields[r.Node] {
			if r.Fields == nil || slices.Contains(r.Fields, filepath.Base(d)) {
				dirs = append(dirs, d)
			}
		}

		for _, v := range s.values[r.Node] {
			if field, _, _ := strings.Cut(v, ":"); r.Fields == nil || slices.Contains(r.Fields, field) {
				values = append(values, v)
			}
		}
	}

	return dirs, values
}

// readAt is what the driver's READ, GATHER and NEEDS give the instance at
// fork, whose ordinal of each root ords holds, of each node reads names
// (internal/cgnf node.go read): the named outputs of every instance of it
// that agrees with fork on the roots they share and that one of the read's
// patterns matches (matches).
func (s *standIn) readAt(reads []Read, fork Fork, ords map[string]int) givenOuts {
	out := givenOuts{instances: map[string]int{}, items: map[string]bool{}}
	seen := map[string]bool{}

	for _, r := range reads {
		for _, p := range s.posted[r.Node] {
			if !agrees(p.fork, fork) || !slices.ContainsFunc(r.Patterns, func(rp ReadPattern) bool { return matches(rp, p.fork, fork, ords) }) && r.Patterns != nil {
				continue
			}

			if at := itemAt(r.Node, "", p.fork); !seen[at] {
				seen[at] = true
				out.instances[r.Node]++
			}

			for _, d := range p.fields {
				if r.Fields == nil || slices.Contains(r.Fields, filepath.Base(d)) {
					out.dirs = append(out.dirs, d)
				}
			}

			for _, v := range p.values {
				if field, _, _ := strings.Cut(v, ":"); r.Fields == nil || slices.Contains(r.Fields, field) {
					out.values = append(out.values, v)
				}
			}

			for _, name := range r.Fields {
				out.items[itemAt(r.Node, name, p.fork)] = true
			}
		}
	}

	return out
}

// givenOuts are the items of the outs the driver gives an instance, how
// many instances of each node they are of, and each item it asks of each
// (itemAt).
type givenOuts struct {
	dirs, values []string
	instances    map[string]int
	items        map[string]bool
}

// matches reports whether the pattern p gives the reader instance at fork,
// whose ordinal of each root ords holds, the upstream instance at up: the
// reader is at an ordinal of each root p limits it to, and up at the index
// fork has of each reader root p aligns one of up's roots with.
func matches(p ReadPattern, up, fork Fork, ords map[string]int) bool {
	for root, allowed := range p.When {
		if o, ok := ords[root]; !ok || !slices.Contains(allowed, o) {
			return false
		}
	}

	return alignedWith(up, fork, p.Align)
}

// alignedWith reports whether up, an upstream instance's fork, is at the
// index fork has of each reader root align pairs with one of up's roots.
func alignedWith(up, fork Fork, align map[string]string) bool {
	for _, p := range up {
		mine, ok := align[p.Root.Fqid]
		if !ok {
			continue
		}

		i := slices.IndexFunc(fork, func(q Part) bool { return q.Root.Fqid == mine })
		if i < 0 || !indexEqual(fork[i].Index, p.Index) {
			return false
		}
	}

	return true
}

// staged links items below one dir, as a task stages them, and returns it.
func (s *standIn) staged(items []string) string {
	s.t.Helper()

	in := s.next("in")
	if err := os.MkdirAll(in, fileio.DirPerm); err != nil {
		s.t.Fatal(err)
	}

	for i, item := range items {
		if err := os.Symlink(item, filepath.Join(in, "u"+strconv.Itoa(i))); err != nil {
			s.t.Fatal(err)
		}
	}

	return in
}

// instances are the fork elements of each instance of n: one per root, each
// agreeing with the parts the instance has on the roots before it.
func (s *standIn) instances(n TopoNode) [][]elemItem {
	type partial struct {
		fork  Fork
		elems []elemItem
	}

	cur := []partial{{}}

	for _, root := range n.Roots {
		var next []partial

		for _, p := range cur {
			for _, e := range s.forks(n, root) {
				if agrees(e.el.Fork, p.fork) {
					own := e.el.Fork[len(e.el.Fork)-1]
					next = append(next, partial{fork: append(slices.Clone(p.fork), own), elems: append(slices.Clone(p.elems), e)})
				}
			}
		}

		cur = next
	}

	out := make([][]elemItem, len(cur))
	for i, p := range cur {
		out[i] = p.elems
	}

	return out
}

// args resolves n's instance at elems and its args, as mre stage's args
// step does, and returns it and the spec it was resolved from.
func (s *standIn) args(n TopoNode, elems []elemItem) (Instance, ArgsSpec) {
	s.t.Helper()

	var recs []Element

	fork := make(Fork, 0, len(elems))
	ords := map[string]int{}

	for _, e := range elems {
		own := e.el.Fork[len(e.el.Fork)-1]
		fork = append(fork, own)
		ords[own.Root.Fqid] = e.el.Position
	}

	given := s.readAt(n.Reads, fork, ords)
	items := given.dirs

	elements := map[string]bool{}

	for _, z := range n.Zips {
		got := s.partner(z, fork, ords)
		items = append(items, got...)
		elements[Elements{Of: z.name()}.Dir()] = len(got) > 0
	}

	for x, e := range elems {
		if !e.entry {
			items = append(items, e.item)
			elements[n.Roots[x]] = !e.bare

			continue
		}

		raw, err := os.ReadFile(filepath.Join(e.item, elementFile))
		if err != nil {
			s.t.Fatal(err)
		}

		el, err := s.g.DecodeElement(base64.StdEncoding.EncodeToString(raw))
		if err != nil {
			s.t.Fatal(err)
		}

		recs = append(recs, el)
	}

	dirs, elemValues := staging(items)
	spec := ArgsSpec{Node: n.Fqid, In: []string{s.staged(dirs)}, Values: append(given.values, elemValues...), Forks: recs, Out: s.next("args")}

	in, _, err := s.g.WriteArgs(spec)
	if err != nil {
		s.t.Fatalf("args of %s: %v", n.Fqid, err)
	}

	if s.audit != nil && !in.Disabled {
		resolved, read := s.resolvedReads(spec)
		s.audit(stagingAudit{
			node: n, fork: fork, ords: ords, given: given.instances, resolved: resolved,
			elements: elements, elementsRead: read.elements, items: given.items, itemsRead: read.items,
		})
	}

	return in, spec
}

// recordingStore records the instances whose outs, and counts, a
// resolution reads, the items of those outs (itemAt), and the roots and
// partner dirs it reads an element of.
type recordingStore struct {
	*stagedStore

	read     map[string]map[string]bool
	items    map[string]bool
	elements map[string]bool
}

func (r *recordingStore) record(node string, f Fork) {
	if r.read[node] == nil {
		r.read[node] = map[string]bool{}
	}

	r.read[node][f.key()] = true
}

func (r *recordingStore) outs(st *syntax.CallGraphStage, f Fork, path string, t syntax.Type) (core.LazyArgumentMap, error) {
	r.record(st.Fqid, f)

	items, err := r.g.itemsOf(st, path, t)
	for _, it := range items {
		r.items[itemAt(st.Fqid, it.name, f)] = true
	}

	if err != nil {
		return nil, err
	}

	return r.stagedStore.outs(st, f, path, t)
}

func (r *recordingStore) count(root *syntax.CallGraphStage, outer Fork) ([]syntax.CollectionIndex, bool) {
	r.record(CountNode(root.Fqid), outer)

	return r.stagedStore.count(root, outer)
}

func (r *recordingStore) element(root *syntax.CallGraphStage, f Fork) (json.RawMessage, bool, error) {
	r.elements[root.Fqid] = true

	return r.stagedStore.element(root, f)
}

func (r *recordingStore) partner(root *syntax.CallGraphStage, ref *syntax.RefExp, path []syntax.CollectionIndex) (json.RawMessage, bool, error) {
	r.elements[PartnerDir(root.Fqid, ref.Id, ref.OutputId, len(path)-1)] = true

	return r.stagedStore.partner(root, ref, path)
}

// resolvedReads resolves the instance spec stages as WriteArgs does, its
// disabled state and then its args, and returns how many instances of each
// node it read the outs of, and what it read of them.
func (s *standIn) resolvedReads(spec ArgsSpec) (map[string]int, *recordingStore) {
	s.t.Helper()

	st, err := s.g.Stage(spec.Node)
	if err != nil {
		s.t.Fatal(err)
	}

	staged, err := s.g.stage(spec.In, spec.Values, spec.Refs, spec.Forks...)
	if err != nil {
		s.t.Fatal(err)
	}

	fork, lens, err := instanceFork(st, staged)
	if err != nil {
		s.t.Fatal(err)
	}

	rec := &recordingStore{stagedStore: staged, read: map[string]map[string]bool{}, items: map[string]bool{}, elements: map[string]bool{}}
	r := &resolver{g: s.g, st: rec}

	if off, err := r.disabled(st, fork, lens); err == nil && !off {
		if _, _, err := r.args(st, fork); err != nil {
			s.t.Fatalf("args of %s: %v", spec.Node, err)
		}
	}

	out := map[string]int{}
	for node, forks := range rec.read {
		out[node] = len(forks)
	}

	return out, rec
}

// partner is what the driver gives of z to the instance at fork: the
// partner element at its fork's index tokens, posted by the instance of
// z.Node agreeing with it, or that instance's absent record of the innermost
// row on the way to it; nothing when no enabled instance posted one.
func (s *standIn) partner(z Zip, fork Fork, ords map[string]int) []string {
	path := make([]syntax.CollectionIndex, 0, len(z.Path()))

	for _, root := range z.Path() {
		at := slices.IndexFunc(fork, func(p Part) bool { return p.Root.Fqid == root })
		if at < 0 {
			s.t.Fatalf("an instance zipping %s has no fork of %s", z.Dir(), root)
		}

		path = append(path, fork[at].Index)
	}

	if z.Patterns != nil && !slices.ContainsFunc(z.Patterns, func(p ReadPattern) bool { return matches(p, nil, fork, ords) }) {
		return nil
	}

	i := slices.IndexFunc(z.Dirs(), func(d string) bool { return s.partners[d] != nil })
	if i < 0 {
		return nil
	}

	for _, p := range s.partners[z.Dirs()[i]] {
		if !agrees(p.fork, fork) {
			continue
		}

		if at, ok := p.items[tokens(path)]; ok {
			return []string{at}
		}

		for n := range slices.Backward(path) {
			if at, ok := p.items[absentName(path[:n])]; ok {
				return []string{at}
			}
		}

		s.t.Fatalf("%s at %s has no absent record", z.Dir(), fork)
	}

	return nil
}

// standInOuts are type-correct outs for every output of node's stage.
func (s *standIn) standInOuts(node string) json.RawMessage {
	s.t.Helper()

	st, err := s.g.Stage(node)
	if err != nil {
		s.t.Fatal(err)
	}

	var fields []string

	if ps := st.Callable().GetOutParams(); ps != nil {
		for _, p := range ps.List {
			fields = append(fields, strconv.Quote(p.GetId())+":"+string(witnessValue(s.g.types.Get(p.GetTname()), s.g.types, witnessWidth, false)))
		}
	}

	return json.RawMessage("{" + strings.Join(fields, ",") + "}")
}

// node runs every instance of n, returning how many ran enabled.
func (s *standIn) node(n TopoNode) int {
	s.t.Helper()

	ran := 0

	for _, elems := range s.instances(n) {
		in, args := s.args(n, elems)
		if in.Disabled {
			continue
		}

		var outs core.LazyArgumentMap
		if err := json.Unmarshal(s.standInOuts(n.Fqid), &outs); err != nil {
			s.t.Fatal(err)
		}

		spec := PostSpec{Instance: in, Outs: outs, Args: args, Forks: s.next("forks"), Fields: s.next("fields"), Values: s.next("values"), Gates: s.next("gates")}
		spec.ForkValues, spec.ForkRefs, spec.FieldRefs = forkValues(spec.Forks), s.next("fork_refs"), s.next("outs_refs")
		if err := s.g.Post(spec); err != nil {
			s.t.Fatalf("post %s: %v", n.Fqid, err)
		}

		fields, err := filepath.Glob(filepath.Join(spec.Fields, "*"))
		if err != nil {
			s.t.Fatal(err)
		}

		values, err := os.ReadFile(spec.Values)
		if err != nil {
			s.t.Fatal(err)
		}

		s.fields[n.Fqid] = append(s.fields[n.Fqid], fields...)
		s.values[n.Fqid] = append(s.values[n.Fqid], strings.Fields(string(values))...)
		s.posted[n.Fqid] = append(s.posted[n.Fqid], postedOuts{fork: in.Fork, fields: fields, values: strings.Fields(string(values))})
		s.collect(spec.Forks, false, in.Fork)
		ran++
	}

	return ran
}

// stages runs every instance of every node, returning the spec of the
// pipeline outs task and how many instances ran enabled.
func (s *standIn) stages() (OutsSpec, int) {
	s.t.Helper()

	topo, err := s.g.Topology()
	if err != nil {
		s.t.Fatal(err)
	}

	entry := s.next("entry")
	if err := s.g.PostEntry(entry); err != nil {
		s.t.Fatal(err)
	}

	s.collect(entry, true, nil)

	ran := 0
	for _, n := range topo.Nodes {
		ran += s.node(n)
	}

	dirs, values := s.read(topo.Outs)

	return OutsSpec{
		In: []string{s.staged(dirs)}, Values: values,
		Work: s.next("work"), Manifest: s.next("publish.json"), OutsJSON: s.next("pipeline_outs.json"),
	}, ran
}

// requirePanic fails t unless f panics with a value whose text contains want.
func requirePanic(t *testing.T, want string, f func()) {
	t.Helper()

	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("no panic, want one containing %q", want)
		}

		if got := fmt.Sprint(r); !strings.Contains(got, want) {
			t.Fatalf("panic %q, want one containing %q", got, want)
		}
	}()

	f()
}

// TestWriteOutsOfATopLevelMapCall (#565): a top-level map call's outs are
// its pipeline's outs per fork, an array of them over an array split and a
// map of them over a map split, as mrp's PostProcess reads and writes them
// (core/post_process.go postProcess). The stand-in names a note file no
// stage wrote, which PostProcess nulls.
func TestWriteOutsOfATopLevelMapCall(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "map_call_entry")
	fork := map[string]any{"note": nil, "y": 0.0}
	cases := map[string]any{
		"pipeline.mro":     []any{fork, fork, fork},
		"override_map.mro": map[string]any{"q": fork, "r": fork},
	}

	for mro, want := range cases {
		s := newStandIn(t, filepath.Join(dir, mro))

		out, _ := s.stages()
		if err := s.g.WriteOuts(out); err != nil {
			t.Fatalf("%s: pipeline outs: %v", mro, err)
		}

		var got any

		raw, err := os.ReadFile(out.OutsJSON)
		if err == nil {
			err = json.Unmarshal(raw, &got)
		}

		if err != nil {
			t.Fatal(err)
		}

		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("%s: pipeline_outs.json (-mrp +got):\n%s", mro, d)
		}
	}
}

// TestWriteOutsPublishesEmptyForkDirs (#664): mrp's PostProcess makes each
// fork's outs/<key>/ of a top-level map call whose outs have a file-kind
// param before it reads the fork's values (core/post_process.go
// processStructOuts), so a fork that publishes no file publishes its empty
// dir, over a map and an array, for a file inside a struct and for a
// disabled stage. Outs with no file-kind param make none. The stand-ins
// name files no stage wrote, which PostProcess nulls.
func TestWriteOutsPublishesEmptyForkDirs(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "map_call_null_file")
	cases := map[string][]string{
		"pipeline.mro": {"a", "b"},
		"array.mro":    {"0", "1"},
		"struct.mro":   {"a", "b"},
		"disabled.mro": {"a", "b"},
		"nofile.mro":   nil,
	}

	for mro, keys := range cases {
		t.Run(mro, func(t *testing.T) {
			s := newStandIn(t, filepath.Join(dir, mro))

			out, _ := s.stages()
			if err := s.g.WriteOuts(out); err != nil {
				t.Fatalf("pipeline outs: %v", err)
			}

			manifest := make([]published, 0, len(keys))
			tree := map[string]string{}

			for i, k := range keys {
				manifest = append(manifest, published{Path: k, Source: fmt.Sprintf("external/%d/%s", i+1, k), Local: true, Dir: true})
				tree[k+"/"] = ""
			}

			if d := cmp.Diff(manifest, readManifest(t, out.Manifest)); d != "" {
				t.Errorf("published tree's entries (-want +got):\n%s", d)
			}

			results := filepath.Join(s.dir, "results")
			if err := os.MkdirAll(results, 0o755); err != nil {
				t.Fatal(err)
			}

			publishManifest(t, out.Manifest, results, func(src string) string { return src })

			if d := cmp.Diff(tree, publishedFiles(t, results)); d != "" {
				t.Errorf("published tree (-mrp +got):\n%s", d)
			}
		})
	}
}

// TestStandInRunOfEveryFixture runs every fixture's call graph end to end
// on stand-in outs: every instance's _args resolve from what its task
// stages, every enabled one posts its outs and fork elements, and the
// pipeline outs resolve from the outs they read and publish, or panic as
// Martian's pipestance does under mrp.
func TestStandInRunOfEveryFixture(t *testing.T) {
	skipped := standInSkipped()
	panics := map[string]string{
		"nested_empty_forks": "index out of range",
	}
	ran := 0

	for _, e := range sweepEntries(t) {
		if _, skip := skipped[e.name]; skip {
			continue
		}

		t.Run(e.label, func(t *testing.T) {
			g, err := Load(e.mro, "", e.mroPath)
			if err != nil {
				t.Fatal(err)
			}

			s := standInOf(t, g)

			out, n := s.stages()
			ran += n

			if want, ok := panics[e.name]; ok {
				requirePanic(t, want, func() { _ = s.g.WriteOuts(out) })

				return
			}

			if err := s.g.WriteOuts(out); err != nil {
				t.Fatalf("pipeline outs: %v", err)
			}
		})
	}

	if ran < 500 {
		t.Errorf("%d instances ran, want every fixture's", ran)
	}
}
