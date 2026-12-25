package cgnf

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/test/wide"
	"github.com/google/go-cmp/cmp"
)

// emitInto emits the fixture name's project into out.
func emitInto(t *testing.T, name, out string) error {
	t.Helper()

	dir := fixturePath(t, name)

	return Emit(filepath.Join(dir, "pipeline.mro"), Options{OutDir: out, MroPaths: []string{dir}, Version: "test"})
}

// writeTree writes files, by their path below dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestEmitRefusesAForeignDir: a non-empty dir that holds no mro2nf project,
// such as a user's own Nextflow project, is refused and left as it was, and
// so is an empty out dir, which would be the working dir.
func TestEmitRefusesAForeignDir(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"nextflow project": {
			"main.nf": "workflow { }\n", "nextflow.config": "// mine\n", "subworkflows/mine.nf": "// mine\n", "_assets/mro/mine.mro": "# mine\n",
			"nextflow_schema.json": `{"$id": "https://example.org/nextflow_schema.json"}`,
		},
		"broken schema": {"nextflow_schema.json": "{"},
		"other files":   {"notes.txt": "mine\n"},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			writeTree(t, out, files)

			if err := emitInto(t, "file_min", out); !errors.Is(err, errForeignDir) || !strings.Contains(err.Error(), out) {
				t.Errorf("emit = %v, want %v naming %s", err, errForeignDir, out)
			}

			if d := cmp.Diff(files, readTree(t, out)); d != "" {
				t.Errorf("the refused emit changed the dir (-before +after):\n%s", d)
			}
		})
	}

	t.Run("no name", func(t *testing.T) {
		wd := t.TempDir()
		dir := fixturePath(t, "file_min")
		t.Chdir(wd)

		if err := Emit(filepath.Join(dir, "pipeline.mro"), Options{MroPaths: []string{dir}}); !errors.Is(err, errNoOutDir) {
			t.Errorf("emit into an empty out dir = %v, want %v", err, errNoOutDir)
		}

		if d := cmp.Diff(map[string]string{}, readTree(t, wd)); d != "" {
			t.Errorf("the refused emit wrote into the working dir:\n%s", d)
		}
	})
}

// TestEmitReplacesAnEarlierProject: a project emitted over an earlier one
// holds exactly the files a fresh emit writes, none of the earlier
// pipeline's sub-workflows or .mro files, beside every file mro2nf did not
// write: the user's own and a run's work and results.
func TestEmitReplacesAnEarlierProject(t *testing.T) {
	p := wide.New(2, 3, 210)
	src := t.TempDir()

	if err := p.Write(src); err != nil {
		t.Fatal(err)
	}

	out := t.TempDir()
	if err := Emit(filepath.Join(src, "pipeline.mro"), Options{OutDir: out, MroPaths: []string{src}, Version: "old"}); err != nil {
		t.Fatal(err)
	}

	if found, err := filepath.Glob(filepath.Join(out, subworkflowDir, "W*", "TREE", "main.nf")); err != nil || len(found) == 0 {
		t.Fatalf("the wide pipeline has no sub-workflow TREE in a part (%v)", err)
	}

	mine := map[string]string{
		"site.config": "// mine\n", "inputs.json": "{}\n", "conf/site.config": "// mine\n",
		"subworkflows/mine.nf": "// mine\n", "subworkflows/WIDE.nf": "// mine\n",
		"subworkflows/W1/mine.nf": "// mine\n", "subworkflows/MINE/main.nf": "// mine\n",
		"work/ab/cdef/.command.sh": "true\n", "results/pipeline_outs.json": "{}\n", ".nextflow/history": "run\n",
	}
	writeTree(t, out, mine)
	writeTree(t, out, map[string]string{"subworkflows/W0.nf": "// mro2nf v0.6's\n"})

	if err := emitInto(t, "file_min", out); err != nil {
		t.Fatal(err)
	}

	fresh := t.TempDir()
	if err := emitInto(t, "file_min", fresh); err != nil {
		t.Fatal(err)
	}

	want := readTree(t, fresh)
	maps.Copy(want, mine)

	if d := cmp.Diff(slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(readTree(t, out)))); d != "" {
		t.Errorf("files (-want +got):\n%s", d)
	}

	if d := cmp.Diff(want, readTree(t, out)); d != "" {
		t.Errorf("contents (-want +got):\n%s", d)
	}
}

// TestEmitRecognizesAnInterruptedProject: the file a later emit recognizes
// the dir by is the first one written, so a project whose emit was
// interrupted can be emitted again.
func TestEmitRecognizesAnInterruptedProject(t *testing.T) {
	out := t.TempDir()

	// conf is written as a file, so conf/base.config, written after it, fails.
	err := writeProject(out, map[string]string{"conf": "", "conf/base.config": "", schemaFile: `{"$id": "urn:mro2nf:P"}`})
	if err == nil {
		t.Fatal("wrote a file below a file")
	}

	if err := checkOutDir(out); err != nil {
		t.Errorf("an interrupted project is not recognized: %v", err)
	}
}
