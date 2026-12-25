package shim

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

// refPrefix prefixes a file leaf a bundle names by reference (WriteItem):
// the remainder is the leaf's origin record, which is its identity.
const refPrefix = reservedPrefix + "ref:"

var (
	// errUnstagedRef reports a leaf a bundle names by reference that the
	// reading task did not stage.
	errUnstagedRef = errors.New("leaf named by reference is not staged")
	// errUnrecordedOrdinal reports a staged ordinal dir with no origin
	// record.
	errUnrecordedOrdinal = errors.New("staged ordinal dir records no origin")
)

// Staged are the dirs a task staged, each one item, its producer's bundle,
// or a dir of items, by the path the task was given it at: the item a file
// it names by reference lies in is named by that path. Own adds the
// bundles the task wrote itself, own's first owned additions, and Watch
// records what the task's job changes of the files it holds itself.
type Staged struct {
	dirs  []stagedDir
	own   *ownLeaves
	owned int
	watch *watch
}

type stagedDir struct {
	abs, name string
}

// NewStaged are the staged dirs at the paths names, empty ones skipped.
func NewStaged(names ...string) (Staged, error) {
	var s Staged

	for _, n := range names {
		if n == "" {
			continue
		}

		abs, err := filepath.Abs(n)
		if err != nil {
			return Staged{}, fmt.Errorf("staged %s: %w", n, err)
		}

		s.dirs = append(s.dirs, stagedDir{abs: abs, name: n})
	}

	return s, nil
}

// Leaves indexes the leaf of each ordinal dir of the items s holds, the
// first of each origin, items in the order s was given them. A leaf the
// task staged with an item it reads is the one a reference to its origin
// resolves to, so the driver stages it by reference, as its ordinal dir
// alone (refs/<n>/f/<ordinal>/), only where no item the task stages holds
// it.
func (s Staged) Leaves() (Refs, error) {
	r := Refs{leaves: map[string]string{}, records: map[string]string{}}

	ordinals, err := s.ordinals()
	if err != nil {
		return Refs{}, err
	}

	for _, ordinal := range ordinals {
		if err := r.index(ordinal); err != nil {
			return Refs{}, err
		}
	}

	return r, nil
}

// Own is s with the leaves of the bundle the task wrote at bundle, by that
// path: a bundle the task writes after names a leaf of the same origin by
// reference to the bundle it lies in, so its file is written, and uploaded
// from an object-store work dir, once. A post's outs items name the files
// they share this way, its fork and partner elements those of its outs, an
// element's bundles, one per set of members read, those of the first, and a
// split's chunk defs those of the defs before them.
func (s Staged) Own(bundle string) (Staged, error) {
	ordinals, err := ordinalsIn(bundle)
	if err != nil {
		return Staged{}, fmt.Errorf("own leaves %s: %w", bundle, err)
	}

	leaves := make([]ownLeaf, 0, len(ordinals))

	for _, ordinal := range ordinals {
		if !ordinalDir.MatchString(filepath.Base(ordinal)) {
			continue
		}

		o, err := ownOrigin(ordinal)
		if err != nil {
			return Staged{}, err
		}

		leaves = append(leaves, ownLeaf{o, Ref{Item: filepath.ToSlash(bundle), Ordinal: path.Join(bundleFiles, filepath.Base(ordinal))}})
	}

	return s.owning(leaves), nil
}

// OwnArgs is s with the leaves LinkLeaves linked below args that lie in no
// bundle the task staged: the run's entry files. Every task of a split
// links the same ones, so a bundle one writes for another names such a leaf
// by its origin alone, the zero Ref: the driver has no item to stage it
// from, and the reader finds it among its own args (Refs.OnePath).
func (s Staged) OwnArgs(args string) (Staged, error) {
	ordinals, err := ordinalsIn(args)
	if err != nil {
		return Staged{}, fmt.Errorf("own args %s: %w", args, err)
	}

	var leaves []ownLeaf

	for _, ordinal := range ordinals {
		_, linked, err := readLink(ordinal)
		if err != nil {
			return Staged{}, err
		}

		if linked || !ordinalDir.MatchString(filepath.Base(ordinal)) {
			continue
		}

		o, err := ownOrigin(ordinal)
		if err != nil {
			return Staged{}, err
		}

		leaves = append(leaves, ownLeaf{origin: o})
	}

	return s.owning(leaves), nil
}

// ownOrigin is the origin of the leaf the task wrote in the ordinal dir at
// ordinal.
func ownOrigin(ordinal string) (Origin, error) {
	o, recorded, err := readOrdinalOrigin(ordinal)
	if err != nil {
		return Origin{}, fmt.Errorf("own leaf %s: %w", ordinal, err)
	}

	if !recorded {
		return Origin{}, fmt.Errorf("%w: %s", errUnrecordedOrdinal, ordinal)
	}

	return o, nil
}

// ownLeaf is a leaf the task wrote or linked itself, and the reference that
// names it.
type ownLeaf struct {
	origin Origin
	at     Ref
}

// ownLeaves are the leaves the bundles a task wrote hold, by origin record,
// each with the addition that brought it, of n, beside the first at
// additions of before. The Stageds an Own returns in turn share one, each
// reading the additions it was made with (Staged.ownRef), and one more made
// from an earlier of them starts its own: neither a task writing many
// bundles in turn nor one writing each fork's beside its outs' copies a set
// per bundle.
type ownLeaves struct {
	refs   map[string]addedRef
	n      int
	before *ownLeaves
	at     int
}

type addedRef struct {
	Ref

	added int
}

// owning is s with leaves, but those of an origin it owns a leaf of. s and
// every Staged made from it are as they were.
func (s Staged) owning(leaves []ownLeaf) Staged {
	if s.own == nil || s.own.n != s.owned {
		s.own, s.owned = &ownLeaves{refs: map[string]addedRef{}, before: s.own, at: s.owned}, 0
	}

	s.own.n++
	s.owned = s.own.n

	for _, l := range leaves {
		if _, ok := s.ownRef(l.origin); !ok {
			s.own.refs[l.origin.record()] = addedRef{l.at, s.owned}
		}
	}

	return s
}

// ownRef is the reference that names the leaf of origin o s owns, and false
// where it owns none.
func (s Staged) ownRef(o Origin) (Ref, bool) {
	record := o.record()

	for own, at := s.own, s.owned; own != nil; own, at = own.before, own.at {
		if r, ok := own.refs[record]; ok && r.added <= at {
			return r.Ref, true
		}
	}

	return Ref{}, false
}

// ordinals are the absolute paths below the items s holds, items in the
// order s was given them, that may be leaves' ordinal dirs: each entry of
// an item's files dir, or of the files dir of an item in a dir of them.
func (s Staged) ordinals() ([]string, error) {
	var out []string

	for _, d := range s.dirs {
		for _, read := range []func(string) ([]string, error){ordinalsIn, ordinalsBelow} {
			ordinals, err := read(d.abs)
			if err != nil {
				return nil, fmt.Errorf("staged leaves %s: %w", d.name, err)
			}

			out = append(out, ordinals...)
		}
	}

	return out, nil
}

// ordinalsIn are the entries of the bundle's files dir, by name.
func ordinalsIn(bundle string) ([]string, error) {
	return entriesOf(filepath.Join(bundle, bundleFiles))
}

// ordinalsBelow are ordinalsIn of each bundle in dir, bundles by name.
func ordinalsBelow(dir string) ([]string, error) {
	bundles, err := entriesOf(dir)
	if err != nil {
		return nil, err
	}

	var out []string

	for _, b := range bundles {
		ordinals, err := ordinalsIn(b)
		if err != nil {
			return nil, err
		}

		out = append(out, ordinals...)
	}

	return out, nil
}

// entriesOf are the paths of dir's entries, by name; none where dir is no
// dir.
func entriesOf(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if namesNothing(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read dir: %w", err)
	}

	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = filepath.Join(dir, e.Name())
	}

	return out, nil
}

// Ref names a whole bundle leaf a task staged: the item it lies in, by the
// path the task was given the item at (Staged), and its ordinal dir there,
// f/L<nnnn>, which holds the leaf and its origin record.
type Ref struct {
	Item, Ordinal string
}

// RefRecords are the records a task writes of the references in the bundle
// it wrote at dir, one per leaf: dir named by its last two path components,
// the item the leaf lies in and its ordinal dir there, tab-separated. The
// driver resolves each to where its producer wrote it from the paths it
// staged the task's items from. JoinRefs puts a task's records on one line.
func RefRecords(dir string, refs []Ref) []string {
	item := filepath.Base(filepath.Dir(dir)) + "/" + filepath.Base(dir)
	out := make([]string, len(refs))

	for i, r := range refs {
		out[i] = item + "\t" + r.Item + "\t" + r.Ordinal
	}

	return out
}

// JoinRefs is the reference records recs as a task writes them: one line,
// space-separated, as Nextflow collects an eval output line by line in
// time quadratic in its lines, and a join's or fork root's records grow
// with its chunks or forks. No path in a record holds a space.
func JoinRefs(recs []string) string {
	return strings.Join(recs, " ")
}

// item is the path the task was given the bundle dir at, the absolute path
// bundle, and false for a bundle it did not stage.
func (s Staged) item(bundle string) (string, bool) {
	for _, d := range s.dirs {
		switch {
		case bundle == d.abs:
			return d.name, true
		case filepath.Dir(bundle) == d.abs:
			return path.Join(d.name, filepath.Base(bundle)), true
		}
	}

	return "", false
}

// ref is the reference to the leaf at the absolute path abs, and the origin
// its ordinal dir records, when it is a whole leaf of a bundle the task
// staged: directly, or through the link LinkLeaves made of its ordinal dir.
// A path inside a directory leaf is no whole leaf, nor is a file a stage
// wrote beside its input, such as an index, which shares its ordinal dir.
func (s Staged) ref(abs string) (Ref, Origin, bool, error) {
	for range 2 {
		bundle, rel, ok := LeafBundle(abs)
		if !ok {
			return Ref{}, Origin{}, false, nil
		}

		ordinal := filepath.Dir(rel)

		if item, ok := s.item(bundle); ok {
			o, recorded, err := readOrdinalOrigin(filepath.Join(bundle, ordinal))
			if err != nil || !recorded || !o.names(abs) {
				return Ref{}, Origin{}, false, err
			}

			return Ref{Item: item, Ordinal: filepath.ToSlash(ordinal)}, o, true, nil
		}

		target, linked, err := readLink(filepath.Join(bundle, ordinal))
		if err != nil || !linked {
			return Ref{}, Origin{}, false, err
		}

		if !filepath.IsAbs(target) {
			target = filepath.Join(bundle, filepath.Dir(ordinal), target)
		}

		abs = filepath.Join(target, filepath.Base(abs))
	}

	return Ref{}, Origin{}, false, nil
}

// readLink is the target of the link at p, and false for a p that is no
// link.
func readLink(p string) (string, bool, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return "", false, fmt.Errorf("stat %s: %w", p, err)
	}

	if info.Mode()&os.ModeSymlink == 0 {
		return "", false, nil
	}

	target, err := os.Readlink(p)
	if err != nil {
		return "", false, fmt.Errorf("read link %s: %w", p, err)
	}

	return target, true, nil
}

// WriteItem writes payload into dir as a bundle another task stages: every
// file leaf located by params/tbl is copied into its ordinal dir below
// dir/f/ beside its origin record and replaced with a marker, then the
// rewritten payload is written to dir/data.json. A leaf that is a whole leaf
// of a bundle the task staged (staged), or whose origin a leaf of a bundle
// it wrote has (Staged.Own), it names by reference rather than copying
// it: a marker of the leaf's origin, which a reader resolves among
// the leaves it staged (Staged.Leaves), where its readers stage it from the
// item it lies in. It returns those references, one per origin. Last it
// writes the bundle's skeleton (SkeletonFile), so a record written into
// dir before it is part of the skeleton.
func WriteItem(dir string, payload map[string]any, params []*syntax.StructMember, tbl *types.Table, opts Opts, staged Staged) ([]Ref, error) {
	refs, missing := []Ref{}, []string{}

	m := leafMarker{
		dir: dir, conf: opts.Confine, roots: opts.Roots, reads: opts.Reads, readAs: opts.ReadAs, staged: staged,
		refs: &refs, marks: map[string]string{}, missing: &missing,
	}

	marked, err := markFiles(m, payload, params, tbl)
	if err != nil {
		return nil, err
	}

	if err := writePayload(dir, marked); err != nil {
		return nil, err
	}

	if err := writeUnwritten(dir, missing); err != nil {
		return nil, err
	}

	// A leaf of the task's args lies in no item (Staged.OwnArgs).
	refs = slices.DeleteFunc(refs, func(r Ref) bool { return r == Ref{} })

	return refs, writeSkeleton(dir)
}

// reference is the marker of the leaf at the absolute path abs, and true,
// when the writer names it by reference, recording the reference once per
// origin.
func (m leafMarker) reference(abs string) (string, bool, error) {
	if m.refs == nil {
		return "", false, nil
	}

	ref, o, ok, err := m.staged.ref(abs)
	if err != nil || !ok {
		return "", false, err
	}

	if marker, ok := m.marks[o.Path]; ok {
		return marker, true, nil
	}

	m.marks[o.Path] = refPrefix + o.record()
	*m.refs = append(*m.refs, ref)

	return m.marks[o.Path], true, nil
}

// ownReference is the marker of a leaf of origin o that a bundle the task
// wrote holds (Staged.Own), and true, recording the reference.
func (m leafMarker) ownReference(o Origin) (string, bool) {
	ref, ok := m.staged.ownRef(o)
	if !ok || m.refs == nil {
		return "", false
	}

	m.marks[o.Path] = refPrefix + o.record()
	*m.refs = append(*m.refs, ref)

	return m.marks[o.Path], true
}

// copied is how many leaves the writer has copied or linked into the
// bundle.
func (m leafMarker) copied() int {
	if m.refs == nil {
		return len(m.marks)
	}

	return len(m.marks) - len(*m.refs)
}

// cutRef is the origin a reference marker names, and false for any other
// string.
func cutRef(s string) (Origin, bool) {
	record, ok := strings.CutPrefix(s, refPrefix)
	if !ok {
		return Origin{}, false
	}

	return parseOrigin(record)
}

// Refs are the whole bundle leaves a task staged, by origin, among which a
// reference resolves. records are the origins of all of them, by path, and
// where one is set, a leaf a bundle holds itself resolves by its origin too
// (OnePath).
type Refs struct {
	leaves, records map[string]string
	one             bool
}

// OnePath is r reading each file at one path, whichever bundles hold or
// name it, as mrp passes a job one path for a file its args, its chunk def
// and its chunks' outs all name: its link below args, the dir LinkLeaves
// linked the job's args in, or else the first leaf of its origin the task
// staged.
func (r Refs) OnePath(args string) (Refs, error) {
	abs, err := filepath.Abs(args)
	if err != nil {
		return Refs{}, fmt.Errorf("args leaves %s: %w", args, err)
	}

	ordinals, err := ordinalsIn(abs)
	if err != nil {
		return Refs{}, fmt.Errorf("args leaves %s: %w", args, err)
	}

	out := Refs{leaves: map[string]string{}, records: map[string]string{}, one: true}
	for _, ordinal := range ordinals {
		if err := out.index(ordinal); err != nil {
			return Refs{}, err
		}
	}

	maps.Copy(out.records, r.records)

	for record, at := range r.leaves {
		if _, ok := out.leaves[record]; !ok {
			out.leaves[record] = at
		}
	}

	return out, nil
}

// held is the path the leaf a bundle holds at the absolute path at is read
// at.
func (r Refs) held(at string) string {
	if !r.one {
		return at
	}

	if first, ok := r.leaves[r.records[at]]; ok {
		return first
	}

	return at
}

// index records the leaf of the absolute ordinal dir at ordinal under its
// origin, unless a leaf of that origin is recorded. Every writer names a
// leaf by its origin's basename (leafName), so the leaf is found by the
// record alone: a file a stage wrote beside its input, such as an index,
// lands in the ordinal dir its args link to and is no leaf.
func (r Refs) index(ordinal string) error {
	if !ordinalDir.MatchString(filepath.Base(ordinal)) {
		return nil
	}

	o, recorded, err := readOrdinalOrigin(ordinal)
	if err != nil {
		return fmt.Errorf("staged leaf %s: %w", ordinal, err)
	}

	if !recorded {
		return fmt.Errorf("%w: %s", errUnrecordedOrdinal, ordinal)
	}

	at := filepath.Join(ordinal, filepath.Base(o.Path))
	r.records[at] = o.record()

	if _, ok := r.leaves[o.record()]; !ok {
		r.leaves[o.record()] = at
	}

	return nil
}

// leaf is the path of the staged leaf of origin o.
func (r Refs) leaf(o Origin) (string, error) {
	at, ok := r.leaves[o.record()]
	if !ok {
		return "", fmt.Errorf("%w: %s", errUnstagedRef, o.record())
	}

	if _, err := os.Lstat(at); err != nil {
		return "", fmt.Errorf("staged leaf of %s: %w", o.record(), err)
	}

	return at, nil
}
