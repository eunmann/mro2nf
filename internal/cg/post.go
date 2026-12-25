package cg

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/eunmann/mro2nf/internal/mrcore"
	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/core"
	"github.com/martian-lang/martian/martian/syntax"
)

// minOrdinalWidth is the least digit count of a fork element's ordinal name.
const minOrdinalWidth = 4

var (
	errInvalidOuts = mrcore.ErrInvalidOuts
	errPostDirs    = errors.New("a post writes its outs into a Fields dir, a Values file and a FieldRefs file, " +
		"and the elements it feeds into a Forks dir, a ForkValues file and a ForkRefs file")
)

// PostSpec is one finished stage instance a task posts.
type PostSpec struct {
	// Instance is the finished instance, and Outs its stage's outs, as its
	// last job wrote them: each file leaf names the file where the job
	// wrote it or was given it.
	Instance Instance
	Outs     core.LazyArgumentMap
	// Args is what the instance's args were resolved from, what its task
	// staged. Of it the post reads only the outs of the nodes a disable
	// gate reads that mrp evaluates expanding the forks of a root this
	// stage feeds (postGates).
	Args ArgsSpec
	// Opts are how the post treats the files the outs name: confined as the
	// job's own (Confine), and those under the run's read-only roots named
	// as the paths they are (Roots).
	Opts shim.Opts
	// Staged are the dirs the task staged: a file the outs name that is a
	// whole leaf of a bundle in one, its producer's, the post names by
	// reference rather than copying it (shim.WriteItem), so its readers
	// stage it from where its producer wrote it.
	Staged shim.Staged
	// Forks is the dir that receives <root>/<ordinal>/ fork elements and
	// <partner dir>/<index token>/ partner elements, but for those carried
	// as values, whose records ForkValues receives, space-separated (item).
	// ForkRefs receives the references of their bundles (shim.RefRecords).
	Forks, ForkValues, ForkRefs string
	// Fields is the dir that receives one stamped bundle per outs item, an
	// output or the member of one a reader reads (postedItems), named by it,
	// so a consumer stages only the files of what it reads, but for the
	// items carried as values, whose records Values receives,
	// space-separated (valueRecord). FieldRefs receives the references of
	// the bundles (shim.RefRecords).
	Fields, Values, FieldRefs string
	// Gates, when set, is the file that receives the nodes this instance's
	// outs disable at its fork (Gates).
	Gates string
}

// Post checks the instance's outs as mrp does, and writes the outs item
// by item, then each fork of every root this stage feeds and each element
// of every output a partner reads as a dir under Forks or as a value
// record in ForkValues (item), plus each such output's absent record as a
// value record, and, when asked, the gates the outs set. An element names
// a file its outs bundles hold by reference to the bundle it lies in.
func (g *Graph) Post(spec PostSpec) error {
	if slices.Contains([]string{spec.Fields, spec.Values, spec.FieldRefs, spec.Forks, spec.ForkValues, spec.ForkRefs}, "") {
		return errPostDirs
	}

	s, err := g.posting(spec)
	if err != nil {
		return err
	}

	staged, err := g.writeFields(s, spec)
	if err != nil {
		return err
	}

	if err := g.writeForks(spec, s, staged); err != nil {
		return err
	}

	if spec.Gates != "" {
		return g.writeGates(spec.Instance, s, spec.Gates)
	}

	return nil
}

// posting is the store of the posted instance's outs, checked as mrp
// checks them, and of the outs of its gates' nodes its task staged
// (postGates).
func (g *Graph) posting(spec PostSpec) (*stagedStore, error) {
	in := spec.Instance

	st, err := g.Stage(in.Node)
	if err != nil {
		return nil, err
	}

	s, err := g.stage(nil, nil, shim.Refs{})
	if err != nil {
		return nil, err
	}

	s.addOuts(in, spec.Outs)

	if err := g.addGateOuts(s, spec); err != nil {
		return nil, err
	}

	r := &resolver{g: g, st: s}
	if err := r.verifyOutput(st, in.Fork); err != nil {
		return nil, err
	}

	return s, nil
}

// postGates are the nodes, other than node, a disable gate reads that mrp
// evaluates expanding the forks of a root node feeds (core/fork.go:1467,
// 1541 getDisabledSource). A count drops such a gate from the stages
// fixing the forks only where it disables node too (countWalk.exp), so
// node's task stages the gate's outs to resolve node's own.
func (g *Graph) postGates(node string) []string {
	var out []string

	for _, root := range g.fedBy(node) {
		for _, gate := range g.rootCount(root).gates {
			out = union(out, refIDs(gate))
		}
	}

	return slices.DeleteFunc(out, func(id string) bool { return id == node })
}

// addGateOuts adds to s each instance of a postGates node whose outs the
// task staged (spec.Args).
func (g *Graph) addGateOuts(s *stagedStore, spec PostSpec) error {
	nodes := g.postGates(spec.Instance.Node)
	if len(nodes) == 0 {
		return nil
	}

	up, err := g.stage(spec.Args.In, spec.Args.Values, spec.Args.Refs)
	if err != nil {
		return fmt.Errorf("post gates: %w", err)
	}

	for _, id := range nodes {
		s.addAll(up, id)
	}

	return nil
}

// writeForks writes the posted instance's fork and partner elements, each
// file of a bundle in staged, the outs bundles under spec's Fields among
// them, named by reference.
func (g *Graph) writeForks(spec PostSpec, s *stagedStore, staged shim.Staged) error {
	var recs, refs []string

	w := forkWriter{r: &resolver{g: g, st: s}, node: spec.Instance.Node, dir: spec.Forks, tbl: g.Table(), opts: spec.Opts, staged: staged, values: true, recs: &recs, refs: &refs, rows: map[string]indexed{}}
	if err := w.posted(spec.Instance); err != nil {
		return err
	}

	if err := fileio.Write(spec.ForkValues, []byte(strings.Join(recs, " "))); err != nil {
		return fmt.Errorf("post forks: %w", err)
	}

	if err := fileio.Write(spec.ForkRefs, []byte(shim.JoinRefs(refs))); err != nil {
		return fmt.Errorf("post forks: %w", err)
	}

	return nil
}

// posted writes the forks of every root the posting instance's stage feeds,
// and its partner elements.
func (w forkWriter) posted(in Instance) error {
	for _, root := range w.r.g.writtenBy(in.Node) {
		if err := w.root(root, counted{fork: in.Fork, lens: in.Lens}); err != nil {
			return err
		}
	}

	return w.writePartners(in.Node, in.Fork)
}

// PostEntry writes the fork records no stage's outs fix (planned), as the
// outs of the invocation's entry: the fork transport of a forked instance is
// a fork element whichever node fixes its forks. The elements carry no
// value, since such a split's collection is in the call graph.
func (g *Graph) PostEntry(forks string) error {
	w := forkWriter{r: &resolver{g: g, st: emptyStore{}}, dir: forks}

	for _, root := range g.sortedRoots() {
		if _, plan := g.writers(root); !plan {
			continue
		}

		if err := w.root(root, counted{}); err != nil {
			return err
		}
	}

	return nil
}

func (g *Graph) sortedRoots() []*syntax.CallGraphStage {
	keys := slices.Sorted(maps.Keys(g.roots))
	out := make([]*syntax.CallGraphStage, len(keys))

	for i, k := range keys {
		out[i] = g.roots[k]
	}

	return out
}

// verifyOutput checks st's outs at fork as mrp checks a finished stage's
// (mrcore VerifyOutput): an error fails the stage, and an alarm is dropped,
// as at mrp's default enforcement level. mrp's --strict mode is not
// supported.
func (r *resolver) verifyOutput(st *syntax.CallGraphStage, fork Fork) error {
	outs, err := r.st.outs(st, fork, "", nil)
	if err != nil {
		return err
	}

	if err := r.core().VerifyOutput(st.Fqid, coreFork(fork), outs); err != nil {
		return fmt.Errorf("verify outs at fork %s: %w", fork, err)
	}

	return nil
}

// forkWriter writes a root's forks as <dir>/<root>/<name>/, one per fork
// in mrp's order (core/fork.go:1657 expandForkFromObj). The name is the
// fork's ordinal, zero-padded so names sort in that order, after the
// ordinals of any outer parts the producer does not fix, joined by dots.
// Of a root several write, it writes those of node (Graph.writes), "" for
// PLAN. Without values, each is a dir of its fork record. With values, each
// that a node reads the fork's element of the source collection from
// carries it too, and is written as its readers get it (item), a dir, whose
// files opts treats, those of staged named by reference in refs
// (shim.RefRecords), or one of recs. Rows are the rows of the source
// collections decoded so far (row).
type forkWriter struct {
	r      *resolver
	node   string
	dir    string
	tbl    *types.Table
	opts   shim.Opts
	staged shim.Staged
	values bool
	recs   *[]string
	refs   *[]string
	rows   map[string]indexed
}

// counted is a fork and the fork count of each of its parts.
type counted struct {
	fork Fork
	lens []int
}

func (c counted) with(p Part, n int) counted {
	return counted{fork: c.fork.with(p), lens: append(slices.Clip(c.lens), n)}
}

// root writes root's forks under the parts of fixed, the posting instance.
func (w forkWriter) root(root *syntax.CallGraphStage, fixed counted) error {
	if src, ok := w.r.g.rowFed[root.Fqid]; ok {
		return w.rowForks(root, src, fixed)
	}

	dir := filepath.Join(w.dir, root.Fqid)
	if err := os.MkdirAll(dir, fileio.DirPerm); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}

	return w.level(root, fixed, counted{}, w.r.g.outerRoots(root), nil)
}

// level enumerates root's outer parts one root at a time: a part the
// posting instance's fork fixes, or every index of an outer root, from the
// call graph and what the task staged. Under a prefix where another stage
// fixes the next outer root's forks, that stage or a later one writes
// root's, but for those the writer's own outs fix, which it fails on.
func (w forkWriter) level(root *syntax.CallGraphStage, fixed, prefix counted, rest syntax.ForkRootList, names []string) error {
	if len(rest) == 0 {
		return w.elements(root, fixed.fork, prefix, names)
	}

	o := rest[0]

	if i, ok := fixed.fork.rootPos(o); ok {
		return w.level(root, fixed, prefix.with(Part{Root: o, Index: fixed.fork[i].Index}, fixed.lens[i]), rest[1:], names)
	}

	if len(w.r.g.countAt(o, prefix.fork.indexMap()).stages) > 0 && !w.fixes(o, fixed.fork, prefix.fork) && !w.fixes(root, fixed.fork, prefix.fork) {
		return nil
	}

	idx, err := w.r.sourceIndices(o, prefix.fork)
	if err != nil {
		return fmt.Errorf("forks of %s: %w", o.Fqid, err)
	}

	for i, ix := range idx {
		next := prefix.with(Part{Root: o, Index: ix}, len(idx))
		if err := w.level(root, fixed, next, rest[1:], append(slices.Clip(names), ordinal(i, len(idx)))); err != nil {
			return err
		}
	}

	return nil
}

// fixes reports whether the outs of w's node at the fork own, the posting
// instance's, fix root's forks under prefix, or some fork's of it. Of a gated
// root, the instance another fork's row is the outs of writes that row's
// (siblingRow); of one no gate can disable, which mrp fails on, w fails
// reading it. Where only a gate about the forks reads w's node, the instance
// it takes the flag of writes them.
func (w forkWriter) fixes(root *syntax.CallGraphStage, own, prefix Fork) bool {
	c := w.r.g.countAt(root, prefix.indexMap())
	if !slices.Contains(c.stages, w.node) {
		return false
	}

	row, flag := false, false

	for _, r := range c.reads {
		if r.ref.Id != w.node {
			continue
		}

		if own.within(prefix, r.ref.Forks) {
			return true
		}

		row, flag = row || !r.gate, flag || r.gate
	}

	if row {
		return len(root.Disabled()) == 0
	}

	return !flag
}

// siblingRow is the stage output root's forks under outer come from where
// Martian names it at one fork of a map call root's forks do not vary with,
// `split self.row` where row is an element of what a map call of several
// forks returned, and nil for any other. mrp matches every fork of the stage
// to it (core/fork.go:1564 expandForkFromRef, getUnmatchedForkParts), so it
// runs the call only where a gate disables it, whose forks it does not
// expand (core/fork.go:1385 expandForkPart).
func (g *Graph) siblingRow(root *syntax.CallGraphStage, outer Fork) *syntax.RefExp {
	for _, r := range g.countAt(root, outer.indexMap()).reads {
		if st, ok := g.stages[r.ref.Id]; ok && !r.gate && slices.ContainsFunc(st.ForkRoots(), func(over *syntax.CallGraphStage) bool {
			ix := r.ref.Forks[over.Call()]
			_, varies := outer.part(over.Call())

			return !varies && ix != nil && ix.IndexSource() == nil && over.Split() != nil && knownForks(over.Split().Source) > 1
		}) {
			return r.ref
		}
	}

	return nil
}

// knownForks is the number of forks of a map call over src, 0 where the call
// graph does not fix it.
func knownForks(src syntax.MapCallSource) int {
	if !src.KnownLength() {
		return 0
	}

	return max(src.ArrayLength(), len(src.Keys()))
}

// resolvable fails for a root that runs over the forks of another map call
// (rootCount.borrowed) with no gate to disable it, whose outs would be lost,
// and for one whose forks another gate decides (over), which leaves it none
// though its own does not disable it, where mrp fails.
func (g *Graph) resolvable(root *syntax.CallGraphStage) error {
	c := g.rootCount(root)
	if c.borrowed != nil && (len(root.Disabled()) == 0 || len(c.over) > 0) {
		return borrowedForks(root, c.borrowed)
	}

	return nil
}

func borrowedForks(root, from *syntax.CallGraphStage) error {
	return fmt.Errorf("%w: %s maps over what %s returns, whose forks mrp takes for its own, losing what %s returns; call both in one sub-pipeline and map that, over a collection one stage returns",
		ErrShapeUnsupported, root.Fqid, from.Fqid, root.Fqid)
}

// expandable fails where mrp cannot expand the forks of a call the instance
// of st at fork is under (siblingRow), or find them again
// (rootCount.borrowed).
func (g *Graph) expandable(st *syntax.CallGraphStage, fork Fork) error {
	for _, root := range st.ForkRoots() {
		if b := g.rootCount(root).borrowed; b != nil {
			return borrowedForks(root, b)
		}

		outer, ok := fork.restrict(g.outerRoots(root))
		if !ok {
			continue
		}

		if ref := g.siblingRow(root, outer); ref != nil {
			return fmt.Errorf("%w: %s maps over a row %s.%s holds at one fork of another map call, whose forks mrp cannot resolve unless a gate disables it", errShape, root.Fqid, ref.Id, ref.OutputId)
		}
	}

	return nil
}

func (w forkWriter) elements(root *syntax.CallGraphStage, fixed Fork, outerAt counted, names []string) error {
	outer := outerAt.fork
	if !w.r.g.writes(w.node, root, outer) {
		return nil
	}

	if slices.Contains(w.r.g.countAt(root, outer.indexMap()).stages, w.node) && !w.fixes(root, fixed, outer) {
		return nil
	}

	c, source, idx, err := w.expand(root, outer)
	if err != nil {
		return fmt.Errorf("forks of %s: %w", root.Fqid, err)
	}

	if len(idx) > 0 {
		if err := w.r.g.resolvable(root); err != nil {
			return err
		}
	}

	el := elementWriter{forkWriter: w, root: root.Fqid}
	if reads := w.r.g.own.reads[root.Fqid]; source != nil && len(reads) > 0 {
		el.source = &c

		if el.as, err = w.r.g.elementsAs(source.ref, len(source.outer), reads); err != nil {
			return err
		}
	}

	for i, ix := range idx {
		at := outerAt.with(Part{Root: root, Index: ix}, len(idx))
		if err := el.write(elementName(names, i, len(idx), ix), ix, Element{Fork: at.fork, Lens: at.lens, Position: i}); err != nil {
			return fmt.Errorf("fork %d of %s: %w", i, root.Fqid, err)
		}
	}

	if !w.values {
		return nil
	}

	return w.count(root, outer, names, idx)
}

// expand is root's fork indices under outer, with the collection they index
// and its output where the posted outs hold both (source).
func (w forkWriter) expand(root *syntax.CallGraphStage, outer Fork) (indexed, *splitSource, []syntax.CollectionIndex, error) {
	if w.values {
		c, source, err := w.source(root, outer)
		if err != nil {
			return indexed{}, nil, nil, w.r.unexpanded(root, outer, err)
		}

		if source != nil {
			return c, source, c.indices, nil
		}
	}

	idx, err := w.r.sourceIndices(root, outer)

	return indexed{}, nil, idx, err
}

// elementWriter writes the fork elements of root under one fork of its
// outer roots. Their values are those of source, written as each of as, where
// a node reads them and the posting instance's outs hold them.
type elementWriter struct {
	forkWriter

	root   string
	source *indexed
	as     []elementAs
}

// BareDir names the dir of root's fork records without their elements,
// which the nodes forked on root that do not read them get: an element can
// be a row of files each of the row's own forks would stage.
func BareDir(root string) string { return root + "@fork" }

// write writes the fork el at ix as its readers get it, named name: with
// its element of the source, without it (BareDir), or both.
func (w elementWriter) write(name string, ix syntax.CollectionIndex, el Element) error {
	rec := el.encode()

	if !w.values {
		if err := fileio.WriteJSON(filepath.Join(w.dir, w.root, name, elementFile), rec); err != nil {
			return fmt.Errorf("write fork record: %w", err)
		}

		return nil
	}

	if w.source == nil || w.r.g.own.bare[w.root] {
		if err := w.record(BareDir(w.root)+"/"+name, valueJSON{Fork: &rec, Bare: true}); err != nil {
			return err
		}
	}

	if w.source == nil {
		return nil
	}

	v, err := w.source.at(ix)
	if err != nil {
		return err
	}

	return w.items(w.as, name, v, valueJSON{Fork: &rec})
}

// item writes raw, an element of type typ that rec names, as a reader gets
// it: a value record named <sub>/<name> when the post carries it as a value
// (small), its readers reading no file of it, or else the dir
// <sub>/<name>/ below the writer's, which holds it as a bundle (bundle),
// and rec's record of it. It reports whether it wrote a bundle.
func (w forkWriter) item(sub, name string, raw json.RawMessage, typ elementType, rec valueJSON) (bool, error) {
	v, err := types.DecodeJSON(raw)
	if err != nil {
		return false, fmt.Errorf("decode element: %w", err)
	}

	if typ.paths != nil {
		v = w.tbl.Take(v, typ.declared, typ.paths)
	}

	reads, err := w.r.g.leaves(raw, v, typ)
	if err != nil {
		return false, err
	}

	if reads == nil {
		val, ok, err := small(v)
		if err != nil {
			return false, err
		}

		if ok {
			rec.Value = val

			return false, w.record(sub+"/"+name, rec)
		}

		reads = func(string) bool { return false }
	}

	dir := filepath.Join(w.dir, sub, name)
	if err := w.bundle(dir, v, typ, reads); err != nil {
		return false, err
	}

	file, r := rec.elementRecord()
	if err := fileio.WriteJSON(filepath.Join(dir, file), r); err != nil {
		return false, fmt.Errorf("write element %s: %w", dir, err)
	}

	return true, nil
}

// record adds rec, named name, to the post's value records.
func (w forkWriter) record(name string, rec valueJSON) error {
	text, err := encodeValue(name, rec)
	if err != nil {
		return err
	}

	*w.recs = append(*w.recs, text)

	return nil
}

// source is root's collection under outer, as core expands a fork from a
// stage's outs (core/fork.go:1582-1657), when it is the posting producer's
// own output, or a row of it (ownSource), and that output: its elements are
// what the post writes. It is nil for any other source, whose forks the
// post writes as records only, and for a row the output lacks, which core's
// expansion fails on.
func (w forkWriter) source(root *syntax.CallGraphStage, outer Fork) (indexed, *splitSource, error) {
	src, own, err := w.r.ownSource(root, outer)
	if err != nil || !own {
		return indexed{}, nil, err
	}

	over := make(Fork, len(src.outer))

	for i, call := range src.outer {
		p, ok := outer.part(call)
		if !ok {
			return indexed{}, nil, nil
		}

		over[i] = p
	}

	c, held, err := w.row(refAt{src.ref, outer}, over, root)
	if err != nil || !held {
		return indexed{}, nil, err
	}

	return c, &src, nil
}

// refAt is a reference to a stage output as a fork reads it.
type refAt struct {
	ref  *syntax.RefExp
	fork Fork
}

// row is the row of o's output at the indices of over, the outermost
// collection's first, which root's forks split, and false for one the
// output lacks. Each row is decoded once: a post writing the forks under
// every fork of an outer root would otherwise decode the output at each.
func (w forkWriter) row(o refAt, over Fork, root *syntax.CallGraphStage) (indexed, bool, error) {
	up, err := w.r.g.Stage(o.ref.Id)
	if err != nil {
		return indexed{}, false, err
	}

	from, err := o.fork.project(up.ForkRoots(), o.ref.Forks)
	if err != nil {
		return indexed{}, false, fmt.Errorf("ref %s.%s: %w", o.ref.Id, o.ref.OutputId, err)
	}

	key := strings.Join([]string{root.Fqid, o.ref.Id + "." + o.ref.OutputId, from.key(), over.key()}, "\x00")
	if c, ok := w.rows[key]; ok {
		return c, true, nil
	}

	v, held, err := w.rowValue(o, over)
	if err != nil || !held {
		return indexed{}, false, err
	}

	c, err := indexedOf(v, root.Split().Source.CallMode())
	if err != nil {
		return indexed{}, false, err
	}

	w.rows[key] = c

	return c, true, nil
}

// rowValue is what row decodes: o's output, or its row's element at the
// last index of over.
func (w forkWriter) rowValue(o refAt, over Fork) (json.Marshaler, bool, error) {
	if len(over) == 0 {
		v, err := w.r.resolveRef(o.ref, nil, o.fork)

		return v, err == nil, err
	}

	last := over[len(over)-1]

	c, held, err := w.row(o, over[:len(over)-1], last.Root)
	if err != nil || !held || c.null {
		return nil, false, err
	}

	v, err := c.at(last.Index)
	if errors.Is(err, errNoElement) {
		return nil, false, nil
	}

	return v, err == nil, err
}

// elementName names fork i of n at ix under the outer ordinals names. A map
// key's fork also carries its IndexToken after an @, which the driver
// matches a partner element by (partner); an array fork's is its ordinal.
func elementName(names []string, i, n int, ix syntax.CollectionIndex) string {
	name := strings.Join(append(slices.Clip(names), ordinal(i, n)), ".")
	if ix.Mode() == syntax.ModeMapCall {
		name += "@" + IndexToken(ix)
	}

	return name
}

func ordinal(i, n int) string {
	return fmt.Sprintf("%0*d", max(minOrdinalWidth, len(strconv.Itoa(n-1))), i)
}
