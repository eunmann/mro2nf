package cg

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
