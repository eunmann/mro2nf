//go:build e2e

package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/google/go-cmp/cmp"
)

// leafMarkers are the transport-marker prefixes a stage's data.json may carry:
// a plain file (shim.FileMarker) or a staged directory (shim.DirMarker). The
// self-containment check must recognize both, or a directory-only bundle would
// silently pass its assertions.
var leafMarkers = []string{shim.FileMarker, shim.DirMarker}

// cloudConfig forces copy-staging into per-task scratch dirs: no input is
// reachable via a shared absolute path, only via Nextflow's staged copy of the
// channel item — the object-store execution model, simulated locally.
const cloudConfig = `process {
    scratch = true
    stageInMode = 'copy'
    stageOutMode = 'copy'
}
`

func writeCloudConfig(t *testing.T, proj string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(proj, "cloud.config"), []byte(cloudConfig), 0o644); err != nil {
		t.Fatalf("write cloud.config: %v", err)
	}
}

// TestCloudSimCopyStaging is the object-store readiness check (port of the
// file_chain half of cloud_sim.sh): the pipeline must still publish the right
// result under copy-staging, and each stage's output bundle must be
// self-contained — data.json references its files by a relative marker (never
// a host-absolute path) and physically contains them.
func TestCloudSimCopyStaging(t *testing.T) {
	requireTools(t, "nextflow", "java")

	proj := transpile(t, "file_chain")
	writeCloudConfig(t, proj)

	if err := runNextflow(t, proj, "-c", "cloud.config"); err != nil {
		t.Fatal(err)
	}

	var outs, want map[string]any

	readJSON(t, filepath.Join(proj, "results", "pipeline_outs.json"), &outs)

	// Decode the expected map the same way (UseNumber) so both sides are
	// json.Number — a float64 literal would never equal the json.Number got side.
	if err := decodeJSONNumber([]byte(`{"y": 42.0}`), &want); err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff(want, outs); diff != "" {
		t.Errorf("pipeline outs mismatch under copy-staging (-want +got):\n%s", diff)
	}

	assertSelfContainedBundles(t, filepath.Join(proj, "work"))
	assertResumeCachesAll(t, proj, "-c", "cloud.config")
}

// assertResumeCachesAll re-runs proj, which ran with args, with -resume and
// requires every task cached and the same outputs published.
func assertResumeCachesAll(t *testing.T, proj string, args ...string) {
	t.Helper()

	first := publishedOutputs(t, proj)

	if err := runNextflow(t, proj, append(args, "-resume", "-with-trace", "resume.txt")...); err != nil {
		t.Fatalf("-resume: %v", err)
	}

	assertAllCached(t, readTrace(t, filepath.Join(proj, "resume.txt")))

	if diff := cmp.Diff(first, publishedOutputs(t, proj)); diff != "" {
		t.Errorf("-resume published other outputs (-first +resumed):\n%s", diff)
	}
}

// TestCloudSimMapFileMerge: a map call whose callee emits a FILE must carry
// per-fork files through the MERGE bundle, not bare absolute paths into
// deleted fork scratch dirs. (Port of the map_file half of cloud_sim.sh.)
func TestCloudSimMapFileMerge(t *testing.T) {
	requireTools(t, "nextflow", "java")

	proj := transpile(t, "map_file")
	writeCloudConfig(t, proj)

	if err := runNextflow(t, proj, "-c", "cloud.config"); err != nil {
		t.Fatal(err)
	}

	// The txt[] output `fs` publishes as an mrp-style tree: fs/<idx>.txt.
	assertFileContent(t, filepath.Join(proj, "results", "fs", "0.txt"), "val=1")
	assertFileContent(t, filepath.Join(proj, "results", "fs", "1.txt"), "val=2")
}

// TestCloudSimJoinPostsNoStagedFile (#562): under copy-staging, MAKE_SHARDS'
// join posts outs naming the shard files its chunks wrote, which it staged,
// and its work dir, what an object store would receive from it, holds no
// file of its outs but their records: it names each shard by reference.
// ASSEMBLE stages each shard from the chunk task's work dir that wrote it,
// and the run publishes the shards it copied.
func TestCloudSimJoinPostsNoStagedFile(t *testing.T) {
	requireTools(t, "nextflow", "java", "python3")

	proj := transpile(t, "file_tree")
	writeCloudConfig(t, proj)

	if err := runNextflow(t, proj, "-c", "cloud.config", "-with-trace", "trace.txt"); err != nil {
		t.Fatal(err)
	}

	dirs := taskDirs(t, proj)

	if d := cmp.Diff([]string{shim.SkeletonFile, "data.json", "instance.json", "task.json"}, filesBelow(t, filepath.Join(dirs["MAKE_SHARDS_JOIN"][0], "outs"))); d != "" {
		t.Errorf("the join's posted outs hold (-want +got):\n%s", d)
	}

	run := commandRun(t, dirs["ASSEMBLE_MAIN"][0])
	if n := strings.Count(run, "/chunkout/chnk"); n != 3 || !strings.Contains(run, " refs/3/f/L0000") {
		t.Errorf("ASSEMBLE stages %d files from the chunks' work dirs, want each shard by reference:\n%s", n, run)
	}

	for i := range 3 {
		assertFileContent(t, filepath.Join(proj, "results", "report", "shards", strconv.Itoa(i)+".txt"), "shard-"+strconv.Itoa(i))
	}
}

// TestCloudSimSplitEmitsNoStagedFile: under copy-staging, SUM_FWD's split
// forwards GEN's file, which it staged, into each of its three chunk defs,
// and its work dir, what an object store would receive from it, holds no
// copy of it: each chunk def names it by reference. Each chunk and the
// join stage it once, with GEN's output, which they stage as the split
// does, and not again by reference, and the run's total reads it through
// every def.
func TestCloudSimSplitEmitsNoStagedFile(t *testing.T) {
	requireTools(t, "nextflow", "java", "python3")

	proj := transpile(t, "split_forward_file")
	writeCloudConfig(t, proj)

	if err := runNextflow(t, proj, "-c", "cloud.config", "-with-trace", "trace.txt"); err != nil {
		t.Fatal(err)
	}

	dirs := taskDirs(t, proj)

	chunk := []string{shim.SkeletonFile, "chunk.json", "data.json"}
	want := append(slices.Concat(chunk, chunk, chunk), "join.json", "resources.tsv")
	if d := cmp.Diff(want, filesBelow(t, filepath.Join(dirs["SUM_FWD_SPLIT"][0], "chunks"))); d != "" {
		t.Errorf("the split's chunks hold (-want +got):\n%s", d)
	}

	gen := filepath.Join(dirs["GEN_MAIN"][0], "outs", "data")

	for _, task := range append(slices.Clone(dirs["SUM_FWD_MAIN"]), dirs["SUM_FWD_JOIN"]...) {
		if run := commandRun(t, task); strings.Count(run, gen) != 1 || !strings.Contains(run, gen+" in/u1") || strings.Contains(run, " refs/") {
			t.Errorf("%s stages GEN's file other than once, with GEN's output %s:\n%s", task, gen, run)
		}
	}

	var outs map[string]any

	readJSON(t, filepath.Join(proj, "results", "pipeline_outs.json"), &outs)

	if d := cmp.Diff(map[string]any{"total": json.Number("30")}, outs); d != "" {
		t.Errorf("pipeline outs (-want +got):\n%s", d)
	}
}

// stagedRef is the dir a task's script stages a file by reference in.
var stagedRef = regexp.MustCompile(` refs/[0-9]+/`)

func countDistinct(names []string) int {
	slices.Sort(names)

	return len(slices.Compact(names))
}

// taskDirs are the work dirs of a run's tasks, by their process.
func taskDirs(t *testing.T, proj string) map[string][]string {
	t.Helper()

	work := filepath.Join(proj, "work")
	dirs := map[string][]string{}

	for _, r := range readTrace(t, filepath.Join(proj, "trace.txt")) {
		found, err := filepath.Glob(filepath.Join(work, filepath.FromSlash(r.Hash)+"*"))
		if err != nil || len(found) != 1 {
			t.Fatalf("work dir of %s: %v %v", r.Name, found, err)
		}

		proc := strings.Fields(r.Name)[0]
		dirs[proc] = append(dirs[proc], found[0])
	}

	return dirs
}

// filesBelow are the names of the files below dir, in walk order, none if
// dir is missing.
func filesBelow(t *testing.T, dir string) []string {
	t.Helper()

	if !fileExists(dir) {
		return nil
	}

	var names []string

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, filepath.Base(path))
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return names
}

// commandRun is the script Nextflow ran a task with, which stages its
// inputs.
func commandRun(t *testing.T, dir string) string {
	t.Helper()

	run, err := os.ReadFile(filepath.Join(dir, ".command.run"))
	if err != nil {
		t.Fatal(err)
	}

	return string(run)
}

// assertSelfContainedBundles walks the work tree's data.json files and checks
// the bundle contract: every leaf marker (file or directory) is a relative
// bundle path (never absolute), the referenced leaf exists beside the
// data.json, and at least one such bundle exists at all (so the check cannot
// green-skip).
func assertSelfContainedBundles(t *testing.T, work string) {
	t.Helper()

	found := false

	walkErr := filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "data.json" {
			return err
		}

		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}

		if !containsAnyMarker(string(raw)) {
			return nil
		}

		// The marker must be a relative bundle path, not an absolute one.
		for _, m := range leafMarkers {
			if strings.Contains(string(raw), `"`+m+`/`) {
				t.Errorf("absolute path in bundle marker (%s)", path)
			}
		}

		for _, rel := range bundleMarkers(raw) {
			if !fileExists(filepath.Join(filepath.Dir(path), rel)) {
				t.Errorf("bundle leaf %s missing beside %s", rel, path)

				continue
			}

			found = true
		}

		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", work, walkErr)
	}

	if !found {
		t.Error("no self-contained leaf bundle found under work/")
	}
}

// containsAnyMarker reports whether s carries either transport-marker prefix.
func containsAnyMarker(s string) bool {
	for _, m := range leafMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}

	return false
}

// bundleMarkers extracts the relative paths of every top-level leaf marker
// (file or directory) in a data.json document (non-object documents carry no
// top-level markers).
func bundleMarkers(raw []byte) []string {
	var doc map[string]any

	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}

	var rels []string

	for _, v := range doc {
		if s, ok := v.(string); ok {
			if rel, _, isMarker := shim.CutMarker(s); isMarker {
				rels = append(rels, rel)
			}
		}
	}

	return rels
}

// TestCloudSimSplitWritesASharedFileOnce: under copy-staging, with an entry
// file its tasks stage as copies of their own, as an s3:// one on a run with
// no mount, SHARD's split writes each file its chunk defs name once, in the
// first def to name it, and none its args name; each chunk stages by
// reference the files of other defs its own def names and no other; and the
// run publishes what one reading the entry file in place does, whose jobs
// TestMrpDiff compares with mrp's.
func TestCloudSimSplitWritesASharedFileOnce(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	reads := writeTestFile(t, filepath.Join(t.TempDir(), "reads.txt"), "reads")
	runs := map[bool]string{}

	for _, inPlace := range []bool{true, false} {
		proj := transpile(t, "split_shared_files")
		writeCloudConfig(t, proj)
		writeParams(t, proj, map[string]any{"reads": reads})

		if err := runNextflow(t, proj, "-c", "cloud.config", "-params-file", "params.json", "--mro2nf_host_in_place", strconv.FormatBool(inPlace), "-with-trace", "trace.txt"); err != nil {
			t.Fatal(err)
		}

		runs[inPlace] = proj
	}

	if d := cmp.Diff(publishedOutputs(t, runs[true]), publishedOutputs(t, runs[false])); d != "" {
		t.Errorf("outputs (-entry file in place +staged):\n%s", d)
	}

	dirs := taskDirs(t, runs[false])

	written := map[string]int{}
	for _, name := range filesBelow(t, filepath.Join(dirs["SHARD_SPLIT"][0], "chunks")) {
		written[name]++
	}

	for name, want := range map[string]int{"shared.txt": 1, "pair.txt": 1, "x.txt": 1, "inner.txt": 1, "own.txt": 5, "f.txt": 0, "reads.txt": 0} {
		if written[name] != want {
			t.Errorf("the split's chunk defs hold %d files %s, want %d", written[name], name, want)
		}
	}

	byRef := map[string]int{}
	for _, dir := range dirs["SHARD_MAIN"] {
		script, err := os.ReadFile(filepath.Join(dir, ".command.sh"))
		if err != nil {
			t.Fatal(err)
		}

		_, rest, _ := strings.Cut(string(script), "'chunkout/")
		chunk, _, _ := strings.Cut(rest, "'")
		byRef[chunk] = countDistinct(stagedRef.FindAllString(commandRun(t, dir), -1))
	}

	// Of the defs before its own: inner.txt, then shared.txt, pair.txt and
	// shared_dir as each names them.
	if d := cmp.Diff(map[string]int{"chnk0": 0, "chnk1": 1, "chnk2": 2, "chnk3": 4, "chnk4": 3}, byRef); d != "" {
		t.Errorf("files each chunk stages by reference (-want +got):\n%s", d)
	}
}
