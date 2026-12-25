//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestResumeKeysOnStructMembers: a -resume after a struct loses a member
// re-runs the stages whose types name the struct, which would now read or
// write it without the member, and no other: a stage that kept its cached
// task would hand on the values of the old definition.
func TestResumeKeysOnStructMembers(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	fixture := t.TempDir()
	if err := os.CopyFS(fixture, os.DirFS(filepath.Join(root, "testdata", "struct_narrow"))); err != nil {
		t.Fatalf("copy fixture: %v", err)
	}

	proj := transpileDir(t, fixture)

	if err := runNextflow(t, proj); err != nil {
		t.Fatalf("first run: %v", err)
	}

	editMRO(t, filepath.Join(fixture, "pipeline.mro"), "struct S(\n    int a,\n    int b,\n)", "struct S(\n    int a,\n)")

	if err := transpileInto(repoTools(), fixture, "pipeline.mro", proj); err != nil {
		t.Fatalf("re-transpile: %v", err)
	}

	if err := runNextflow(t, proj, "-resume", "-with-trace", "edited.txt"); err != nil {
		t.Fatalf("-resume after the edit: %v", err)
	}

	cached := map[string]bool{}

	for _, row := range readTrace(t, filepath.Join(proj, "edited.txt")) {
		if process, _, ok := strings.Cut(row.Name, " ("); ok {
			cached[process] = row.Status == "CACHED"
		}
	}

	want := map[string]bool{
		"UP_MAIN": true, "UPW_MAIN": true, "NARROW:UPW_MAIN": true,
		"UPX_MAIN": false, "PEEK_MAIN": false, "SAME_MAIN": false, "DOWN_MAIN": false,
	}
	if d := cmp.Diff(want, cached); d != "" {
		t.Errorf("stages -resume reuses (-want +got):\n%s", d)
	}

	var outs map[string]any

	readJSON(t, filepath.Join(proj, "results", "pipeline_outs.json"), &outs)

	if want := "[('a', 4)]"; outs["pr"] != any(want) {
		t.Errorf("PEEK read %v, want %s, the struct without its dropped member", outs["pr"], want)
	}
}
