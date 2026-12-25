package e2e

// The per-stage ABI differential (#348): every stage phase that ran under mrp
// must have a twin under mro2nf whose _args, _outs, chunk files and _jobinfo
// allocation (abiFiles) are identical after normalization, and vice versa.
// Invocations are matched as a multiset per (stage, phase) rather than
// through the task graph, because orchestration between stages is not a
// contract. This file carries no build tag so its unit tests run under
// `make test`; mrpdiff_test.go drives it against live runs.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/eunmann/mro2nf/internal/job"
	"github.com/eunmann/mro2nf/test/divergence"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/syntax"
)

const (
	phaseSplit = "split"
	phaseMain  = "main"
	phaseJoin  = "join"

	argsFile    = "_args"
	outsFile    = "_outs"
	jobInfoFile = "_jobinfo"

	// stageDefsFile is the chunk defs a split returns; chunkDefsFile and
	// chunkOutsFile are what its join reads of the chunks.
	stageDefsFile = "_stage_defs"
	chunkDefsFile = "_chunk_defs"
	chunkOutsFile = "_chunk_outs"

	// mreStageFile is the stage name mre records beside the adapter metadata
	// (internal/shim stageNameFile).
	mreStageFile = "_mre_stage"

	// absentMeta stands in for a metadata file a phase does not have (a split
	// phase has no _outs on either runtime, and only a join has _chunk_defs).
	absentMeta = "<absent>"
)

// errABIMeta reports metadata the differential cannot attribute or decode.
var errABIMeta = errors.New("stage metadata")

// errNoStageInvocation reports an mrp fork dir with no _invocation: mrp
// never invoked a stage there.
var errNoStageInvocation = errors.New("no stage invocation")

// abiFiles are the metadata files compared of each phase, in report order.
var abiFiles = []string{argsFile, outsFile, stageDefsFile, chunkDefsFile, chunkOutsFile, jobInfoFile}

// abiInvocation is one stage phase as the stage saw it: each of its abiFiles
// normalized to canonical JSON, _jobinfo to its allocation, or absentMeta.
// Origin locates it for reports only.
type abiInvocation struct {
	Stage  string
	Phase  string
	Files  map[string]string
	Origin string
}

func (inv abiInvocation) group() string { return inv.Stage + " " + inv.Phase }

func (inv abiInvocation) value() string {
	values := make([]string, len(abiFiles))
	for i, name := range abiFiles {
		values[i] = inv.Files[name]
	}

	return strings.Join(values, "\x00")
}

// jobInfoAllocation are the _jobinfo keys a stage reads its allocation from:
// martian.py's get_threads_allocation and get_memory_allocation read threads
// and memGB, and the Go adapter's GetJobInfo exposes vmemGB as well.
var jobInfoAllocation = []string{"threads", "memGB", "vmemGB"}

// abiRules are the allowlist entries the ABI comparison of one fixture
// applies.
type abiRules struct {
	keys []divergence.ABIMatcher
}

// abiRulesFor collects the entries of allow that apply to fixture.
func abiRulesFor(allow divergence.Allowlist, fixture string) abiRules {
	var r abiRules

	for _, e := range allow.ABI(fixture) {
		r.keys = append(r.keys, *e.ABI)
	}

	return r
}

// abiNormalizer rewrites one metadata file's JSON into a form that is equal
// across runtimes exactly when the stage saw equal values.
type abiNormalizer struct {
	// ownFiles are the spellings of the invocation's own files dir. Each runtime
	// assigns that dir itself, so a path under it is host-specific by
	// construction; the rest of the path is what the stage chose.
	ownFiles []string
	// chunkOuts is set for a join's _chunk_outs, whose paths lie in the files
	// dirs of its chunks, just as host-specific.
	chunkOuts  bool
	ignoreKeys []string
	ceilKeys   []string
}

// chunkFilesPath matches a path in a chunk's files dir, which mrp suffixes
// with the job's own id.
var chunkFilesPath = regexp.MustCompile(`/(chnk\d+)(?:-u[0-9a-f]+)?(/files(?:/.*)?)$`)

// jobTempPath matches a path in a main or join job's tmp dir, which each
// runtime removes once the job completes (internal/job removeTemp).
var jobTempPath = regexp.MustCompile(`/(join|chnk\d+)(?:-u[0-9a-f]+)?(/tmp/.*)$`)

// jobTempRel is s, a path that does not exist, from the job's own dir on
// where it is one in a job's tmp dir, and s elsewhere: the two runtimes keep
// a job's dir at different paths, and both remove its tmp dir.
func jobTempRel(s string) string {
	if m := jobTempPath.FindStringSubmatch(s); m != nil {
		return "<" + m[1] + ">" + m[2]
	}

	return s
}

func newABINormalizer(ownFiles []string, file string, rules abiRules) abiNormalizer {
	n := abiNormalizer{ownFiles: ownFiles, chunkOuts: file == chunkOutsFile}

	for _, m := range rules.keys {
		if m.File != file {
			continue
		}

		switch m.Rule {
		case divergence.ABIIgnoreKey:
			n.ignoreKeys = append(n.ignoreKeys, m.Key)
		case divergence.ABICeilNumber:
			n.ceilKeys = append(n.ceilKeys, m.Key)
		}
	}

	return n
}

// topLevelKeys applies the key-scoped rules to a decoded document's top-level
// object; nested keys of the same name are left alone.
func (n abiNormalizer) topLevelKeys(v any) (any, error) {
	obj, ok := v.(jsonObject)
	if !ok {
		return v, nil
	}

	obj = slices.DeleteFunc(obj, func(m jsonMember) bool { return slices.Contains(n.ignoreKeys, m.Key) })

	for i, m := range obj {
		if !slices.Contains(n.ceilKeys, m.Key) {
			continue
		}

		num, isNum := m.Value.(json.Number)
		if !isNum {
			return nil, fmt.Errorf("%w: %s is %v, not a number", errABIMeta, m.Key, m.Value)
		}

		f, err := num.Float64()
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errABIMeta, m.Key, err)
		}

		if f != math.Trunc(f) {
			obj[i].Value = json.Number(strconv.FormatFloat(math.Ceil(f), 'f', -1, 64))
		}
	}

	return obj, nil
}

// normalize decodes raw with numbers kept as their source token (an int-vs-float
// change is exactly what the differential must catch) and objects in member
// order (a stage sees key order too), rewrites path strings, and re-encodes it.
func (n abiNormalizer) normalize(raw []byte) (string, error) {
	v, err := decodeOrderedJSON(raw)
	if err != nil {
		return "", fmt.Errorf("decode: %w", err)
	}

	v, err = n.topLevelKeys(v)
	if err != nil {
		return "", err
	}

	v, err = mapJSONStrings(v, n.path)
	if err != nil {
		return "", err
	}

	return encodeOrderedJSON(v)
}

// normalizeAllocation reduces a _jobinfo document to its jobInfoAllocation
// members, in that order, with number tokens kept: the adapter reads each by
// key, so the runtimes' member orders are no difference.
func (n abiNormalizer) normalizeAllocation(raw []byte) (string, error) {
	v, err := decodeOrderedJSON(raw)
	if err != nil {
		return "", fmt.Errorf("decode: %w", err)
	}

	obj, ok := v.(jsonObject)
	if !ok {
		return "", fmt.Errorf("%w: _jobinfo is %T, not an object", errABIMeta, v)
	}

	var alloc jsonObject

	for _, key := range jobInfoAllocation {
		if i := slices.IndexFunc(obj, func(m jsonMember) bool { return m.Key == key }); i >= 0 {
			alloc = append(alloc, obj[i])
		}
	}

	kept, err := n.topLevelKeys(alloc)
	if err != nil {
		return "", err
	}

	return encodeOrderedJSON(kept)
}

// path replaces an absolute path that exists with its content identity plus the
// basename the stage sees, and an absent one under the invocation's own files
// dir, or a chunk's in _chunk_outs, with its files-relative remainder, and one
// under a job's tmp dir with its remainder below the job's own dir. Every
// other string is kept verbatim.
func (n abiNormalizer) path(s string) (string, error) {
	if !filepath.IsAbs(s) {
		return s, nil
	}

	info, err := os.Stat(s)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return n.ownFilesRel(s), nil
	case err != nil:
		return "", fmt.Errorf("stat %s: %w", s, err)
	case info.IsDir():
		sum, err := hashDirTree(s)
		if err != nil {
			return "", err
		}

		return "dir:" + sum + ":" + filepath.Base(s), nil
	default:
		sum, err := hashFileContent(s)
		if err != nil {
			return "", err
		}

		return "file:" + sum + ":" + filepath.Base(s), nil
	}
}

func (n abiNormalizer) ownFilesRel(s string) string {
	rest, own := n.ownFilesRest(s)

	if m := chunkFilesPath.FindStringSubmatch(s); m != nil && n.chunkOuts && !own {
		return "<" + m[1] + ">" + m[2]
	}

	switch {
	case !own:
		return jobTempRel(s)
	case rest == "":
		return "<files>"
	default:
		return "<files>/" + rest
	}
}

// ownFilesRest reports whether s lies in the invocation's own files dir, and
// its path below that dir.
func (n abiNormalizer) ownFilesRest(s string) (string, bool) {
	for _, own := range n.ownFiles {
		if s == own {
			return "", true
		}

		if rest, ok := strings.CutPrefix(s, own+"/"); ok {
			return rest, true
		}
	}

	return "", false
}

func hashFileContent(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:]), nil
}

// errTreeCycle reports a directory tree a link inside makes infinite.
var errTreeCycle = errors.New("a link inside the tree reaches its own ancestor")

// hashDirTree hashes a directory's relative entry names (empty subdirs
// included) and file contents in lexical walk order, as a reader sees the
// tree through its links: through a symlinked root, and a link inside to a
// directory as that directory, which mrp passes as its producer wrote it and
// mro2nf as a copy (#665). A link inside that reaches nothing, or a directory
// that holds it, hashes as its target text, which a reader under either
// runtime reads (#624).
func hashDirTree(dir string) (string, error) {
	h := sha256.New()

	if err := hashTreeEntry(h, dir, ".", map[string]bool{}); err != nil {
		return "", fmt.Errorf("hash tree %s: %w", dir, err)
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashTreeEntry writes to h the entry at p, named rel in its tree, and every
// entry below it. open holds the real paths of the directories p lies in.
// hash.Hash.Write never returns an error.
func hashTreeEntry(h hash.Hash, p, rel string, open map[string]bool) error {
	info, err := os.Stat(p)
	if err != nil {
		if target, linkErr := os.Readlink(p); linkErr == nil {
			_, _ = fmt.Fprintf(h, "l %s %s\n", rel, target)

			return nil
		}

		return fmt.Errorf("stat %s: %w", p, err)
	}

	if !info.IsDir() {
		sum, err := hashFileContent(p)
		if err != nil {
			return err
		}

		_, _ = fmt.Fprintf(h, "f %s %s\n", rel, sum)

		return nil
	}

	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", p, err)
	}

	if open[resolved] {
		if target, err := os.Readlink(p); err == nil {
			_, _ = fmt.Fprintf(h, "l %s %s\n", rel, target)

			return nil
		}

		return fmt.Errorf("%s: %w", p, errTreeCycle)
	}

	open[resolved] = true
	defer delete(open, resolved)

	_, _ = fmt.Fprintf(h, "d %s\n", rel)

	entries, err := os.ReadDir(p)
	if err != nil {
		return fmt.Errorf("read dir %s: %w", p, err)
	}

	for _, e := range entries {
		if err := hashTreeEntry(h, filepath.Join(p, e.Name()), filepath.Join(rel, e.Name()), open); err != nil {
			return err
		}
	}

	return nil
}

// readABIInvocation reads and normalizes one phase metadata dir. _args and
// _jobinfo are required (both runtimes write them before the stage runs); any
// other missing file is recorded as absent so a phase that has one on only one
// side still differs.
func readABIInvocation(stage, phase, meta string, ownFiles []string, rules abiRules) (abiInvocation, error) {
	inv := abiInvocation{Stage: stage, Phase: phase, Files: map[string]string{}, Origin: meta}

	for _, name := range abiFiles {
		raw, err := os.ReadFile(filepath.Join(meta, name))
		if name != argsFile && name != jobInfoFile && errors.Is(err, fs.ErrNotExist) {
			inv.Files[name] = absentMeta

			continue
		}

		if err != nil {
			return abiInvocation{}, fmt.Errorf("read %s: %w", name, err)
		}

		n := newABINormalizer(ownFiles, name, rules)
		normalize := n.normalize

		if name == jobInfoFile {
			normalize = n.normalizeAllocation
		}

		norm, err := normalize(raw)
		if err != nil {
			return abiInvocation{}, fmt.Errorf("normalize %s/%s: %w", meta, name, err)
		}

		inv.Files[name] = norm
	}

	return inv, nil
}

var (
	// mrpPhaseDir matches mrp's phase dirs, which carry a -u<uuid> suffix behind a
	// plain-named symlink on current mrp and none on older pipestances.
	mrpPhaseDir = regexp.MustCompile(`^(split|join|chnk[0-9]+)(-u[0-9a-f]+)?$`)
	// mrpInvocationCall reads the callable from a fork's _invocation, which
	// mrp writes as `call <STAGE>(` or `call <STAGE> as <ALIAS>(`, and a
	// mapped pipeline's fork as `map call <PIPELINE>(`.
	mrpInvocationCall = regexp.MustCompile(`(?m)^(?:map\s+)?call\s+(\w+)(?:\s+as\s+\w+)?\s*\(`)
)

// collectMrpInvocations walks an mrp pipestance for every phase that ran. A
// phase ran when it has a _jobinfo: mrp also lays out split/ and join/ dirs for
// a non-split stage, holding bookkeeping _args/_outs no stage code saw.
func collectMrpInvocations(ps string, rules abiRules) ([]abiInvocation, error) {
	var invs []abiInvocation

	err := filepath.WalkDir(ps, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		m := mrpPhaseDir.FindStringSubmatch(d.Name())
		if !d.IsDir() || m == nil || !regularFileExists(filepath.Join(p, "_jobinfo")) {
			return nil
		}

		fork := filepath.Dir(p)

		stage, err := mrpStageName(fork)
		if err != nil {
			return err
		}

		phase := m[1]
		if job.IsChunkName(phase) {
			phase = phaseMain
		}

		own := []string{filepath.Join(p, "files"), filepath.Join(fork, m[1], "files")}

		inv, err := readABIInvocation(stage, phase, p, own, rules)
		if err != nil {
			return err
		}

		invs = append(invs, inv)

		return filepath.SkipDir
	})
	if err != nil {
		return nil, fmt.Errorf("collect mrp invocations: %w", err)
	}

	return invs, nil
}

func mrpStageName(fork string) (string, error) {
	src, err := os.ReadFile(filepath.Join(fork, "_invocation"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s: %w", errNoStageInvocation, fork, err)
	}

	if err != nil {
		return "", fmt.Errorf("read stage invocation: %w", err)
	}

	// mrp leaves _invocation empty for a fork an input of which read a
	// missing element (a zipped split past a shorter source).
	if len(src) == 0 {
		return mrpGraphStage(fork)
	}

	m := mrpInvocationCall.FindSubmatch(src)
	if m == nil {
		return "", fmt.Errorf("%w: no call in %s/_invocation", errABIMeta, fork)
	}

	return string(m[1]), nil
}

// mrpGraphStage is the stage of fork's node in the call graph of the
// pipestance's source (mrpForkNode).
func mrpGraphStage(fork string) (string, error) {
	stage, ok, err := mrpForkNode(fork)

	switch {
	case err != nil:
		return "", err
	case !ok:
		return "", fmt.Errorf("%w: %s is a fork of no stage", errABIMeta, fork)
	default:
		return stage, nil
	}
}

// mrpForkNode looks fork's node up in the call graph of the pipestance's
// source, _mrosource in the nearest dir above fork that has one, the
// node's fqid being its dir below that one: the stage it runs, and false
// for a pipeline's fork.
func mrpForkNode(fork string) (string, bool, error) {
	node := filepath.Dir(fork)

	for ps := filepath.Dir(node); ps != filepath.Dir(ps); ps = filepath.Dir(ps) {
		src, err := os.ReadFile(filepath.Join(ps, "_mrosource"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", false, fmt.Errorf("read pipestance source: %w", err)
		}

		var p syntax.Parser

		_, _, ast, err := p.ParseSourceBytes(src, "_mrosource", []string{ps}, false)
		if err != nil {
			return "", false, fmt.Errorf("%w: %s: %w", errABIMeta, ps, err)
		}

		graph, err := ast.MakePipelineCallGraph("", ast.Call)
		if err != nil {
			return "", false, fmt.Errorf("%w: %s: %w", errABIMeta, ps, err)
		}

		rel, err := filepath.Rel(ps, node)
		if err != nil {
			return "", false, fmt.Errorf("%w: %w", errABIMeta, err)
		}

		// A fork within one of a map call over keys lies below its dir.
		nodes := graph.NodeClosure()
		for strings.HasPrefix(filepath.Base(rel), "fork") && nodes[strings.ReplaceAll(rel, string(filepath.Separator), ".")] == nil {
			rel = filepath.Dir(rel)
		}

		switch n := nodes[strings.ReplaceAll(rel, string(filepath.Separator), ".")].(type) {
		case *syntax.CallGraphStage:
			return n.Call().DecId, true, nil
		case *syntax.CallGraphPipeline:
			return n.Call().DecId, false, nil
		default:
			return "", false, fmt.Errorf("%w: %s is no node of %s/_mrosource", errABIMeta, node, ps)
		}
	}

	return "", false, fmt.Errorf("%w: no pipestance source above %s", errABIMeta, fork)
}

// collectNextflowInvocations reads every phase mre ran in a Nextflow work dir
// (<work>/<xx>/<hash>/<phase>/). Only tasks that exited 0 count: a retried
// attempt leaves its failed task dir behind, and that run's outputs never
// reached the pipeline.
func collectNextflowInvocations(proj string, rules abiRules) ([]abiInvocation, error) {
	stamps, err := filepath.Glob(filepath.Join(proj, "work", "*", "*", "*", mreStageFile))
	if err != nil {
		return nil, fmt.Errorf("glob stage stamps: %w", err)
	}

	invs := make([]abiInvocation, 0, len(stamps))

	for _, stamp := range stamps {
		meta := filepath.Dir(stamp)

		exit, err := os.ReadFile(filepath.Join(filepath.Dir(meta), ".exitcode"))
		if err != nil || strings.TrimSpace(string(exit)) != "0" {
			continue
		}

		phase := filepath.Base(meta)
		if job.IsChunkName(phase) {
			phase = phaseMain
		}

		if !slices.Contains([]string{phaseSplit, phaseMain, phaseJoin}, phase) {
			return nil, fmt.Errorf("%w: %s is not a phase dir", errABIMeta, meta)
		}

		stage, err := os.ReadFile(stamp)
		if err != nil {
			return nil, fmt.Errorf("read stage name: %w", err)
		}

		if len(stage) == 0 {
			return nil, fmt.Errorf("%w: empty stage name in %s", errABIMeta, stamp)
		}

		inv, err := readABIInvocation(string(stage), phase, meta, []string{filepath.Join(meta, "files")}, rules)
		if err != nil {
			return nil, err
		}

		invs = append(invs, inv)
	}

	return invs, nil
}

func regularFileExists(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.Mode().IsRegular()
}

// diffStageABI compares every stage phase of the mrp pipestance ps with the
// Nextflow project proj, applying the allowlist entries that cover fixture. It
// also reports each fixture-scoped entry whose removal would change nothing, so
// an entry cannot outlive the divergence it excuses.
func diffStageABI(allow divergence.Allowlist, fixture, ps, proj string) ([]string, error) {
	reports, err := diffStageABIUnder(abiRulesFor(allow, fixture), ps, proj)
	if err != nil {
		return nil, err
	}

	for _, e := range allow.ABI(fixture) {
		without, err := diffStageABIUnder(abiRulesFor(allow.Without(e.ID), fixture), ps, proj)
		if err != nil {
			return nil, err
		}

		if slices.Equal(without, reports) {
			reports = append(reports, fmt.Sprintf("allowlist entry %s excuses nothing in %s; delete it or narrow its fixtures", e.ID, fixture))
		}
	}

	return reports, nil
}

func diffStageABIUnder(rules abiRules, ps, proj string) ([]string, error) {
	groups, err := stageABIGroups(rules, ps, proj)
	if err != nil {
		return nil, err
	}

	return inGroupOrder(groups), nil
}

// stageABIGroups compares every stage phase of the mrp pipestance ps with the
// Nextflow project proj under rules, a report per differing (stage, phase)
// group keyed by the group.
func stageABIGroups(rules abiRules, ps, proj string) (map[string]string, error) {
	mrp, err := collectMrpInvocations(ps, rules)
	if err != nil {
		return nil, err
	}

	nf, err := collectNextflowInvocations(proj, rules)
	if err != nil {
		return nil, err
	}

	return diffABIGroups(mrp, nf), nil
}

// diffABI reports each (stage, phase) group whose invocation multisets
// differ, in group order.
func diffABI(mrp, nf []abiInvocation) []string {
	return inGroupOrder(diffABIGroups(mrp, nf))
}

func inGroupOrder(reports map[string]string) []string {
	out := make([]string, 0, len(reports))
	for _, k := range slices.Sorted(maps.Keys(reports)) {
		out = append(out, reports[k])
	}

	return out
}

// diffABIGroups is diffABI's reports keyed by their (stage, phase) group.
func diffABIGroups(mrp, nf []abiInvocation) map[string]string {
	groups := map[string]*[2][]abiInvocation{}

	for side, invs := range [][]abiInvocation{mrp, nf} {
		for _, inv := range invs {
			g := groups[inv.group()]
			if g == nil {
				g = &[2][]abiInvocation{}
				groups[inv.group()] = g
			}

			g[side] = append(g[side], inv)
		}
	}

	reports := map[string]string{}

	for k, g := range groups {
		if r := diffABIGroup(k, g[0], g[1]); r != "" {
			reports[k] = r
		}
	}

	return reports
}

// diffABIGroup lists the invocations without a twin on the other side, then
// diffs the first unmatched pair (in value order, which lines chunks up).
func diffABIGroup(key string, mrp, nf []abiInvocation) string {
	onlyMrp, onlyNF := unmatchedInvocations(mrp, nf), unmatchedInvocations(nf, mrp)
	if len(onlyMrp) == 0 && len(onlyNF) == 0 {
		return ""
	}

	var b strings.Builder

	fmt.Fprintf(&b, "%s: %d mrp vs %d nextflow invocations; without a twin:\n", key, len(mrp), len(nf))

	for _, inv := range onlyMrp {
		fmt.Fprintf(&b, "  mrp      %s\n", inv.Origin)
	}

	for _, inv := range onlyNF {
		fmt.Fprintf(&b, "  nextflow %s\n", inv.Origin)
	}

	if len(onlyMrp) > 0 && len(onlyNF) > 0 {
		for _, name := range abiFiles {
			if d := cmp.Diff(indentJSON(onlyMrp[0].Files[name]), indentJSON(onlyNF[0].Files[name])); d != "" {
				fmt.Fprintf(&b, "  %s (-mrp +nextflow):\n%s", name, d)
			}
		}
	}

	return b.String()
}

// unmatchedInvocations returns the members of a with no twin left in b, in
// value order.
func unmatchedInvocations(a, b []abiInvocation) []abiInvocation {
	left := make(map[string]int, len(b))
	for _, inv := range b {
		left[inv.value()]++
	}

	sorted := slices.Clone(a)
	slices.SortFunc(sorted, func(x, y abiInvocation) int {
		return strings.Compare(x.value()+x.Origin, y.value()+y.Origin)
	})

	var out []abiInvocation

	for _, inv := range sorted {
		if left[inv.value()] > 0 {
			left[inv.value()]--

			continue
		}

		out = append(out, inv)
	}

	return out
}

// indentJSON pretty-prints a canonical value so a diff shows the differing
// fields line by line; the absent marker is not JSON and passes through.
func indentJSON(s string) string {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(s), "", "  "); err != nil {
		return s
	}

	return buf.String()
}
