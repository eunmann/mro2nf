package cg

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

var (
	// ErrEntryFile reports an entry file value the run may not stage.
	ErrEntryFile = errors.New("entry file value refused")

	errStagedEntry = errors.New("staged entry file")

	errInputRoot = errors.New("input root refused")

	// uriScheme is the prefix Nextflow's file() dispatches on: a value
	// starting `<scheme>:/` names a filesystem provider; anything else,
	// `a:b.txt` included, is a path.
	uriScheme = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):/`)
)

// stageUnsafe are the characters Nextflow's task stage-in script writes
// unescaped into its `ln -s <source> <name>` lines that bash still expands
// there (Nextflow 26.04): a glob can match a different file and
// stage it silently, a brace or `$` rewrites the path.
const stageUnsafe = "*?[]{}$"

// fileScheme is the scheme of a head-node path, as Nextflow reads one.
const fileScheme = "file"

// EntryLeaf is one file value of the run's entry inputs that names a file:
// an absolute path or a URI, and the entry input it is first found in.
// InPlace is a value every task reads where it is (ReadInPlace), as mrp
// passes a stage the path it was given, so none stages it.
type EntryLeaf struct {
	Input   string
	Value   string
	InPlace bool
}

// ReadInPlace is which entry file values every task of a run reads where
// they are: a path under the S3 mount or one of the input roots the launch
// names (Inputs), and, where Host, any absolute path, as on the profiles
// whose tasks run on the host's own filesystem. A container profile's task
// sees only what it stages and mounts, so there Host is false and any other
// head-node path is staged. Launch is the dir the run was launched in, where
// Host, else "".
type ReadInPlace struct {
	Mount  shim.Mount
	Inputs []shim.Mount
	Host   bool
	Launch string
}

// Holds reports whether every task reads value in place.
func (r ReadInPlace) Holds(value string) bool {
	return r.Mount.Holds(value) || r.Host && filepath.IsAbs(value) || r.HoldsInput(value)
}

// HoldsInput reports whether value lies under an input root.
func (r ReadInPlace) HoldsInput(value string) bool {
	return slices.ContainsFunc(r.Inputs, func(m shim.Mount) bool { return m.Holds(value) })
}

// VetInputRoots refuses an input root this task sees no files under, as no
// other will, and one that holds the run's work dir, workDir, whose tasks'
// outputs would then read as inputs. A container engine that mounts a dir its
// host lacks may make it, empty.
func (r ReadInPlace) VetInputRoots(workDir string) error {
	for _, m := range r.Inputs {
		if es, err := os.ReadDir(string(m)); err != nil || len(es) == 0 {
			return fmt.Errorf("%w: %s holds no file a task sees (%w); mount it, read-only, at that path in every task", errInputRoot, m, cmp.Or(err, fs.ErrNotExist))
		}

		if !filepath.IsAbs(workDir) {
			continue
		}

		held, err := holdsAny(shim.NewRoots(string(m)), workDir)
		if err != nil {
			return fmt.Errorf("input root %s: %w", m, err)
		}

		if held {
			return fmt.Errorf("%w: %s is or holds the run's work dir %s", errInputRoot, m, workDir)
		}
	}

	return nil
}

// VetRootLeaf refuses an entry file value under an input root that names
// nothing there, which would fail a stage later and quietly.
func VetRootLeaf(l EntryLeaf) error {
	if _, err := os.Stat(l.Value); err != nil {
		return fmt.Errorf("%w: entry input '%s' names no file under its input root: %w", ErrEntryFile, l.Input, unnamed(err))
	}

	return nil
}

// EntryLeaves are the file values of the run's entry inputs that name a
// file, each once, in the order the type walk first reaches them: every
// file leaf of the call's arguments naming an absolute path or a URI. A
// relative path names nothing from a stage's job dir under mrp either, and
// reaches the stage as given.
func (g *Graph) EntryLeaves() ([]EntryLeaf, error) {
	all, err := g.entryFileValues()
	if err != nil {
		return nil, err
	}

	var out []EntryLeaf

	for _, l := range all {
		if filepath.IsAbs(l.Value) || uriScheme.MatchString(l.Value) {
			out = append(out, l)
		}
	}

	return out, nil
}

// Roots are the read-only roots of the run's tasks: the S3 mount, the input
// roots, each entry file value in reads in place, and the pipeline's code,
// its include path and its stages' code dirs, code, which every task finds at
// the paths the project was transpiled from, on the host or in the image.
func (g *Graph) Roots(in ReadInPlace, code ...string) (shim.Roots, error) {
	leaves, err := g.EntryLeaves()
	if err != nil {
		return shim.Roots{}, err
	}

	paths := []string{string(in.Mount)}
	for _, m := range in.Inputs {
		paths = append(paths, string(m))
	}

	for _, l := range leaves {
		if in.Holds(l.Value) {
			paths = append(paths, l.Value)
		}
	}

	return shim.NewRoots(paths...).WithCode(slices.Concat(g.mroPaths, code)...), nil
}

// entryFileValues are every file value of the call's arguments, each once,
// in type-walk order.
func (g *Graph) entryFileValues() ([]EntryLeaf, error) {
	inv, err := g.Invocation()
	if err != nil {
		return nil, err
	}

	params, err := g.Params(inv.Call, types.RoleIn)
	if err != nil {
		return nil, fmt.Errorf("entry params: %w", err)
	}

	tbl := g.Table()
	seen := map[string]bool{}

	var out []EntryLeaf

	for _, p := range params {
		raw, ok := inv.Args[p.Id]
		if !ok {
			continue
		}

		if _, err := mapEntryLeaves(tbl, p, raw, slices.Contains(inv.SplitArgs, p.Id), func(s string) (string, error) {
			if !seen[s] {
				seen[s] = true
				out = append(out, EntryLeaf{Input: p.Id, Value: s})
			}

			return s, nil
		}); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// splitMember is the member of a split input's value, in Martian's
// invocation form, that holds the collection the call splits.
const splitMember = "split"

// mapEntryLeaves is the entry input p's value raw with each of its file
// leaves mapped by fn. A split input, one of the invocation's SplitArgs, is
// {"split": <collection>}, each element of which is a value of p's type.
func mapEntryLeaves(tbl *types.Table, p *syntax.StructMember, raw json.RawMessage, split bool, fn types.Transform) (any, error) {
	v, err := types.DecodeJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("decode entry input %s: %w", p.Id, err)
	}

	apply := func(v any) (any, error) {
		out, err := tbl.Apply([]*syntax.StructMember{p}, map[string]any{p.Id: v}, fn)
		if err != nil {
			return nil, fmt.Errorf("entry input %s: %w", p.Id, err)
		}

		return out[p.Id], nil
	}

	if !split {
		return apply(v)
	}

	obj, _ := types.AsObject(v)
	out := slices.Clone(obj)

	for i, m := range obj {
		if m.Key != splitMember {
			continue
		}

		if out[i].Value, err = mapElements(m.Value, apply); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// mapElements is the collection v, an array or an object, with each element
// mapped by fn, in order.
func mapElements(v any, fn func(any) (any, error)) (any, error) {
	if arr, ok := v.([]any); ok {
		out := make([]any, len(arr))

		for i, e := range arr {
			var err error
			if out[i], err = fn(e); err != nil {
				return nil, err
			}
		}

		return out, nil
	}

	obj, ok := types.AsObject(v)
	if !ok {
		return v, nil
	}

	out := slices.Clone(obj)

	for i, m := range obj {
		var err error
		if out[i].Value, err = fn(m.Value); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// EntryFileReaders are the stage nodes a binding of which reads a file
// value of the call's arguments, and the pipeline, by its Fqid, when its
// outs do. Where a split input can hold a file they are every stage node and
// the pipeline: the witness holds that input's literal, not a value of each
// type (Source.Witness), so which nodes read a file a launch gives it is
// not known.
func (g *Graph) EntryFileReaders() (map[string]bool, error) {
	out := map[string]bool{}

	splits, err := g.splitsFiles()
	if err != nil {
		return nil, err
	}

	if splits {
		out[g.Fqid()] = true
		for fqid := range g.stages {
			out[fqid] = true
		}

		return out, nil
	}

	all, err := g.entryFileValues()
	if err != nil {
		return nil, err
	}

	values := map[string]int{}
	for i, l := range all {
		values[l.Value] = i
	}

	for fqid, st := range g.stages {
		found := map[int]bool{}

		for _, rb := range st.ResolvedInputs() {
			if err := collectValues(rb.Exp, values, found); err != nil {
				return nil, err
			}
		}

		if len(found) > 0 {
			out[fqid] = true
		}
	}

	outs, err := g.outsEntryFiles(values)
	if err != nil {
		return nil, err
	}

	if len(outs) > 0 {
		out[g.Fqid()] = true
	}

	return out, nil
}

// splitsFiles reports whether the type of an input the call splits holds a
// file.
func (g *Graph) splitsFiles() (bool, error) {
	inv, err := g.Invocation()
	if err != nil {
		return false, err
	}

	params, err := g.Params(inv.Call, types.RoleIn)
	if err != nil {
		return false, fmt.Errorf("entry params: %w", err)
	}

	for _, p := range params {
		if !slices.Contains(inv.SplitArgs, p.Id) {
			continue
		}

		files, err := g.Table().HasFiles(p.Tname)
		if err != nil {
			return false, fmt.Errorf("entry input %s: %w", p.Id, err)
		}

		if files {
			return true, nil
		}
	}

	return false, nil
}

// Fqid is the pipeline the invocation calls: the prefix of every node's
// fqid, and the one PLAN's entry files of the pipeline outs are keyed by.
func (g *Graph) Fqid() string {
	return g.root.Fqid
}

// outsEntryFiles are the indices in values of the entry file values the
// pipeline outs read, which OUTS stages: Martian's post-processing reads
// such a file where the value names it.
func (g *Graph) outsEntryFiles(values map[string]int) ([]int, error) {
	ro := g.root.ResolvedOutputs()
	if ro == nil {
		return nil, nil
	}

	found := map[int]bool{}
	if err := collectValues(ro.Exp, values, found); err != nil {
		return nil, fmt.Errorf("pipeline outs: %w", err)
	}

	return slices.Sorted(maps.Keys(found)), nil
}

// namesNoFile reports whether the relative path rel is known to name nothing
// below dir, "" for a dir this process cannot read.
func namesNoFile(dir, rel string) bool {
	if dir == "" {
		return false
	}

	_, err := os.Lstat(filepath.Join(dir, rel))

	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// vetOutsPaths refuses a relative entry file value that is itself a
// pipeline output, unless it names no file below launch, the dir the run was
// launched in ("" where PLAN cannot read it). mrp looks for it below its own
// working dir when it publishes, and publishes a null where it finds none;
// no task shares that dir, so OUTS would publish a null for a file too.
func (g *Graph) vetOutsPaths(launch string) error {
	ro := g.root.ResolvedOutputs()
	if ro == nil || ro.Exp == nil {
		return nil
	}

	all, err := g.entryFileValues()
	if err != nil {
		return err
	}

	relative := map[string]string{}

	for _, l := range all {
		if l.Value != "" && !filepath.IsAbs(l.Value) && !uriScheme.MatchString(l.Value) {
			relative[l.Value] = l.Input
		}
	}

	if len(relative) == 0 {
		return nil
	}

	raw, err := json.Marshal(ro.Exp)
	if err != nil {
		return fmt.Errorf("encode pipeline outs: %w", err)
	}

	v, err := types.DecodeJSON(raw)
	if err != nil {
		return fmt.Errorf("decode pipeline outs: %w", err)
	}

	params, err := g.Params(g.root.Call().DecId, types.RoleOut)
	if err != nil {
		return fmt.Errorf("pipeline outs: %w", err)
	}

	_, err = forkShape{tbl: g.Table(), params: params, typ: ro.Type}.each(v, func(leaf string) (string, error) {
		if input, ok := relative[leaf]; ok && !namesNoFile(launch, leaf) {
			return "", fmt.Errorf("%w: entry input '%s': a pipeline output is this relative path, and no task reads the launch directory; pass an absolute path", ErrEntryFile, input)
		}

		return leaf, nil
	})
	if err != nil {
		return fmt.Errorf("pipeline outs: %w", err)
	}

	return nil
}

// VetHostLeaf refuses a head-node path read in place where the tasks do not
// see the host's paths, as hostPaths says they do, and one that is or holds
// the run's work dir, workDir, whose stage outputs every task would then
// read as an input, the input and the work dir each by its given or its real
// path. A workDir that is a URI holds no host path. The errors name the
// input, not the value.
func VetHostLeaf(l EntryLeaf, hostPaths bool, workDir string) error {
	if !hostPaths {
		return fmt.Errorf("%w: entry input '%s': a head-node path is not read on this profile; pass an s3:// URI", ErrEntryFile, l.Input)
	}

	if !filepath.IsAbs(workDir) {
		return nil
	}

	realWork, err := filepath.EvalSymlinks(workDir)
	if errors.Is(err, fs.ErrNotExist) {
		realWork = workDir
	} else if err != nil {
		return fmt.Errorf("vet entry input '%s': resolve the run's work dir: %w", l.Input, err)
	}

	held, err := holdsAny(shim.NewRoots(l.Value), workDir, realWork)
	if err != nil {
		return fmt.Errorf("%w: entry input '%s' does not resolve: %w", ErrEntryFile, l.Input, unnamed(err))
	}

	if held {
		return fmt.Errorf("%w: entry input '%s' is or holds the run's work dir %s, and every task reads a head-node entry input in place; pass a directory that does not hold it, or run with -work-dir outside it",
			ErrEntryFile, l.Input, workDir)
	}

	return nil
}

// holdsAny reports whether roots hold any of paths.
func holdsAny(roots shim.Roots, paths ...string) (bool, error) {
	for _, p := range paths {
		held, err := roots.Holds(p)
		if err != nil {
			return false, fmt.Errorf("hold %s: %w", p, err)
		}

		if held {
			return true, nil
		}
	}

	return false, nil
}

// unnamed is the cause of the failure err to resolve a value, without the
// value it names.
func unnamed(err error) error {
	if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
		return pe.Err
	}

	if cause := errors.Unwrap(err); cause != nil {
		return cause
	}

	return err
}

// VetEntryLeaf refuses an entry file value a run may not stage. file()
// on the head node fetches any URL Nextflow has a provider for and reads
// any path the head node sees, and an entry value comes from whoever
// launches the run: an s3:// URI is always accepted, a head-node path
// (absolute, or a file: URI) only where hostPaths, and any other scheme only
// where remote. A value holding a character Nextflow's stage-in script
// leaves for bash to expand is refused everywhere. The errors name the
// input, not the value, which may carry a credential.
func VetEntryLeaf(l EntryLeaf, hostPaths, remote bool) error {
	for _, c := range l.Value {
		if c < 0x20 || c == 0x7f || strings.ContainsRune(stageUnsafe, c) {
			shown := "'" + string(c) + "'"
			if c < 0x20 || c == 0x7f {
				shown = fmt.Sprintf("U+%04X", c)
			}

			return fmt.Errorf("%w: entry input '%s': the path contains %s, which Nextflow's task stage-in script leaves unquoted, so bash would expand it and could stage another file; rename the file (a Nextflow staging limitation, see mro2nf's docs/usage.md#file-names-nextflow-cannot-stage)",
				ErrEntryFile, l.Input, shown)
		}
	}

	scheme := fileScheme
	if m := uriScheme.FindStringSubmatch(l.Value); m != nil {
		scheme = strings.ToLower(m[1])
	}

	switch {
	case scheme == "s3", scheme == fileScheme && hostPaths, scheme != fileScheme && remote:
		return nil
	case scheme == fileScheme:
		return fmt.Errorf("%w: entry input '%s': a head-node path is not staged on this profile; pass an s3:// URI", ErrEntryFile, l.Input)
	default:
		return fmt.Errorf("%w: entry input '%s': scheme '%s' is not allowed; pass a path or an s3:// URI, or set params.mro2nf_allow_remote_inputs to true to fetch it",
			ErrEntryFile, l.Input, scheme)
	}
}

// PlanFiles are the entry file values an instance of a node stages: at
// the fork of its roots Key names (DottedKey), the indices into the run's
// EntryLeaves its bindings read. Key names those PLAN writes a fork of
// (TopoRoot.planned), or, where a stage writes others, those it writes
// every fork of: an instance no record of the first kind names, at a fork a
// stage fixes, stages those of the second.
type PlanFiles struct {
	Key    string
	Leaves []int
}

// entryFiles are, per fork of node n's roots PLAN writes, the entry file
// values st's bindings read there (PlanFiles), so a map call over entry
// files stages only its own.
func (g *Graph) entryFiles(st *syntax.CallGraphStage, n TopoNode, wt Topology, planned *plannedForks, leaves map[string]int) ([]PlanFiles, error) {
	if len(leaves) == 0 {
		return nil, nil
	}

	var fed, every []string

	for _, r := range n.Roots {
		i := slices.IndexFunc(wt.Roots, func(x TopoRoot) bool { return x.Fqid == r })
		if i < 0 || !wt.Roots[i].planned() {
			continue
		}

		every = append(every, r)

		if len(wt.Roots[i].Producers) == 0 {
			fed = append(fed, r)
		}
	}

	out, err := g.filesAt(st, fed, planned, leaves)
	if err != nil || !slices.ContainsFunc(out, func(f PlanFiles) bool { return len(f.Leaves) > 0 }) {
		return nil, err
	}

	if len(every) == len(fed) {
		return slices.DeleteFunc(out, func(f PlanFiles) bool { return len(f.Leaves) == 0 }), nil
	}

	own, err := g.filesAt(st, every, planned.every, leaves)

	return append(out, own...), err
}

// filesAt are the entry file values st's bindings read at each fork planned
// for roots, in Martian's specialization of each binding to the fork.
func (g *Graph) filesAt(st *syntax.CallGraphStage, roots []string, planned *plannedForks, leaves map[string]int) ([]PlanFiles, error) {
	r := &resolver{g: g, st: emptyStore{}}

	var out []PlanFiles

	for _, in := range assignments(roots, planned) {
		found := map[int]bool{}

		for _, k := range slices.Sorted(maps.Keys(st.ResolvedInputs())) {
			rb := st.ResolvedInputs()[k]

			exp, _, err := r.specialize(rb.Exp, rb.Type, in.fork)
			if err != nil {
				return nil, fmt.Errorf("input %s of %s at fork %s: %w", k, st.Fqid, in.fork, err)
			}

			if err := collectValues(exp, leaves, found); err != nil {
				return nil, err
			}
		}

		out = append(out, PlanFiles{Key: DottedKey(entryFork{ords: in.ords}.key(roots)), Leaves: slices.Sorted(maps.Keys(found))})
	}

	return out, nil
}

// collectValues adds to found the index in values of every string exp's
// JSON form holds.
func collectValues(exp syntax.Exp, values map[string]int, found map[int]bool) error {
	if exp == nil {
		return nil
	}

	raw, err := json.Marshal(exp)
	if err != nil {
		return fmt.Errorf("encode binding: %w", err)
	}

	v, err := types.DecodeJSON(raw)
	if err != nil {
		return fmt.Errorf("decode binding: %w", err)
	}

	walkStrings(v, func(s string) {
		if i, ok := values[s]; ok {
			found[i] = true
		}
	})

	return nil
}

func walkStrings(v any, visit func(string)) {
	switch x := v.(type) {
	case string:
		visit(x)
	case []any:
		for _, e := range x {
			walkStrings(e, visit)
		}
	case types.Object:
		for _, m := range x {
			walkStrings(m.Value, visit)
		}
	}
}

// StagedEntryFiles maps each entry file value the task staged to the path
// it reads it at: the i-th of ids, an index into the run's EntryLeaves, is
// the one item Nextflow staged in dir/<i+1>/. Nextflow links a file it can
// reach in place, so a link's target is the value's own path, which mrp
// would pass the stage; a file it fetched is read where it was staged.
func (g *Graph) StagedEntryFiles(dir string, ids []int) (map[string]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	leaves, err := g.EntryLeaves()
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(ids))

	for i, id := range ids {
		if id < 0 || id >= len(leaves) {
			return nil, fmt.Errorf("%w %d: the run has %d entry file values", errStagedEntry, id, len(leaves))
		}

		p, err := stagedItem(filepath.Join(dir, strconv.Itoa(i+1)))
		if err != nil {
			return nil, err
		}

		out[leaves[id].Value] = p
	}

	return out, nil
}

// EntryOrigins maps the path of each of files, entry file values the task
// staged below dir (StagedEntryFiles), that is a copy of the task's own to
// the path that identifies it in every task staging the value: the value,
// escaped to one path component, and the file's name. Any other is read at
// the value's own path, which is the same in each.
func EntryOrigins(dir string, files map[string]string) (map[string]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errStagedEntry, err)
	}

	below := abs + string(filepath.Separator)
	out := map[string]string{}

	for value, p := range files {
		if strings.HasPrefix(p, below) {
			out[p] = filepath.Join(string(filepath.Separator), url.PathEscape(value), filepath.Base(p))
		}
	}

	return out, nil
}

// stagedItem is the path the one item staged in dir reads at.
func stagedItem(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errStagedEntry, err)
	}

	if len(entries) != 1 {
		return "", fmt.Errorf("%w: %s holds %d items, want 1", errStagedEntry, dir, len(entries))
	}

	p := filepath.Join(dir, entries[0].Name())

	if target, err := os.Readlink(p); err == nil && filepath.IsAbs(target) {
		return target, nil
	}

	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errStagedEntry, err)
	}

	return abs, nil
}
