package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/internal/job"
	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types/typestest"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/core"
)

// writeDefs writes a split's chunks dir at chunks below the cwd for defs,
// each the args of one chunk, and returns its references: the
// bundle naming a file, "<" and the bundle holding it.
func writeDefs(t *testing.T, defs []map[string]any, fields ...string) []string {
	t.Helper()

	var stage core.StageDefs

	for _, d := range defs {
		args := core.LazyArgumentMap{}

		for k, v := range d {
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}

			args[k] = raw
		}

		stage.ChunkDefs = append(stage.ChunkDefs, &core.ChunkDef{Args: args})
	}

	refs, err := writeChunksDir("chunks", &stage, typestest.Fields(t, fields...), untypedWriter())
	if err != nil {
		t.Fatal(err)
	}

	out := make([]string, len(refs))

	for i, r := range refs {
		f := strings.Split(r, "\t")
		out[i] = f[0] + "<" + f[1]
	}

	return out
}

// filesNamed are the paths, below dir, of the files named name.
func filesNamed(t *testing.T, dir, name string) []string {
	t.Helper()

	var found []string

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == name {
			found = append(found, path)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return found
}

// TestChunkDefsShareAFile: a file several chunk defs name, at any position
// of any param, is written once, in the first def's bundle to name it, which
// the others name it in; files of one name that two defs each name their own
// of stay two; and the join reads each file at one path.
func TestChunkDefsShareAFile(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)

	shared, dir := filepath.Join(work, "shared.txt"), filepath.Join(work, "d")
	own := []string{filepath.Join(work, "0", "own.txt"), filepath.Join(work, "2", "own.txt")}

	for _, p := range []string{filepath.Join(dir, "in.txt"), own[0], own[1], shared} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		writeTestFile(t, p, p)
	}

	refs := writeDefs(t, []map[string]any{
		{"f": own[0]},
		{"f": shared, "g": shared, "d": dir},
		{"f": own[1], "fs": []string{shared}},
		{"m": map[string]string{"k": shared}, "d": dir},
	}, "f file", "g file", "fs file[]", "m map<file>", "d path")

	if d := cmp.Diff([]string{"chunks/chnk2<chunks/chnk1", "chunks/chnk3<chunks/chnk1", "chunks/chnk3<chunks/chnk1"}, refs); d != "" {
		t.Errorf("references, each its def and the def holding the file (-want +got):\n%s", d)
	}

	for name, n := range map[string]int{"shared.txt": 1, "in.txt": 1, "own.txt": 2} {
		if found := filesNamed(t, "chunks", name); len(found) != n {
			t.Errorf("the chunk defs hold %s %d times, want %d: %v", name, len(found), n, found)
		}
	}

	staged, err := shim.NewStaged("chunks")
	if err != nil {
		t.Fatal(err)
	}

	leaves, err := staged.Leaves()
	if err != nil {
		t.Fatal(err)
	}

	defs, _, err := readChunksDir("chunks", leaves)
	if err != nil {
		t.Fatal(err)
	}

	at := filepath.Join(work, filesNamed(t, "chunks", "shared.txt")[0])

	for i, key := range map[int]string{1: "g", 2: "fs", 3: "m"} {
		if got := string(defs.ChunkDefs[i].Args[key]); !strings.Contains(got, `"`+at+`"`) {
			t.Errorf("chunk %d's %s reads %s, want %s", i, key, got, at)
		}
	}
}

// entryFwdMRO forwards the run's entry file through FWD's split triad.
const entryFwdMRO = `filetype txt;

stage FWD(
    in  txt x,
    out txt y,
    src exec "fwd.sh",
) split (
    in  txt c,
    out txt z,
)

pipeline P(
    in  txt reads,
    out txt y,
)
{
    call FWD(
        x = self.reads,
    )

    return (
        y = FWD.y,
    )
}

call P(
    reads = "s3://bucket/reads.txt",
)
`

// runEntryFwd runs FWD's split triad, its exec code script, each task in a
// dir of its own that stages the entry file as a copy, and returns that dir's
// parent.
func runEntryFwd(t *testing.T, script string) string {
	t.Helper()

	dir, work := t.TempDir(), t.TempDir()
	mro := writeTestFile(t, filepath.Join(dir, "pipeline.mro"), entryFwdMRO)

	if err := os.WriteFile(filepath.Join(dir, "fwd.sh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	step := func(task string, links map[string]string, argv ...string) {
		t.Helper()

		at := filepath.Join(work, task)
		if err := os.MkdirAll(filepath.Join(at, "entry", "1"), 0o755); err != nil {
			t.Fatal(err)
		}

		t.Chdir(at)
		writeTestFile(t, filepath.Join("entry", "1", "reads.txt"), "7\n")
		writeTestFile(t, "leaves", "0\n")
		linkAll(t, work, links)

		if _, err := mreIn(t, mro, append([]string{"stage", "-node", "P.FWD", "-leaves", "leaves", "-refs", "refs", "-args", "args", "-work", ".", "-phase"}, argv...)...); err != nil {
			t.Fatalf("%s: %v", task, err)
		}
	}

	step("sp", nil, job.PhaseSplit, "-o", "chunks", "-out-refs", "chunk_refs")

	join := map[string]string{"chunks/join.json": "sp/chunks/join.json"}

	// As the driver stages what a chunk's def names in another's bundle.
	links := map[string]map[string]string{"chnk0": {}, "chnk1": {}}
	for r := range strings.FieldsSeq(strings.ReplaceAll(readText(t, "chunk_refs"), "\t", ":")) {
		f := strings.Split(r, ":")
		links[filepath.Base(f[0])]["refs/1/"+f[2]] = filepath.Join("sp", f[1], f[2])
	}

	for _, c := range []string{"chnk0", "chnk1"} {
		links[c]["chunk/"+c] = "sp/chunks/" + c
		step(c, links[c], job.PhaseMain, "-chunk", "chunk/"+c, "-o", "chunkout/"+c, "-out-refs", "chunkout_refs")

		join["chunks/"+c], join["chunkouts/"+c] = "sp/chunks/"+c, c+"/chunkout/"+c
	}

	step("jn", join, append([]string{job.PhaseJoin, "-chunks", "chunks", "-chunkouts", "chunkouts"}, posted(".")...)...)

	return work
}

// jobPaths are the distinct values of key in the JSON files a job was given.
func jobPaths(t *testing.T, key string, files ...string) []string {
	t.Helper()

	var found []string

	var walk func(v any)

	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for k, e := range x {
				if p, ok := e.(string); ok && strings.Contains(key, k) {
					found = append(found, p)
				}
			}
		}
	}

	for _, f := range files {
		var v any
		if err := json.Unmarshal([]byte(readText(t, f)), &v); err != nil {
			t.Fatal(err)
		}

		walk(v)
	}

	slices.Sort(found)

	return slices.Compact(found)
}

// TestSplitForwardsAStagedEntryFile: each task of a split stages an entry
// file it may not read in place as a copy of its own, and a file the split
// passes from its args into its chunk defs, and each chunk into its outs, is
// that file: each job is given it at the one path its args link, and no task
// writes or names for the driver another copy.
func TestSplitForwardsAStagedEntryFile(t *testing.T) {
	work := runEntryFwd(t, fwdScript)

	args := func(task string) string { return filepath.Join(work, task, "args", "f", "L0000", "reads.txt") }

	for task, files := range map[string][]string{"chnk0": {"chnk0/_args"}, "chnk1": {"chnk1/_args"}, "jn": {"join/_args", "join/_chunk_defs", "join/_chunk_outs"}} {
		at := make([]string, len(files))
		for i, f := range files {
			at[i] = filepath.Join(work, task, f)
		}

		if d := cmp.Diff([]string{args(task)}, jobPaths(t, "xcz", at...)); d != "" {
			t.Errorf("%s is given the entry file at (-want +got):\n%s", task, d)
		}
	}

	for _, dir := range []string{"sp/chunks", "chnk0/chunkout", "chnk1/chunkout"} {
		if found := filesNamed(t, filepath.Join(work, dir), "reads.txt"); len(found) != 0 {
			t.Errorf("%s holds a copy of the entry file: %v", dir, found)
		}
	}

	for _, refs := range []string{"sp/chunk_refs", "chnk0/chunkout_refs", "chnk1/chunkout_refs"} {
		if got := readText(t, filepath.Join(work, refs)); got != "" {
			t.Errorf("%s names %q for the driver to stage, want none", refs, got)
		}
	}
}

// TestSplitForwardsAChangedEntryFile: a split that writes over its own copy
// of an entry file and passes it on passes what it wrote, as under mrp,
// whose stages share the one file.
func TestSplitForwardsAChangedEntryFile(t *testing.T) {
	work := runEntryFwd(t, strings.Replace(fwdScript, "split) x=", `split) x=$(echo "$args" | sed 's/.*"x":"\([^"]*\)".*/\1/'); echo changed > "$x"; x=`, 1))

	for _, task := range []string{"chnk0", "chnk1"} {
		for _, p := range jobPaths(t, "c", filepath.Join(work, task, task, "_args")) {
			if got := readText(t, p); got != "changed\n" {
				t.Errorf("%s reads %q through its def, want what the split wrote", task, got)
			}
		}
	}

	if paths := jobPaths(t, "cz", filepath.Join(work, "jn", "join", "_chunk_defs"), filepath.Join(work, "jn", "join", "_chunk_outs")); len(paths) != 1 {
		t.Errorf("the join is given the changed file at %v, want one path", paths)
	}
}
