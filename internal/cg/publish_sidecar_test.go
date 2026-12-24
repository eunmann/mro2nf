package cg

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestWriteOutsPlacesAFileWrittenIntoAnInputDir: a file a stage writes into
// the directory it was given and returns, where the pipeline outs publish
// the directory too, is in the reconstructed directory, as in mrp's
// pipestance, though the directory's producer never wrote it; so it is
// published apart from it, and the link that leaves fails the outs as any
// file inside a published directory does, rather than publish a null.
func TestWriteOutsPlacesAFileWrittenIntoAnInputDir(t *testing.T) {
	for name, skeletons := range stagings() {
		t.Run(name, func(t *testing.T) {
			r := newRun(t, nestedMRO)
			r.skeletons = skeletons

			mkdirWork := r.task("P.MKDIR", nil, func(_ map[string]any, files string) map[string]any {
				d := filepath.Join(files, "d")
				writeFileOf(t, filepath.Join(d, "y.txt"), "y")

				return map[string]any{"d": d}
			})

			pickWork := r.task("P.PICK", []string{filepath.Join(mkdirWork, "outs", "d")}, func(args map[string]any, _ string) map[string]any {
				d, _ := args["d"].(string)

				return map[string]any{"x": writeFileOf(t, filepath.Join(d, "new", "x.idx"), "INDEX")}
			})

			r.stageOuts(filepath.Join(mkdirWork, "outs", "d"), filepath.Join(pickWork, "outs", "x"))

			if err := r.writeOuts(stagedLocations(r)); !errors.Is(err, errUnpublished) {
				t.Errorf("pipeline outs: %v, want %v", err, errUnpublished)
			}

			if _, err := os.Stat(filepath.Join("work", "pipestance", "outs", "x.txt")); err != nil {
				t.Errorf("the file written into the directory is not published: %v", err)
			}
		})
	}
}

// TestOutputThroughAFile: an output path that runs through a file names no
// file, and mrp publishes nothing for it and keeps the path in its outs
// (core/post_process.go moveOutFile), so the pipeline outs name it below its
// stage's work dir and the run succeeds.
func TestOutputThroughAFile(t *testing.T) {
	r := newRun(t, dirMRO)

	work := r.task("P.MKDIR", nil, func(_ map[string]any, files string) map[string]any {
		writeFileOf(t, filepath.Join(files, "x.txt"), "x")

		return map[string]any{"d": filepath.Join(files, "x.txt", "z")}
	})

	r.stageOuts(filepath.Join(work, "outs", "d"))

	if err := r.writeOuts(stagedLocations(r)); err != nil {
		t.Fatal(err)
	}

	if d := cmp.Diff(map[string]any{"d": "s3://bucket" + work + "/main/files/x.txt/z"}, outsJSON(t, "pipeline_outs.json")); d != "" {
		t.Errorf("pipeline_outs.json (-mrp +got):\n%s", d)
	}
}
