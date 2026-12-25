// Package shim reads and writes the bundle directories the generated tasks
// exchange (a JSON payload beside the files its leaves name, with the
// @mre: markers that locate them) and confines a stage's outputs to its work
// dir.
package shim

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

// errDestExists is returned by CopyTree when the destination already exists, to
// avoid truncating a possibly hard-linked source.
var errDestExists = errors.New("destination already exists")

// ErrBadMarker reports a payload string carrying the reserved marker prefix in
// a shape mre never writes: a corrupt or forged bundle.
var ErrBadMarker = errors.New("malformed bundle marker")

// The bundle is the object-store-portable channel item exchanged between
// Nextflow processes: a directory holding a JSON payload plus the actual files
// it references, so Nextflow stages files (not bare absolute paths) across task
// boundaries. File leaves in the payload are stored as markers; the real files
// live under the files subdir, named collision-free.
//
// Every payload string beginning with reservedPrefix is mre's own: a marker
// WriteItem wrote at a file leaf the type walk found, a reference it wrote
// there instead (refPrefix), or an escaped value.
// WriteItem escapes any other string that begins with the prefix, whatever its
// type, so a user's string can never be read back as a marker; ReadBundle
// unescapes it, and the stage receives the string mrp would give it.
const (
	reservedPrefix = "@mre:"
	// FileMarker prefixes a plain-file leaf value in a bundle's payload. The
	// remainder is the bundle-relative path to the staged file.
	FileMarker = reservedPrefix + "file:"
	// DirMarker is FileMarker's counterpart for a leaf staged from a directory
	// (a Martian `path` output, or a directory a stage wrote into a `file`-typed
	// out). Both markers resolve to a path identically; the distinction records
	// the leaf's ground-truth dir-ness — measured by stat at staging time — so a
	// downstream consumer (publish's manifest) need not infer it from the declared
	// output type. See leafMarker.mark.
	DirMarker = reservedPrefix + "dir:"
	// escapePrefix prefixes a payload value that is not a marker but itself
	// begins with reservedPrefix; the remainder is the original string.
	escapePrefix = reservedPrefix + "str:"
	// bundleData is the payload filename inside a bundle directory.
	bundleData = "data.json"
	// bundleFiles is the files subdirectory inside a bundle directory.
	bundleFiles = "f"
)

// ordinalName is the name of a leaf's ordinal dir under the files subdir.
const ordinalName = `L[0-9]{4,}`

// markerRel is the only bundle-relative shape WriteItem writes: the leaf's own
// basename in an ordinal dir directly under the files subdir.
var markerRel = regexp.MustCompile(`^` + bundleFiles + `/` + ordinalName + `/([^/\x00]+)$`)

var ordinalDir = regexp.MustCompile(`^` + ordinalName + `$`)

// originFile names the file beside a leaf in its ordinal dir that holds the
// leaf's origin. A file is one to mrp wherever it is referenced, so its origin
// travels with every copy of it, from bundle to bundle and through a stage
// that returns an input it was given: it is the absolute path the file was
// first staged from, where its task wrote it, the path mrp would name.
const originFile = ".mre-origin"

var (
	// errNoBasename reports a file leaf whose path names no file, such as "/".
	errNoBasename = errors.New("file leaf has no basename")
	// errReservedLeaf reports a file leaf named like the origin or shape
	// file it would share its ordinal dir with.
	errReservedLeaf = errors.New("file leaf name is reserved")
	// errBadOrigin reports an origin file that holds no origin a writer records.
	errBadOrigin = errors.New("malformed leaf origin")
)

// validRel reports whether rel has markerRel's shape and stays in the bundle.
func validRel(rel string) bool {
	m := markerRel.FindStringSubmatch(rel)

	return m != nil && m[1] != "." && m[1] != ".." && filepath.IsLocal(rel)
}

// Marker returns the transport marker for a leaf staged at bundle-relative rel,
// choosing FileMarker or DirMarker by the leaf's stat'd dir-ness.
func Marker(rel string, isDir bool) string {
	if isDir {
		return DirMarker + rel
	}

	return FileMarker + rel
}

// CutMarker splits a transport marker into (rel, isDir, ok): its bundle-relative
// path and whether the leaf is a directory. ok is false for a string that is not
// a well-formed marker (a plain scalar, an escaped value, a raw path for a
// declared output never written, or a marker whose rel WriteItem never writes).
func CutMarker(s string) (string, bool, bool) {
	rel, isDir := strings.CutPrefix(s, DirMarker)
	if !isDir {
		var ok bool
		if rel, ok = strings.CutPrefix(s, FileMarker); !ok {
			return "", false, false
		}
	}

	if !validRel(rel) {
		return "", false, false
	}

	return rel, isDir, true
}

// CheckReserved returns ErrBadMarker for a string that begins with the reserved
// prefix but is neither a well-formed marker nor an escaped value, and nil for
// any other string.
func CheckReserved(s string) error {
	if !strings.HasPrefix(s, reservedPrefix) || strings.HasPrefix(s, escapePrefix) {
		return nil
	}

	if _, _, ok := CutMarker(s); ok {
		return nil
	}

	if _, ok := cutRef(s); ok {
		return nil
	}

	return fmt.Errorf("%w: %q", ErrBadMarker, s)
}

// escapeValue returns a copy of v with every string that begins with the
// reserved prefix escaped, so no value WriteItem did not itself mark reads back
// as a marker.
func escapeValue(v any) (any, error) {
	return mapStrings(v, func(s string) (string, error) {
		if strings.HasPrefix(s, reservedPrefix) {
			return escapePrefix + s, nil
		}

		return s, nil
	})
}

// mapStrings returns a copy of the decoded JSON tree v with fn applied to every
// string value (object keys, and their order, are left alone). A
// json.RawMessage is decoded first so its strings are reached too.
func mapStrings(v any, fn func(string) (string, error)) (any, error) {
	switch t := v.(type) {
	case string:
		return fn(t)
	case json.RawMessage:
		dv, err := decodeJSON(t)
		if err != nil {
			return nil, err
		}

		return mapStrings(dv, fn)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			ne, err := mapStrings(e, fn)
			if err != nil {
				return nil, err
			}

			out[i] = ne
		}

		return out, nil
	case types.Object:
		out := make(types.Object, len(t))
		for i, m := range t {
			ne, err := mapStrings(m.Value, fn)
			if err != nil {
				return nil, err
			}

			out[i] = types.Member{Key: m.Key, Value: ne}
		}

		return out, nil
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			ne, err := mapStrings(e, fn)
			if err != nil {
				return nil, err
			}

			out[k] = ne
		}

		return out, nil
	default:
		return v, nil
	}
}

// IsBundle reports whether dir holds a bundle payload.
func IsBundle(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, bundleData))

	return err == nil
}

// ReadBundle loads a bundle directory's payload and rewrites every file marker
// to an absolute path under the (staged) bundle, so callers see real paths,
// every leaf the bundle names by reference to where the task staged it among
// r, and restores every escaped value. An empty dir yields nil (an absent
// optional input). The rewrite needs no types: WriteItem escapes every
// reserved string it did not mark, so a marker here is a file leaf the
// writer's type walk found.
func (r Refs) ReadBundle(dir string) (json.RawMessage, error) {
	if dir == "" {
		return nil, nil
	}

	raw, err := os.ReadFile(filepath.Join(dir, bundleData))
	if err != nil {
		return nil, fmt.Errorf("read bundle %s: %w", dir, err)
	}

	v, err := decodeJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("parse bundle %s: %w", dir, err)
	}

	return resolvePayload(dir, v, r)
}

// resolvePayload is the marked payload v of the bundle at dir with each
// marker at its absolute path below dir, each reference at its leaf among
// refs, and each escaped value restored.
func resolvePayload(dir string, v any, refs Refs) (json.RawMessage, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve bundle %s: %w", dir, err)
	}

	resolved, err := mapStrings(v, func(s string) (string, error) {
		return resolveLeaf(s, abs, refs)
	})
	if err != nil {
		return nil, fmt.Errorf("resolve bundle %s: %w", dir, err)
	}

	out, err := json.Marshal(resolved)
	if err != nil {
		return nil, fmt.Errorf("encode bundle %s: %w", dir, err)
	}

	return out, nil
}

// resolveLeaf maps one payload string read from the bundle at bundleAbs: an
// escaped value to its original, a marker to its absolute staged path, a
// reference to its leaf among refs, any other reserved string to
// ErrBadMarker, and everything else to itself.
func resolveLeaf(s, bundleAbs string, refs Refs) (string, error) {
	if orig, ok := strings.CutPrefix(s, escapePrefix); ok {
		return orig, nil
	}

	if rel, _, ok := CutMarker(s); ok {
		return refs.held(filepath.Join(bundleAbs, rel)), nil
	}

	if o, ok := cutRef(s); ok {
		return refs.leaf(o)
	}

	if err := CheckReserved(s); err != nil {
		return "", err
	}

	return s, nil
}

// decodeJSON decodes JSON into an any tree, keeping numbers as json.Number so a
// whole-number float like 42.0 is not silently rewritten to 42 on re-encode, and
// objects as types.Object so a value re-encodes with its producer's key order.
func decodeJSON(raw json.RawMessage) (any, error) {
	v, err := types.DecodeJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("decode bundle json: %w", err)
	}

	return v, nil
}

// Opts are how a bundle writer treats the files a payload's leaves name.
// Confine confines a stage's outputs; it is nil for a payload a stage did not
// choose (bindings, merges, entry args), whose files the run was given. A
// leaf under Roots stays the path it is.
type Opts struct {
	Confine *Confinement
	Roots   Roots
	// Reads, if set, is whether the bundle's readers read the file leaf at a
	// path: WriteItem leaves any other as the path it is.
	Reads func(path string) bool
	// ReadAs are how the bundle's readers take its values, where not as the
	// writer's types: a leaf of any is one of the bundle.
	ReadAs []types.View
	// Origins maps the path of a leaf that is the task's own copy of a file
	// other tasks copy too to the path that identifies the file in each.
	Origins map[string]string
}

// LinkLeaves links each file leaf of payload below dir, the files dir of
// values that only their own task reads, such as a stage task's args, and
// returns payload naming each leaf at its link, as ReadBundle would return
// it from a bundle at dir. A link points at the file payload names, which
// the task staged, not a copy of it: a leaf of a staged bundle by its
// ordinal dir, so its recorded origin comes with it. A leaf under opts'
// Roots stays the path it is, and one its Origins name records the origin
// they give it. A bundle another task stages must carry its files:
// WriteItem.
func LinkLeaves(dir string, payload map[string]any, params []*syntax.StructMember, tbl *types.Table, opts Opts) (json.RawMessage, error) {
	marked, err := markFiles(leafMarker{dir: dir, roots: opts.Roots, origins: opts.Origins, link: true, marks: map[string]string{}}, payload, params, tbl)
	if err != nil {
		return nil, err
	}

	return resolvePayload(dir, marked, Refs{})
}

// writePayload writes a decoded payload as dir/data.json.
func writePayload(dir string, payload map[string]any) error {
	if err := os.MkdirAll(dir, fileio.DirPerm); err != nil {
		return fmt.Errorf("create bundle %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal bundle %s: %w", dir, err)
	}

	return writeRaw(filepath.Join(dir, bundleData), data)
}

func writeRaw(path string, data []byte) error {
	if err := os.WriteFile(path, data, fileio.FilePerm); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}

	return nil
}

// markFiles returns payload with every file leaf (located via params/tbl)
// replaced by the marker m gives it. Ordinal dirs are sequenced so distinct
// files never collide, and leaves of one origin share one marker. Every
// other string that begins with the reserved prefix is escaped, a file leaf
// naming no file included. A nil payload, a chunk's null _outs, stays nil.
func markFiles(m leafMarker, payload map[string]any, params []*syntax.StructMember, tbl *types.Table) (map[string]any, error) {
	if payload == nil {
		return payload, nil
	}

	escaped := make(map[string]any, len(payload))
	for k, v := range payload {
		ev, err := escapeValue(v)
		if err != nil {
			return nil, fmt.Errorf("escape bundle value %s: %w", k, err)
		}

		escaped[k] = ev
	}

	marked, err := tbl.Apply(params, escaped, m.mark)
	if err != nil {
		return nil, fmt.Errorf("collect bundle files: %w", err)
	}

	// A leaf marked already is no path to mark again.
	for _, v := range m.readAs {
		if marked, err = tbl.ApplyView(v, marked, m.mark); err != nil {
			return nil, fmt.Errorf("collect bundle files: %w", err)
		}
	}

	return marked, nil
}

// leafMarker copies, or with link set links, a payload's file leaves into the
// bundle dir, but with refs set names a whole leaf of a staged bundle by
// reference (WriteItem). marks maps a leaf's origin to its marker: a file
// the payload reaches at several positions, or through several bundles, is
// one file to mrp, which publishes it once and names that one published
// path at each (post_process.go moveOutFile, copyOutSymlink), so it is
// copied or referenced once and every position gets the same marker.
// missing, if set, collects the leaves that name nothing.
type leafMarker struct {
	dir     string
	conf    *Confinement
	roots   Roots
	reads   func(string) bool
	readAs  []types.View
	origins map[string]string
	link    bool
	staged  Staged
	refs    *[]Ref
	marks   map[string]string
	missing *[]string
}

// mark copies the file leaf to its own ordinal dir and returns its marker, or
// the marker of its reference (reference), or returns leaf unchanged when it
// is relative, one no reader reads (Opts.Reads), names no file, or lies under
// a root or is a host file its confinement leaves (LeaveHostFiles), where
// every task reads it, so neither its tree is walked nor its origin recorded.
// mrp passes a relative path as written, and each job resolves it against its
// own dir (#665).
func (m leafMarker) mark(leaf string) (string, error) {
	src := strings.TrimPrefix(leaf, escapePrefix)
	if !filepath.IsAbs(src) || m.reads != nil && !m.reads(src) {
		return leaf, nil
	}

	abs, stays, isDir, err := m.stays(src)
	if namesNothing(err) {
		return leaf, m.unwritten(src)
	}

	if err != nil || stays {
		return leaf, err
	}

	marker, origin, err := m.identify(src, abs)
	if err != nil || marker != "" {
		return marker, err
	}

	name, err := leafName(src, abs)
	if err != nil {
		return "", err
	}

	// Each leaf gets its own ordinal dir (f/L0000, f/L0001, … in canonical walk
	// order), staged downstream as one path item, so leaves sharing a basename
	// never collide; inside it the leaf keeps the basename mrp passes (#284).
	rel := filepath.Join(bundleFiles, fmt.Sprintf("L%04d", m.copied()), name)

	if err := m.stage(src, abs, rel, origin); err != nil {
		return "", err
	}

	m.marks[origin.Path] = Marker(rel, isDir)

	return m.marks[origin.Path], nil
}

// unwritten records the leaf src, which names no file, as the path it stays:
// mrp nulls it only when it publishes, and a join may read the string before.
// It fails where the file may only be out of the task's sight (vetUnwritten).
func (m leafMarker) unwritten(src string) error {
	if m.missing != nil {
		*m.missing = append(*m.missing, src)
	}

	if m.conf == nil {
		return nil
	}

	return m.conf.vetUnwritten(src)
}

// stays returns the absolute path of the leaf at src, whether it stays the
// path it is, under a root or as a host file the confinement leaves, and, of
// any other, whether it is a dir. Its error is namesNothing's where src is
// under no root and names no file, or is a link that reaches none.
func (m leafMarker) stays(src string) (string, bool, bool, error) {
	abs, err := kernelPath(src)
	if err != nil {
		return "", false, false, err
	}

	if held, err := m.roots.Holds(abs); err != nil || held {
		return abs, held, false, err
	}

	info, err := os.Stat(src)
	if err != nil {
		return "", false, false, fmt.Errorf("stat %s: %w", src, err)
	}

	left, err := m.conf.leaves(abs)

	return abs, left, info.IsDir(), err
}

// identify is the marker of the leaf at src, whose absolute path is abs,
// where the bundle needs no copy of it: a reference, or a file the bundle
// holds already. It is "" for any other, whose origin it returns.
func (m leafMarker) identify(src, abs string) (string, Origin, error) {
	changed, err := m.staged.changedByJob(abs)
	if err != nil {
		return "", Origin{}, err
	}

	if !changed {
		if marker, ok, err := m.reference(abs); err != nil || ok {
			return marker, Origin{}, err
		}
	}

	origin, err := m.origin(src, abs, changed)
	if err != nil {
		return "", Origin{}, err
	}

	if marker, ok := m.marks[origin.Path]; ok {
		return marker, origin, nil
	}

	marker, _ := m.ownReference(origin)

	return marker, origin, nil
}

// origin is the origin of the leaf at src, whose absolute path is abs, that
// the bundle leaf holding it recorded, or the one this write establishes for
// a leaf no bundle recorded, or one the task's job changed since, which is
// another file than its producer's.
func (m leafMarker) origin(src, abs string, changed bool) (Origin, error) {
	if o, ok := m.origins[abs]; ok {
		return Origin{Path: o, Linked: true}, nil
	}

	if !changed {
		o, ok, err := enclosingOrigin(abs)
		if err != nil || ok {
			return o, err
		}
	}

	linked, err := m.linked(src, abs)

	return Origin{Path: abs, Linked: linked}, err
}

// enclosingOrigin returns the origin of the path abs from the nearest bundle
// leaf that is or holds it: a file inside a staged directory leaf is, to mrp,
// that file inside the directory its producer wrote or the run was given, and
// mrp publishes it as it does that directory.
func enclosingOrigin(abs string) (Origin, bool, error) {
	for leaf := abs; leaf != filepath.Dir(leaf); leaf = filepath.Dir(leaf) {
		if _, _, ok := LeafBundle(leaf); !ok {
			continue
		}

		o, ok, err := ReadOrigin(leaf)
		if err != nil || !ok {
			return Origin{}, false, err
		}

		rel, err := filepath.Rel(leaf, abs)
		if err != nil {
			return Origin{}, false, fmt.Errorf("resolve %s in leaf %s: %w", abs, leaf, err)
		}

		return Origin{Path: filepath.Join(o.Path, rel), Linked: o.Linked}, true, nil
	}

	return Origin{}, false, nil
}

// besideLeaf reports whether the path abs, which is no bundle leaf, is or
// lies in what a stage wrote into a leaf's ordinal dir, beside the leaf.
func besideLeaf(abs string) (bool, error) {
	for p := abs; p != filepath.Dir(p); p = filepath.Dir(p) {
		if _, _, ok := LeafBundle(p); ok {
			_, recorded, err := readOrdinalOrigin(filepath.Dir(p))

			return recorded, err
		}
	}

	return false, nil
}

// linked reports whether mrp links the leaf src, whose absolute path is
// abs, which no bundle recorded: a file the run was given, written without a
// confinement, or a stage output that is a symlink or lies outside its task,
// such as the real path of an entry file its args name. One written beside
// a staged input is the stage's own file in mrp's pipestance, though the
// input's real path lies in its producer's task, and one in another task's
// work dir, whose path reached this one as text, is that stage's.
func (m leafMarker) linked(src, abs string) (bool, error) {
	if m.conf == nil {
		return true, nil
	}

	info, err := os.Lstat(src)
	if err != nil {
		return false, fmt.Errorf("stat file leaf %s: %w", src, err)
	}

	if info.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}

	if beside, err := besideLeaf(abs); err != nil || beside {
		return false, err
	}

	kind, err := m.conf.admit(src)
	if err != nil || kind != leafOutside {
		return kind == leafInput, err
	}

	inTask, err := m.conf.inTask(abs)

	return !inTask, err
}

// stage copies, or links, the leaf at src, whose absolute path is abs, to
// rel in the bundle and records its origin, and its shape, beside it.
func (m leafMarker) stage(src, abs, rel string, origin Origin) error {
	dst := filepath.Join(m.dir, rel)
	if m.link {
		return linkLeaf(abs, dst, origin)
	}

	if err := os.MkdirAll(filepath.Dir(dst), fileio.DirPerm); err != nil {
		return fmt.Errorf("create files dir: %w", err)
	}

	shape := &shapeRecorder{ordinal: filepath.Dir(dst)}
	if err := walkTree(src, copyNode{dst: dst, shape: shape, pol: copyPolicy{conf: m.conf}}); err != nil {
		return err
	}

	if err := shape.write(); err != nil {
		return err
	}

	return writeOrigin(filepath.Dir(dst), origin)
}

// linkLeaf links dst to the leaf at abs: its ordinal dir to the leaf's own,
// whose origin record it shares, when abs is a bundle leaf that recorded
// one, and otherwise the leaf itself, its origin recorded beside it.
func linkLeaf(abs, dst string, origin Origin) error {
	ordinal := filepath.Dir(dst)

	_, recorded, err := ReadOrigin(abs)
	if err != nil {
		return err
	}

	if recorded {
		if err := os.MkdirAll(filepath.Dir(ordinal), fileio.DirPerm); err != nil {
			return fmt.Errorf("create files dir: %w", err)
		}

		return linkAt(filepath.Dir(abs), ordinal)
	}

	if err := os.MkdirAll(ordinal, fileio.DirPerm); err != nil {
		return fmt.Errorf("create files dir: %w", err)
	}

	if err := linkAt(abs, dst); err != nil {
		return err
	}

	return writeOrigin(ordinal, origin)
}

func linkAt(target, link string) error {
	if err := os.Symlink(target, link); err != nil {
		return fmt.Errorf("link %s: %w", link, err)
	}

	return nil
}

// writeOrigin records origin in the ordinal dir of the leaf it is the
// origin of.
func writeOrigin(ordinal string, origin Origin) error {
	return writeRaw(filepath.Join(ordinal, originFile), []byte(origin.record()))
}

// Origin is a file leaf's identity: the absolute path it was first staged
// from, where its task wrote it, and how mrp publishes it.
type Origin struct {
	Path string
	// Linked is a stage output that was a symlink, or a file from outside
	// every task: a host file, or one the run was given. mrp's
	// post-processing links such a file into outs/ at each output that
	// reaches it, where it moves a stage's own file to the first and links
	// the others to that (post_process.go moveOutFile, copyOutSymlink).
	Linked bool
}

// linkedPrefix begins the recorded origin of a Linked leaf; a recorded path
// is absolute, so the two never read alike.
const linkedPrefix = "linked:"

// record is the origin as its leaf's origin file records it.
func (o Origin) record() string {
	if o.Linked {
		return linkedPrefix + o.Path
	}

	return o.Path
}

// names reports whether o is the origin of the leaf at path, and not of
// another file in its ordinal dir: every writer names a leaf by its
// origin's basename (leafName).
func (o Origin) names(path string) bool {
	return filepath.Base(o.Path) == filepath.Base(path)
}

// parseOrigin is the origin record records, and false for one no writer
// records.
func parseOrigin(record string) (Origin, bool) {
	path, linked := strings.CutPrefix(record, linkedPrefix)

	return Origin{Path: path, Linked: linked}, filepath.IsAbs(path)
}

// ReadOrigin returns the origin recorded beside the file leaf at the absolute
// path abs, and false when abs is no leaf of a bundle or none is recorded,
// or it is another file a stage wrote beside the leaf.
func ReadOrigin(abs string) (Origin, bool, error) {
	if _, _, ok := LeafBundle(abs); !ok {
		return Origin{}, false, nil
	}

	o, recorded, err := readOrdinalOrigin(filepath.Dir(abs))
	if err != nil {
		return Origin{}, false, fmt.Errorf("origin of %s: %w", abs, err)
	}

	if !recorded || !o.names(abs) {
		return Origin{}, false, nil
	}

	return o, true, nil
}

// readOrdinalOrigin returns the origin recorded in a leaf's ordinal dir,
// and false when none is.
func readOrdinalOrigin(ordinal string) (Origin, bool, error) {
	recorded, err := os.ReadFile(filepath.Join(ordinal, originFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Origin{}, false, nil
	}

	if err != nil {
		return Origin{}, false, fmt.Errorf("read %s: %w", originFile, err)
	}

	o, ok := parseOrigin(string(recorded))
	if !ok {
		return Origin{}, false, fmt.Errorf("%w: %q in %s", errBadOrigin, recorded, ordinal)
	}

	return o, true, nil
}

// LeafBundle returns the bundle dir holding the file leaf at path and the
// leaf's path in it, and false for a path that is no bundle leaf.
func LeafBundle(path string) (string, string, bool) {
	ordinal := filepath.Dir(path)
	files := filepath.Dir(ordinal)

	if !ordinalDir.MatchString(filepath.Base(ordinal)) || filepath.Base(files) != bundleFiles {
		return "", "", false
	}

	dir := filepath.Dir(files)

	return dir, filepath.Join(bundleFiles, filepath.Base(ordinal), filepath.Base(path)), true
}

// leafName returns the basename of the file leaf at src, whose absolute path
// is abs: the name mrp's stage sees, src being the path mrp would pass. A path
// ending in "/", "." or ".." names the directory it resolves to.
func leafName(src, abs string) (string, error) {
	name := filepath.Base(abs)
	if name == string(filepath.Separator) {
		return "", fmt.Errorf("%w: %q", errNoBasename, src)
	}

	if name == originFile || name == shapeFile {
		return "", fmt.Errorf("%w: %q", errReservedLeaf, src)
	}

	return name, nil
}

// CopyTree links or copies src to dst, recursing into directories (Martian file
// outputs may be directories). It hard-links files when possible (same device)
// for speed, falling back to a byte copy. It follows symlinks to any target,
// so it is for trees the run was given, not a stage's outputs.
func CopyTree(src, dst string) error {
	return walkTree(src, copyNode{dst: dst})
}

// CopyBytes copies src to dst as CopyTree does, but hard-links no file.
func CopyBytes(src, dst string) error {
	return walkTree(src, copyNode{dst: dst, pol: copyPolicy{copyOnly: true}})
}

// copyNode copies the path it visits to dst. While shape is non-nil, it
// records the shape of the leaf it copies: each empty dir below it, each
// link that reaches nothing and each named pipe and socket. A copy without
// one leaves out such a link and fails on such a file.
type copyNode struct {
	dst   string
	shape *shapeRecorder
	pol   copyPolicy
}

func (c copyNode) admit(src string) (treeNode, error) {
	pol, err := c.pol.admit(src)
	c.pol = pol

	return c, err
}

func (c copyNode) dangling(src string) error {
	if c.shape == nil {
		return nil
	}

	return c.shape.link(src, c.dst)
}

func (c copyNode) cycle(src string, above treeNode) error {
	if top, ok := above.(copyNode); ok && c.shape != nil {
		if back, err := leadsBack(src, c.dst, top.dst); err != nil {
			return err
		} else if back {
			return c.shape.link(src, c.dst)
		}
	}

	return cycleError(src)
}

func (c copyNode) file(src string, info fs.FileInfo) error {
	if special(info) {
		if c.shape == nil {
			return fmt.Errorf("copy %s: %w", src, errSpecial)
		}

		return c.shape.special(src, c.dst, info)
	}

	if !c.pol.copyOnly && info.Mode().IsRegular() {
		if err := os.Link(src, c.dst); err == nil {
			return nil
		}
	}

	// Not hard-linked. Refuse to overwrite an existing destination: a
	// truncating copy over a file already hard-linked elsewhere would corrupt
	// the shared inode. A genuinely absent dst means the link was unavailable
	// (e.g. cross-device) or not allowed, so make a byte copy.
	if _, err := os.Lstat(c.dst); err == nil {
		return fmt.Errorf("copy %s: %w", c.dst, errDestExists)
	}

	return copyFileContents(src, c.dst, info)
}

// dir creates the copy writable regardless of the source's mode, which leave
// restores after populating: a read-only source directory (e.g. 0555) must
// still admit its children being written into the copy.
func (c copyNode) dir() error {
	if err := os.MkdirAll(c.dst, fileio.DirPerm); err != nil {
		return fmt.Errorf("mkdir %s: %w", c.dst, err)
	}

	return nil
}

func (c copyNode) child(name string) (treeNode, bool) {
	c.dst = filepath.Join(c.dst, name)

	return c, true
}

func (c copyNode) leave(info fs.FileInfo, empty bool) error {
	mode := info.Mode().Perm()

	if c.shape != nil {
		linked, err := c.shape.leaveDir(c.dst, empty)
		if err != nil {
			return err
		}

		// A reader restores the links in place.
		if linked {
			mode |= ownerWrite
		}
	}

	// Restoring the source mode is best-effort: the exact directory permission is
	// a nicety, not a contract (publish names every leaf and reads by path), and a
	// filesystem that rejects the chmod would otherwise fail a copy that the prior
	// MkdirAll-with-source-mode tolerated. A more-permissive fileio.DirPerm is safe.
	_ = os.Chmod(c.dst, mode)

	return nil
}

// copyPolicy is how copyNode treats the tree it is copying: conf, while
// non-nil, classifies each entry of a stage's own output (see Confinement), and
// copyOnly forbids hard links below a host path outside the task.
type copyPolicy struct {
	conf     *Confinement
	copyOnly bool
}

// admit returns the policy for src and its entries: unchanged for the stage's
// own files, unconfined below a staged input or what one links to, and
// unconfined but copy-only below any other host path outside the task.
func (p copyPolicy) admit(src string) (copyPolicy, error) {
	if p.conf == nil {
		return p, nil
	}

	kind, err := p.conf.admit(src)
	if err != nil {
		return p, err
	}

	switch kind {
	case leafStaged, leafInput:
		return copyPolicy{}, nil
	case leafOutside:
		return copyPolicy{copyOnly: true}, nil
	default:
		return p, nil
	}
}

// closeChecked closes c and wraps a close(2) failure with name, returning nil on
// a clean close. Call it on a write function's happy path (`return closeChecked(
// f, name)`) so a close error propagates — the object-store (s3://) and NFS work
// dirs this data plane targets report write-back failures at close, not write, so
// a swallowed close would ship a truncated file that exits 0 and gets
// -resume-cached.
func closeChecked(c io.Closer, name string) error {
	if err := c.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}

	return nil
}

func copyFileContents(src, dst string, info os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}

	// The deferred close is the error-path safety net; the happy path closes via
	// closeChecked so a close(2) failure propagates (closed guards a double close).
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}

	closed = true

	return closeChecked(out, dst)
}
