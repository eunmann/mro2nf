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
	// Fields is the dir that receives one stamped bundle per output, named
	// by it, so a consumer stages only the outputs it reads, but for the
	// outputs carried as values, whose records Values receives,
	// space-separated (valueRecord). FieldRefs receives the references of
	// the bundles (shim.RefRecords).
	Fields, Values, FieldRefs string
	// Gates, when set, is the file that receives the nodes this instance's
	// outs disable at its fork (Gates).
	Gates string
}

// Post checks the instance's outs as mrp does, and writes the outs field
// by field, then each fork of every root this stage feeds and each element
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

	if err := g.writeFields(spec.Instance, s, spec); err != nil {
		return err
	}

	if err := g.writeForks(spec, s); err != nil {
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
		st, err := g.Stage(id)
		if err != nil {
			return err
		}

		for _, f := range up.forks[id] {
			outs, err := up.outs(st, f)
			if err != nil {
				return fmt.Errorf("post gates: %w", err)
			}

			s.addOuts(Instance{Node: id, Fork: f}, outs)
		}
	}

	return nil
}

// writeForks writes the posted instance's fork and partner elements, each
// file the outs bundles under spec's Fields hold named by reference.
func (g *Graph) writeForks(spec PostSpec, s *stagedStore) error {
	staged, err := spec.Staged.Own(spec.Fields)
	if err != nil {
		return fmt.Errorf("post forks: %w", err)
	}

	var recs, refs []string

	w := forkWriter{r: &resolver{g: g, st: s}, node: spec.Instance.Node, dir: spec.Forks, tbl: g.Table(), opts: spec.Opts, staged: staged, values: true, recs: &recs, refs: &refs}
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
	outs, err := r.st.outs(st, fork)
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
// carries the fork's element of the source collection too, and is written
// as its readers get it (item), a dir, whose files opts treats, those of
// staged named by reference in refs (shim.RefRecords), or one of recs.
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
		return w.elements(root, prefix, names)
	}

	o := rest[0]

	if i, ok := fixed.fork.rootPos(o); ok {
		return w.level(root, fixed, prefix.with(Part{Root: o, Index: fixed.fork[i].Index}, fixed.lens[i]), rest[1:], names)
	}

	at := prefix.fork.indexMap()
	if fixing := w.r.g.countAt(o, at).stages; len(fixing) > 0 && !slices.Contains(fixing, w.node) && !slices.Contains(w.r.g.countAt(root, at).stages, w.node) {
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

func (w forkWriter) elements(root *syntax.CallGraphStage, outerAt counted, names []string) error {
	outer := outerAt.fork
	if !w.r.g.writes(w.node, root, outer) {
		return nil
	}

	var (
		c      indexed
		idx    []syntax.CollectionIndex
		source *syntax.RefExp
		err    error
	)

	if w.values {
		c, source, err = w.source(root, outer)
	}

	switch {
	case err != nil:
	case source != nil:
		idx = c.indices
	default:
		idx, err = w.r.sourceIndices(root, outer)
	}

	if err != nil {
		return fmt.Errorf("forks of %s: %w", root.Fqid, err)
	}

	var param *syntax.StructMember

	if source != nil {
		if param, err = w.r.g.elementParam(source); err != nil {
			return err
		}
	}

	for i, ix := range idx {
		name := elementName(names, i, len(idx), ix)
		at := outerAt.with(Part{Root: root, Index: ix}, len(idx))
		rec := Element{Fork: at.fork, Lens: at.lens, Position: i}.encode()

		if source == nil {
			if err := fileio.WriteJSON(filepath.Join(w.dir, root.Fqid, name, elementFile), rec); err != nil {
				return fmt.Errorf("fork %d of %s: %w", i, root.Fqid, err)
			}

			continue
		}

		el, err := c.at(ix)
		if err != nil {
			return fmt.Errorf("fork %d of %s: %w", i, root.Fqid, err)
		}

		if err := w.item(root.Fqid, name, el, param, valueJSON{Fork: &rec}); err != nil {
			return fmt.Errorf("fork %d of %s: %w", i, root.Fqid, err)
		}
	}

	return nil
}

// item writes el, an element of type param's that rec names, as a reader
// gets it: a value record named <sub>/<name> when the post carries it as a
// value (carried), or else the dir <sub>/<name>/ below the writer's, which
// holds it as a bundle, its file leaves staged as the writer's opts say or
// named by reference, and rec's record of it.
func (w forkWriter) item(sub, name string, el json.Marshaler, param *syntax.StructMember, rec valueJSON) error {
	raw, err := marshal(el)
	if err != nil {
		return err
	}

	v, err := types.DecodeJSON(raw)
	if err != nil {
		return fmt.Errorf("decode element: %w", err)
	}

	val, isValue, err := w.r.g.carried(param.Tname, v)
	if err != nil {
		return err
	}

	if isValue {
		rec.Value = val

		return w.record(sub+"/"+name, rec)
	}

	dir := filepath.Join(w.dir, sub, name)

	refs, err := shim.WriteItem(dir, map[string]any{param.Id: v}, []*syntax.StructMember{param}, w.tbl, w.opts, w.staged)
	if err != nil {
		return fmt.Errorf("write element %s: %w", dir, err)
	}

	*w.refs = append(*w.refs, shim.RefRecords(dir, refs)...)

	file, r := rec.elementRecord()
	if err := fileio.WriteJSON(filepath.Join(dir, file), r); err != nil {
		return fmt.Errorf("write element %s: %w", dir, err)
	}

	return nil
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
// own output (ownSource), and that output: its elements are what the post
// writes. It is nil for any other source, whose forks the post writes as
// records only.
func (w forkWriter) source(root *syntax.CallGraphStage, outer Fork) (indexed, *syntax.RefExp, error) {
	ref, own, err := w.r.ownSource(root, outer)
	if err != nil || !own {
		return indexed{}, nil, err
	}

	v, err := w.r.resolveRef(ref, nil, outer)
	if err != nil {
		return indexed{}, nil, err
	}

	c, err := indexedOf(v, root.Split().Source.CallMode())

	return c, ref, err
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

// elementParam is the param an element of ref's output is walked by for its
// file leaves: the element type of the output as its stage declares it,
// which holds every file any reader's narrower type of it does. Martian's
// ArrayType.ElementType is the innermost type whatever the dimension, so an
// element of a T[][] is a T[] only one dimension down.
func (g *Graph) elementParam(ref *syntax.RefExp) (*syntax.StructMember, error) {
	up, err := g.Stage(ref.Id)
	if err != nil {
		return nil, err
	}

	outs := syntax.ResolvedBinding{Exp: &syntax.NullExp{}, Type: g.types.Get(syntax.TypeId{Tname: up.Call().DecId})}

	b, err := outs.BindingPath(ref.OutputId, nil, g.types)
	if err != nil {
		return nil, fmt.Errorf("type of %s.%s: %w", ref.Id, ref.OutputId, err)
	}

	var t syntax.Type

	switch ct := b.Type.(type) {
	case *syntax.ArrayType:
		t = g.types.GetArray(ct.Elem, ct.Dim-1)
	case *syntax.TypedMapType:
		t = ct.Elem
	}

	if t == nil {
		return nil, fmt.Errorf("%w: %s.%s is no collection", errShape, ref.Id, ref.OutputId)
	}

	return &syntax.StructMember{Id: elementField, Tname: t.TypeId()}, nil
}
