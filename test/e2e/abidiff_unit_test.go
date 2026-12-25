package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/test/divergence"
	"github.com/google/go-cmp/cmp"
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))

	return hex.EncodeToString(sum[:])
}

// TestABINormalizeCanonicalJSON checks the compact form keeps key order and
// every number's source token, so key order, int-vs-float and big-int
// precision stay visible.
func TestABINormalizeCanonicalJSON(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "key_order_kept", in: `{"b": 1, "a": {"y": true, "x": null}}`, want: `{"b":1,"a":{"y":true,"x":null}}`},
		{name: "float_token_kept", in: `{"x": 1.0}`, want: `{"x":1.0}`},
		{name: "exponent_token_kept", in: `{"x": 1e6}`, want: `{"x":1e6}`},
		{name: "big_int_exact", in: `{"x": 9007199254740993}`, want: `{"x":9007199254740993}`},
		{name: "html_not_escaped", in: `{"x": "<a&b>"}`, want: `{"x":"<a&b>"}`},
		{name: "relative_path_verbatim", in: `{"x": "input/a.txt"}`, want: `{"x":"input/a.txt"}`},
		{name: "array_order_kept", in: `[3, 1, 2]`, want: `[3,1,2]`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := abiNormalizer{}.normalize([]byte(tc.in))
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}

			if got != tc.want {
				t.Errorf("normalize(%s) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

// TestABINormalizeIntVsFloatDiffer guards the class of bug the differential
// exists for (#238, #245): an int where mrp passes a float must not normalize
// away.
func TestABINormalizeIntVsFloatDiffer(t *testing.T) {
	asInt, err := abiNormalizer{}.normalize([]byte(`{"x": 1000000}`))
	if err != nil {
		t.Fatal(err)
	}

	asFloat, err := abiNormalizer{}.normalize([]byte(`{"x": 1000000.0}`))
	if err != nil {
		t.Fatal(err)
	}

	if asInt == asFloat {
		t.Errorf("1000000 and 1000000.0 both normalize to %s", asInt)
	}
}

func TestABINormalizeRejectsMalformed(t *testing.T) {
	for _, in := range []string{`{"x": `, `{"x": 1} {"y": 2}`, `{"x": 1}]`, `[1, 2`} {
		if _, err := (abiNormalizer{}).normalize([]byte(in)); err == nil {
			t.Errorf("normalize(%q) succeeded, want an error", in)
		}
	}
}

// TestABINormalizePaths checks each path rewrite: existing files and dirs
// become content identity plus the basename the stage sees, absent paths under
// the invocation's own files dir lose only that host prefix, and anything else
// stays verbatim.
func TestABINormalizePaths(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "chnk0", "files")
	file := writeTestFile(t, filepath.Join(dir, "up", "reads.txt"), "ACGT")
	writeTestFile(t, filepath.Join(dir, "tree", "a.txt"), "x")
	ownFile := writeTestFile(t, filepath.Join(own, "out.bam"), "BAM")

	link := filepath.Join(dir, "staged", "link.txt")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}

	treeSum, err := hashDirTree(filepath.Join(dir, "tree"))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "file", in: file, want: "file:" + sha256Hex("ACGT") + ":reads.txt"},
		{name: "symlink_keeps_link_basename", in: link, want: "file:" + sha256Hex("ACGT") + ":link.txt"},
		{name: "own_file", in: ownFile, want: "file:" + sha256Hex("BAM") + ":out.bam"},
		{name: "dir", in: filepath.Join(dir, "tree"), want: "dir:" + treeSum + ":tree"},
		{name: "absent_under_own_files", in: filepath.Join(own, "sub", "gone.bam"), want: "<files>/sub/gone.bam"},
		{name: "absent_elsewhere_verbatim", in: filepath.Join(dir, "gone.txt"), want: filepath.Join(dir, "gone.txt")},
		{name: "absent_in_job_tmp", in: filepath.Join(dir, "join-u0123abcdef", "tmp", "s", "gone.txt"), want: "<join>/tmp/s/gone.txt"},
		{name: "own_prefix_needs_separator", in: own + "x/y", want: own + "x/y"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := abiNormalizer{ownFiles: []string{own}}.path(tc.in)
			if err != nil {
				t.Fatalf("path: %v", err)
			}

			if got != tc.want {
				t.Errorf("path(%s) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

// TestABINormalizeSameContentAcrossHosts checks two runtimes that hand a stage
// the same bytes under different host dirs normalize equal, and that a content
// difference does not.
func TestABINormalizeSameContentAcrossHosts(t *testing.T) {
	mrpFile := writeTestFile(t, filepath.Join(t.TempDir(), "ps", "files", "ref.bin"), "data")
	nfFile := writeTestFile(t, filepath.Join(t.TempDir(), "work", "ab", "ref.bin"), "data")
	other := writeTestFile(t, filepath.Join(t.TempDir(), "ref.bin"), "different")

	norm := func(p string) string {
		got, err := abiNormalizer{}.normalize([]byte(`{"ref": "` + p + `"}`))
		if err != nil {
			t.Fatal(err)
		}

		return got
	}

	if a, b := norm(mrpFile), norm(nfFile); a != b {
		t.Errorf("same content normalized differently:\n%s\n%s", a, b)
	}

	if norm(mrpFile) == norm(other) {
		t.Errorf("different content normalized equal: %s", norm(other))
	}
}

func TestHashDirTree(t *testing.T) {
	build := func(t *testing.T, files map[string]string, emptyDirs ...string) string {
		t.Helper()

		dir := t.TempDir()
		for rel, content := range files {
			writeTestFile(t, filepath.Join(dir, rel), content)
		}

		for _, d := range emptyDirs {
			if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		return dir
	}

	sum := func(t *testing.T, dir string) string {
		t.Helper()

		s, err := hashDirTree(dir)
		if err != nil {
			t.Fatal(err)
		}

		return s
	}

	base := sum(t, build(t, map[string]string{"a.txt": "x", "sub/b.txt": "y"}))

	if got := sum(t, build(t, map[string]string{"a.txt": "x", "sub/b.txt": "y"})); got != base {
		t.Errorf("identical trees hash differently")
	}

	variants := map[string]string{
		"content":   sum(t, build(t, map[string]string{"a.txt": "x", "sub/b.txt": "z"})),
		"name":      sum(t, build(t, map[string]string{"a.txt": "x", "sub/c.txt": "y"})),
		"empty_dir": sum(t, build(t, map[string]string{"a.txt": "x", "sub/b.txt": "y"}, "empty")),
	}
	for name, got := range variants {
		if got == base {
			t.Errorf("%s change did not change the tree hash", name)
		}
	}

	target := build(t, map[string]string{"a.txt": "x", "sub/b.txt": "y"})
	link := filepath.Join(t.TempDir(), "link")

	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if got := sum(t, link); got != base {
		t.Errorf("symlinked root hashes differently from the tree it points at")
	}

	dangling := func(t *testing.T, to string) string {
		t.Helper()

		dir := build(t, map[string]string{"a.txt": "x", "sub/b.txt": "y"})
		if err := os.Symlink(to, filepath.Join(dir, "gone")); err != nil {
			t.Fatal(err)
		}

		return sum(t, dir)
	}

	if a, b := dangling(t, "/nonexistent"), dangling(t, "/nonexistent"); a != b || a == base {
		t.Errorf("a tree holding a dangling link hashes %s and %s, want equal and unlike the tree without it", a, b)
	}

	if dangling(t, "/nonexistent") == dangling(t, "/elsewhere") {
		t.Errorf("dangling links to different targets hash alike")
	}
}

// TestHashDirTreeFollowsDirLinks: a link inside a tree to a directory hashes
// as the directory its reader lists through it, so mrp's tree, which keeps
// the link, and mro2nf's copy, which holds the directory, hash alike (#665).
// A link back to a directory that holds it hashes as its target; a tree that
// comes back to itself with no such link has no finite form and fails.
func TestHashDirTreeFollowsDirLinks(t *testing.T) {
	linked := t.TempDir()
	writeTestFile(t, filepath.Join(linked, "sub", "inner.txt"), "inner")

	if err := os.Symlink("sub", filepath.Join(linked, "sub_link")); err != nil {
		t.Fatal(err)
	}

	copied := t.TempDir()
	writeTestFile(t, filepath.Join(copied, "sub", "inner.txt"), "inner")
	writeTestFile(t, filepath.Join(copied, "sub_link", "inner.txt"), "inner")

	a, err := hashDirTree(linked)
	if err != nil {
		t.Fatalf("hash the tree holding the link: %v", err)
	}

	b, err := hashDirTree(copied)
	if err != nil {
		t.Fatal(err)
	}

	if a != b {
		t.Errorf("a link to a directory hashes %s, its copy %s; want equal", a, b)
	}

	looped := func(target string) string {
		cycle := t.TempDir()
		if err := os.Symlink(target, filepath.Join(cycle, "loop")); err != nil {
			t.Fatal(err)
		}

		sum, err := hashDirTree(cycle)
		if err != nil {
			t.Fatalf("hash a tree with a link to %s: %v", target, err)
		}

		return sum
	}

	if a, b := looped("."), looped("."); a != b || a == looped("loop") {
		t.Errorf("trees linking to their own root hash %s and %s, want equal and unlike one holding a link to itself", a, b)
	}

	through := t.TempDir()
	inner := filepath.Join(through, "outer", "inner")
	writeTestFile(t, filepath.Join(inner, "x.txt"), "x")

	if err := os.Symlink("..", filepath.Join(inner, "up")); err != nil {
		t.Fatal(err)
	}

	if _, err := hashDirTree(inner); !errors.Is(err, errTreeCycle) {
		t.Errorf("a tree that holds itself below a link hashes with %v, want %v", err, errTreeCycle)
	}
}

// TestABINormalizeKeyRules checks ignore-key and ceil-number touch only the
// named top-level key of the named file.
func TestABINormalizeKeyRules(t *testing.T) {
	divs := abiRules{keys: []divergence.ABIMatcher{
		{Fixtures: []string{"f"}, File: argsFile, Rule: divergence.ABIIgnoreKey, Key: "__special"},
		{Fixtures: []string{"f"}, File: argsFile, Rule: divergence.ABICeilNumber, Key: "__threads"},
	}}

	const doc = `{"__special":"gpu","__threads":0.5,"__mem_gb":0.5,"x":{"__special":"gpu","__threads":0.5}}`

	cases := []struct {
		file string
		want string
	}{
		{argsFile, `{"__threads":1,"__mem_gb":0.5,"x":{"__special":"gpu","__threads":0.5}}`},
		{outsFile, doc},
	}

	for _, tc := range cases {
		got, err := newABINormalizer(nil, tc.file, divs).normalize([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", tc.file, err)
		}

		if got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.file, got, tc.want)
		}
	}

	pairs := []struct {
		mrp, nf string
		equal   bool
	}{
		{"0.5", "1", true},
		{"0.5", "2", false},
		{"0.5", "1.0", false},
		{"1", "1.0", false},
		{"1.0", "1", false},
		{"2", "2", true},
	}

	for _, p := range pairs {
		mrp, err := newABINormalizer(nil, argsFile, divs).normalize([]byte(`{"__threads":` + p.mrp + `}`))
		if err != nil {
			t.Fatal(err)
		}

		nf, err := newABINormalizer(nil, argsFile, divs).normalize([]byte(`{"__threads":` + p.nf + `}`))
		if err != nil {
			t.Fatal(err)
		}

		if equal := mrp == nf; equal != p.equal {
			t.Errorf("__threads %s vs %s: equal=%v, want %v", p.mrp, p.nf, equal, p.equal)
		}
	}

	if _, err := newABINormalizer(nil, argsFile, divs).normalize([]byte(`{"__threads":"1"}`)); !errors.Is(err, errABIMeta) {
		t.Errorf("ceil-number on a string: err=%v, want errABIMeta", err)
	}
}

type abiGroupCount struct {
	Group string
	N     int
}

func groupCounts(invs []abiInvocation) []abiGroupCount {
	counts := map[string]int{}
	for _, inv := range invs {
		counts[inv.group()]++
	}

	out := make([]abiGroupCount, 0, len(counts))
	for g, n := range counts {
		out = append(out, abiGroupCount{g, n})
	}

	slices.SortFunc(out, func(a, b abiGroupCount) int { return strings.Compare(a.Group, b.Group) })

	return out
}

// TestCollectMrpInvocations reads a real mrp pipestance: a split stage's split,
// three chunks and join all ran, while the non-split REPORT ran only chnk0 (its
// split/ and join/ dirs hold bookkeeping no stage code saw).
func TestCollectMrpInvocations(t *testing.T) {
	invs, err := collectMrpInvocations(filepath.Join("..", "..", "testdata", "split_test", "expected"), abiRules{})
	if err != nil {
		t.Fatalf("collect: %v", err)
	}

	want := []abiGroupCount{{"REPORT main", 1}, {"SUM_SQUARES join", 1}, {"SUM_SQUARES main", 3}, {"SUM_SQUARES split", 1}}
	if diff := cmp.Diff(want, groupCounts(invs)); diff != "" {
		t.Errorf("invocation groups (-want +got):\n%s", diff)
	}

	allocs, files := map[string][]string{}, map[string]map[string]string{}
	for _, inv := range invs {
		allocs[inv.group()] = append(allocs[inv.group()], inv.Files[jobInfoFile])
		files[inv.group()] = inv.Files
	}

	for _, want := range []struct{ group, file, value string }{
		{"SUM_SQUARES split", argsFile, `{"values":[1,2,3]}`},
		{"SUM_SQUARES split", outsFile, absentMeta},
		{"SUM_SQUARES split", chunkDefsFile, absentMeta},
		{"SUM_SQUARES join", chunkDefsFile, `[{"value":1},{"value":2},{"value":3}]`},
		{"SUM_SQUARES join", stageDefsFile, absentMeta},
	} {
		if got := files[want.group][want.file]; got != want.value {
			t.Errorf("%s %s = %s, want %s", want.group, want.file, got, want.value)
		}
	}

	for _, want := range []struct{ group, file string }{
		{"SUM_SQUARES split", stageDefsFile}, {"SUM_SQUARES join", chunkOutsFile},
	} {
		if got := files[want.group][want.file]; got == "" || got == absentMeta {
			t.Errorf("%s has no %s: %q", want.group, want.file, got)
		}
	}

	const chunk = `{"threads":1,"memGB":1,"vmemGB":4}`

	wantAllocs := map[string][]string{
		"REPORT main":       {`{"threads":0.5,"memGB":1,"vmemGB":4}`},
		"SUM_SQUARES split": {`{"threads":1,"memGB":2}`},
		"SUM_SQUARES main":  {chunk, chunk, chunk},
		"SUM_SQUARES join":  {`{"threads":1,"memGB":2}`},
	}
	if diff := cmp.Diff(wantAllocs, allocs); diff != "" {
		t.Errorf("_jobinfo allocations (-want +got):\n%s", diff)
	}
}

// TestABINormalizeAllocation checks a _jobinfo reduces to the allocation the
// stage reads, in a fixed member order with number tokens kept, whatever host
// facts and member order each runtime writes.
func TestABINormalizeAllocation(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "mrp_member_order_and_host_facts",
			in:   `{"name": "P.S.fork0.chnk0", "pid": 7, "host": "h", "cwd": "/x/files", "threads": 0.5, "memGB": 1.5, "vmemGB": 4.5, "invocation": {"call": "P"}}`,
			want: `{"threads":0.5,"memGB":1.5,"vmemGB":4.5}`,
		},
		{
			name: "mre_sorted_members",
			in:   `{"cwd": "/w/main/files", "memGB": 1.5, "name": "P.main", "threads": 0.5, "vmemGB": 4.5}`,
			want: `{"threads":0.5,"memGB":1.5,"vmemGB":4.5}`,
		},
		{name: "float_token_kept", in: `{"threads": 1.0, "memGB": 1, "vmemGB": 4}`, want: `{"threads":1.0,"memGB":1,"vmemGB":4}`},
		{name: "omitted_key_absent", in: `{"threads": 1, "memGB": 2}`, want: `{"threads":1,"memGB":2}`},
		{name: "nested_keys_ignored", in: `{"invocation": {"threads": 9}}`, want: `{}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := abiNormalizer{}.normalizeAllocation([]byte(tc.in))
			if err != nil {
				t.Fatalf("normalizeAllocation: %v", err)
			}

			if got != tc.want {
				t.Errorf("normalizeAllocation(%s) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}

	for _, in := range []string{`[1]`, `{"threads": `} {
		if _, err := (abiNormalizer{}).normalizeAllocation([]byte(in)); err == nil {
			t.Errorf("normalizeAllocation(%q) succeeded, want an error", in)
		}
	}
}

func TestMrpStageName(t *testing.T) {
	cases := []struct {
		name, src, want string
	}{
		{name: "plain", src: "@include \"p.mro\"\n\ncall WRITE_BAM(\n    x = 1,\n)\n", want: "WRITE_BAM"},
		{name: "alias", src: "@include \"p.mro\"\n\ncall WRITE_BAM as MULTI_WRITE_BAM(\n    x = 1,\n)\n", want: "WRITE_BAM"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fork := t.TempDir()
			writeTestFile(t, filepath.Join(fork, "_invocation"), tc.src)

			got, err := mrpStageName(fork)
			if err != nil {
				t.Fatalf("mrpStageName: %v", err)
			}

			if got != tc.want {
				t.Errorf("mrpStageName = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestMrpStageNameEmptyInvocation: a fork whose _invocation mrp left empty
// (zip_runtime's NULL_OTHER past its shorter source) is named from the
// pipestance source's call graph.
func TestMrpStageNameEmptyInvocation(t *testing.T) {
	ps := t.TempDir()
	writeTestFile(t, filepath.Join(ps, "_mrosource"), "stage PAIR(\n    in  int a,\n    out int b,\n    src py \"p\",\n)\n\n"+
		"pipeline Z(\n    out int b,\n)\n{\n    call PAIR as NULL_OTHER(\n        a = 1,\n    )\n\n    return (\n        b = NULL_OTHER.b,\n    )\n}\n\ncall Z()\n")

	writeTestFile(t, filepath.Join(ps, "Z", "NULL_OTHER", "fork0", "_invocation"), "")

	if got, err := mrpStageName(filepath.Join(ps, "Z", "NULL_OTHER", "fork0")); err != nil || got != "PAIR" {
		t.Errorf("mrpStageName = %q, %v, want PAIR", got, err)
	}
}

// TestCollectNextflowInvocations reads mre's per-task metadata dirs, counting
// only tasks that exited 0.
func TestCollectNextflowInvocations(t *testing.T) {
	proj := t.TempDir()
	task := func(hash, exit, phase, stage string) {
		dir := filepath.Join(proj, "work", "ab", hash)
		writeTestFile(t, filepath.Join(dir, ".exitcode"), exit)
		writeTestFile(t, filepath.Join(dir, phase, mreStageFile), stage)
		writeTestFile(t, filepath.Join(dir, phase, argsFile), `{"n": 3}`)
		writeTestFile(t, filepath.Join(dir, phase, outsFile), `{"total": 6}`)
		writeTestFile(t, filepath.Join(dir, phase, jobInfoFile), `{"memGB": 1, "threads": 1, "vmemGB": 4}`)
	}

	task("ok1", "0", phaseMain, "SUM")
	task("ok2", "0\n", phaseJoin, "SUM")
	task("failed", "1", phaseMain, "SUM")
	// `mre stage` names a main job's metadata dir as mrp names the chunk.
	task("chunk", "0", "chnk03", "SUM")

	invs, err := collectNextflowInvocations(proj, abiRules{})
	if err != nil {
		t.Fatalf("collect: %v", err)
	}

	want := []abiGroupCount{{"SUM join", 1}, {"SUM main", 2}}
	if diff := cmp.Diff(want, groupCounts(invs)); diff != "" {
		t.Errorf("invocation groups (-want +got):\n%s", diff)
	}

	for _, inv := range invs {
		if got := inv.Files[jobInfoFile]; got != `{"threads":1,"memGB":1,"vmemGB":4}` {
			t.Errorf("%s _jobinfo = %s, want the allocation in threads, memGB, vmemGB order", inv.Origin, got)
		}
	}

	task("anon", "0", phaseMain, "")

	if _, err := collectNextflowInvocations(proj, abiRules{}); !errors.Is(err, errABIMeta) {
		t.Errorf("empty stage name: err = %v, want errABIMeta", err)
	}
}

func TestDiffABI(t *testing.T) {
	inv := func(stage, phase, args, origin string) abiInvocation {
		return abiInvocation{Stage: stage, Phase: phase, Origin: origin, Files: map[string]string{
			argsFile: args, outsFile: absentMeta, jobInfoFile: `{"memGB":1}`,
		}}
	}
	with := func(i abiInvocation, file, value string) abiInvocation {
		i.Files[file] = value

		return i
	}

	mrp := []abiInvocation{
		inv("S", phaseMain, `{"i":0}`, "mrp/chnk0"),
		inv("S", phaseMain, `{"i":1}`, "mrp/chnk1"),
		inv("S", phaseMain, `{"i":1}`, "mrp/chnk2"),
	}

	cases := []struct {
		name    string
		nf      []abiInvocation
		reports []string
	}{
		{
			name: "same_multiset_any_order",
			nf: []abiInvocation{
				inv("S", phaseMain, `{"i":1}`, "nf/c"), inv("S", phaseMain, `{"i":0}`, "nf/a"),
				inv("S", phaseMain, `{"i":1}`, "nf/b"),
			},
		},
		{
			name:    "duplicate_missing",
			nf:      []abiInvocation{inv("S", phaseMain, `{"i":0}`, "nf/a"), inv("S", phaseMain, `{"i":1}`, "nf/b")},
			reports: []string{"S main: 3 mrp vs 2 nextflow", "mrp      mrp/chnk2"},
		},
		{
			name: "value_differs",
			nf: []abiInvocation{
				inv("S", phaseMain, `{"i":0}`, "nf/a"), inv("S", phaseMain, `{"i":1}`, "nf/b"),
				inv("S", phaseMain, `{"i":1.0}`, "nf/c"),
			},
			reports: []string{"mrp      mrp/chnk2", "nextflow nf/c", "_args (-mrp +nextflow)", "1.0"},
		},
		{
			name: "allocation_differs",
			nf: []abiInvocation{
				inv("S", phaseMain, `{"i":0}`, "nf/a"), inv("S", phaseMain, `{"i":1}`, "nf/b"),
				with(inv("S", phaseMain, `{"i":1}`, "nf/c"), jobInfoFile, `{"memGB":2}`),
			},
			reports: []string{"mrp      mrp/chnk", "nextflow nf/c", "_jobinfo (-mrp +nextflow)", `\"memGB\": 2`},
		},
		{
			name: "extra_phase_on_one_side",
			nf: []abiInvocation{
				inv("S", phaseMain, `{"i":0}`, "nf/a"), inv("S", phaseMain, `{"i":1}`, "nf/b"),
				inv("S", phaseMain, `{"i":1}`, "nf/c"), inv("S", phaseJoin, `{}`, "nf/j"),
			},
			reports: []string{"S join: 0 mrp vs 1 nextflow"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(diffABI(mrp, tc.nf), "\n")

			if len(tc.reports) == 0 && got != "" {
				t.Fatalf("unexpected report:\n%s", got)
			}

			for _, want := range tc.reports {
				if !strings.Contains(got, want) {
					t.Errorf("report lacks %q:\n%s", want, got)
				}
			}
		})
	}
}

// abiPair is one CONS main invocation as mrp leaves it in a pipestance and as
// mre leaves it in a Nextflow project.
type abiPair struct {
	ps, proj string
}

// The _jobinfo of an abiPair's two sides: the same allocation, written as
// each runtime writes it.
const (
	mrpJobInfo = `{"name": "P.CONS.fork0.chnk0", "pid": 7, "host": "h", "threads": 1, "memGB": 1, "vmemGB": 4}`
	nfJobInfo  = `{"cwd": "/w/main/files", "memGB": 1, "name": "P.main", "threads": 1, "vmemGB": 4}`
)

func writeABIPair(t *testing.T, mrpArgs, nfArgs string) abiPair {
	t.Helper()

	return writeABIPairJobInfo(t, mrpArgs, nfArgs, mrpJobInfo, nfJobInfo)
}

func writeABIPairJobInfo(t *testing.T, mrpArgs, nfArgs, mrpInfo, nfInfo string) abiPair {
	t.Helper()

	p := abiPair{ps: t.TempDir(), proj: t.TempDir()}
	fork := filepath.Join(p.ps, "P", "CONS", "fork0")
	chunk := filepath.Join(fork, "chnk0-u1c28cb18e6")
	task := filepath.Join(p.proj, "work", "ab", "cdef1234")

	writeTestFile(t, filepath.Join(fork, "_invocation"), "call CONS(\n    s = PROD.s,\n)\n")
	writeTestFile(t, filepath.Join(chunk, jobInfoFile), mrpInfo)
	writeTestFile(t, filepath.Join(chunk, argsFile), mrpArgs)
	writeTestFile(t, filepath.Join(chunk, outsFile), `{"keys": ["b", "a"]}`)
	writeTestFile(t, filepath.Join(task, ".exitcode"), "0")
	writeTestFile(t, filepath.Join(task, phaseMain, mreStageFile), "CONS")
	writeTestFile(t, filepath.Join(task, phaseMain, jobInfoFile), nfInfo)
	writeTestFile(t, filepath.Join(task, phaseMain, argsFile), nfArgs)
	writeTestFile(t, filepath.Join(task, phaseMain, outsFile), `{"keys":["b","a"]}`)

	return p
}

func (p abiPair) diff(t *testing.T, allow divergence.Allowlist, fixture string) string {
	t.Helper()

	reports, err := diffStageABI(allow, fixture, p.ps, p.proj)
	if err != nil {
		t.Fatal(err)
	}

	return strings.Join(reports, "\n")
}

// TestABIComparesChunkFiles: the chunk defs a split returns, and the defs and
// outs of the chunks its join reads, fail the comparison where they differ or
// only one side has them.
func TestABIComparesChunkFiles(t *testing.T) {
	allow := mustAllowlist(t)

	for _, file := range []string{stageDefsFile, chunkDefsFile, chunkOutsFile} {
		for _, tc := range []struct {
			name, nf string
			want     string
		}{
			{name: "agree", nf: `[{"n":1},{"n":2}]`},
			{name: "chunk_order", nf: `[{"n":2},{"n":1}]`, want: file + " (-mrp +nextflow)"},
			{name: "missing", want: absentMeta},
		} {
			t.Run(file+"/"+tc.name, func(t *testing.T) {
				p := writeABIPair(t, `{"n": 1}`, `{"n": 1}`)
				writeTestFile(t, filepath.Join(p.ps, "P", "CONS", "fork0", "chnk0-u1c28cb18e6", file), `[{"n": 1}, {"n": 2}]`)

				if tc.nf != "" {
					writeTestFile(t, filepath.Join(p.proj, "work", "ab", "cdef1234", phaseMain, file), tc.nf)
				}

				if got := p.diff(t, allow, "fx"); (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
					t.Errorf("reports %q, want %q", got, tc.want)
				}
			})
		}
	}
}

// TestABIChunkOutsNeverWritten: a file a chunk declares but never writes is
// the same to the join in either runtime's chunk dir, and differs under
// another chunk or name.
func TestABIChunkOutsNeverWritten(t *testing.T) {
	n := newABINormalizer(nil, chunkOutsFile, abiRules{})

	for in, want := range map[string]string{
		"/ps/P/S/fork0/chnk1-u1f342d3ca8/files/report.txt":     "<chnk1>/files/report.txt",
		"/work/da/7e2066f2534efdf7cffb/chnk1/files/report.txt": "<chnk1>/files/report.txt",
		"/work/da/7e2066f2534efdf7cffb/chnk2/files/report.txt": "<chnk2>/files/report.txt",
		"/work/da/7e2066f2534efdf7cffb/chnk1/files/other.txt":  "<chnk1>/files/other.txt",
		"/work/da/7e2066f2534efdf7cffb/other/report.txt":       "/work/da/7e2066f2534efdf7cffb/other/report.txt",
	} {
		if got, err := n.path(in); err != nil || got != want {
			t.Errorf("path(%s) = %s, %v, want %s", in, got, err, want)
		}
	}

	const chunk = "/ps/P/S/fork0/chnk1-u1f342d3ca8/files/report.txt"

	if got, err := newABINormalizer(nil, argsFile, abiRules{}).path(chunk); err != nil || got != chunk {
		t.Errorf("in _args path(%s) = %s, %v, want it verbatim", chunk, got, err)
	}
}

// TestABIComparesKeyOrder compares the consumer _args a real mrp 4a558e7 run
// gave a stage whose struct input's producer wrote {"b": 1, "a": 2}, which mrp
// passes in that order, with _args holding the same values: under the
// checked-in allowlist the comparison fails on sorted keys, on any fixture, and
// passes on the producer's order (#366).
func TestABIComparesKeyOrder(t *testing.T) {
	const mrpArgs = `{"__mem_gb": 1, "__threads": 1, "__vmem_gb": 4, "m": {"y": 2, "z": 1}, "s": {"b": 1, "a": 2}}`

	sorted := writeABIPair(t, mrpArgs, `{"__mem_gb":1,"__threads":1,"__vmem_gb":4,"m":{"y":2,"z":1},"s":{"a":2,"b":1}}`)
	agreeing := writeABIPair(t, mrpArgs, `{"__mem_gb":1,"__threads":1,"__vmem_gb":4,"m":{"y":2,"z":1},"s":{"b":1,"a":2}}`)
	allow := mustAllowlist(t)

	cases := []struct {
		name    string
		pair    abiPair
		fixture string
		want    string
	}{
		{"sorted", sorted, "nested_struct", "CONS main"},
		{"sorted_other_fixture", sorted, "file_min", "CONS main"},
		{"producer_order", agreeing, "nested_struct", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.pair.diff(t, allow, tc.fixture)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("reports %q, want %q", got, tc.want)
			}
		})
	}
}

// TestABIKeyEntryScopedAndStale checks a key-matcher entry excuses its key in
// the fixtures it names and nowhere else, that removing it fails the
// comparison, and that the comparison reports it once it excuses nothing.
func TestABIKeyEntryScopedAndStale(t *testing.T) {
	allow, err := divergence.Parse([]byte(`{"divergences": [{"id": "special-dropped", "kind": "abi",
		"feature": "f", "summary": "s", "justification": "j", "issue": 1, "evidence": ["TestMrpDiff"],
		"abi": {"fixtures": ["fx"], "file": "_args", "rule": "ignore-key", "key": "__special"}}]}`))
	if err != nil {
		t.Fatal(err)
	}

	differ := writeABIPair(t, `{"__special": "gpu", "n": 1}`, `{"n": 1}`)
	same := writeABIPair(t, `{"n": 1}`, `{"n": 1}`)

	cases := []struct {
		name    string
		pair    abiPair
		fixture string
		allow   divergence.Allowlist
		want    string
	}{
		{"excused", differ, "fx", allow, ""},
		{"other_fixture", differ, "other", allow, "CONS main"},
		{"entry_removed", differ, "fx", allow.Without("special-dropped"), "CONS main"},
		{"stale", same, "fx", allow, "special-dropped excuses nothing in fx"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.pair.diff(t, tc.allow, tc.fixture)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("reports %q, want %q", got, tc.want)
			}
		})
	}
}

// TestABIComparesJobInfoAllocation checks a stage whose _args agree still
// differs when its _jobinfo allocation does (#397), as when #243 rounded the
// memory a stage reads up to whole GB, and that a _jobinfo key-matcher entry
// excuses its key and nothing else.
func TestABIComparesJobInfoAllocation(t *testing.T) {
	allow, err := divergence.Parse([]byte(`{"divergences": [{"id": "mem-rounded", "kind": "abi",
		"feature": "f", "summary": "s", "justification": "j", "issue": 1, "evidence": ["TestMrpDiff"],
		"abi": {"fixtures": ["fx"], "file": "_jobinfo", "rule": "ceil-number", "key": "memGB"}}]}`))
	if err != nil {
		t.Fatal(err)
	}

	const args = `{"__mem_gb": 1.5, "n": 1}`

	pair := func(mrpAlloc, nfAlloc string) abiPair {
		return writeABIPairJobInfo(t, args, args,
			`{"name": "P.CONS.fork0.chnk0", "pid": 7, `+mrpAlloc+`}`, `{"cwd": "/w/main/files", `+nfAlloc+`}`)
	}

	rounded := pair(`"threads": 1, "memGB": 1.5, "vmemGB": 4.5`, `"memGB": 2, "threads": 1, "vmemGB": 4.5`)

	const allocDiff = jobInfoFile + " (-mrp +nextflow)"

	cases := []struct {
		name    string
		pair    abiPair
		fixture string
		want    []string
	}{
		{"agree", pair(`"threads": 1, "memGB": 1.5, "vmemGB": 4.5`, `"memGB": 1.5, "threads": 1, "vmemGB": 4.5`), "other", nil},
		{"mem_rounded", rounded, "other", []string{allocDiff, `"memGB": 2`}},
		{"mem_rounded_excused", rounded, "fx", nil},
		{"stale", pair(`"threads": 1, "memGB": 2, "vmemGB": 5`, `"memGB": 2, "threads": 1, "vmemGB": 5`), "fx", []string{"mem-rounded excuses nothing in fx"}},
		{"threads_int_vs_float", pair(`"threads": 1, "memGB": 1.5`, `"memGB": 1.5, "threads": 1.0`), "other", []string{allocDiff, `"threads": 1.0`}},
		{"vmem_missing", pair(`"threads": 1, "memGB": 2, "vmemGB": 5`, `"memGB": 2, "threads": 1`), "other", []string{allocDiff, `"vmemGB": 5`}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.pair.diff(t, allow, tc.fixture)
			if (len(tc.want) == 0) != (got == "") {
				t.Fatalf("reports %q, want %q", got, tc.want)
			}

			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("reports %q, want %q", got, w)
				}
			}

			if strings.Contains(got, argsFile+" (") {
				t.Errorf("reports an _args diff for agreeing _args: %q", got)
			}
		})
	}
}
