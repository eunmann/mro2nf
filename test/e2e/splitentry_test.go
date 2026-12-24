//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestSplitEntryFilesAreStaged checks each fork of a top-level map call
// stages its own element of a split file input a launch gives, though the
// call the project was transpiled from splits a null: a file: URI, which
// Nextflow stages on every profile, reaches the stage as a file, not as the
// URI.
func TestSplitEntryFilesAreStaged(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	fixture := t.TempDir()
	if err := os.CopyFS(fixture, os.DirFS(filepath.Join(root, "testdata", "entry_file"))); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(fixture, "pipeline.mro"))
	if err != nil {
		t.Fatal(err)
	}

	decls, _, _ := strings.Cut(string(raw), "\ncall EP(\n")
	writeTestFile(t, filepath.Join(fixture, "pipeline.mro"), decls+"\nmap call EP(\n    reads = split [null],\n    scale = 2.0,\n)\n")

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.txt"), "10\n")
	writeTestFile(t, filepath.Join(dir, "b.txt"), "1\n2\n")

	proj := transpileDir(t, fixture)
	writeParams(t, proj, map[string]any{"reads": map[string]any{"split": []string{"file://" + filepath.Join(dir, "a.txt"), "file://" + filepath.Join(dir, "b.txt")}}})

	if err := runNextflow(t, proj, "-params-file", "params.json"); err != nil {
		t.Fatal(err)
	}

	var got, want any

	readJSON(t, filepath.Join(proj, "results", "pipeline_outs.json"), &got)

	if err := decodeJSONNumber([]byte(`[{"total": 20.0}, {"total": 6.0}]`), &want); err != nil {
		t.Fatal(err)
	}

	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("pipeline outs (-want +got):\n%s", d)
	}
}
