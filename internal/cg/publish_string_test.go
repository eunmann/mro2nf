package cg

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// stringMRO is a pipeline whose outs bind a stage's file, and a directory
// in the stage's whole outs, to a string and an untyped map, beside text
// that looks like a file OUTS staged, in another dir.
const stringMRO = `filetype txt;

stage MAKE(
    out txt  made,
    out path d,
    src py   "make",
)

pipeline P(
    out string[] names,
    out map      all,
)
{
    call MAKE()

    return (
        names = [
            MAKE.made,
            "/elsewhere/f/L0000/made.txt",
        ],
        all   = MAKE,
    )
}

call P()
`

// newStringRun runs stringMRO's MAKE and stages its outs. It returns MAKE's
// work dir.
func newStringRun(t *testing.T, skeletons bool) (*publishRun, string) {
	t.Helper()

	r := newRun(t, stringMRO)
	r.skeletons = skeletons

	work := r.task("P.MAKE", nil, func(_ map[string]any, files string) map[string]any {
		writeFileOf(t, filepath.Join(files, "d", "in.txt"), "in")

		return map[string]any{"made": writeFileOf(t, filepath.Join(files, "made.txt"), "made"), "d": filepath.Join(files, "d")}
	})

	r.stageOuts(filepath.Join(work, "outs", "made"), filepath.Join(work, "outs", "d"))

	return r, work
}

// TestWriteOutsNamesAFileBoundToAString: a string or an untyped map bound
// to a file names it where its producer keeps it, never the empty file
// OUTS's skeleton holds, and any other string is as it was given.
func TestWriteOutsNamesAFileBoundToAString(t *testing.T) {
	for name, skeletons := range stagings() {
		t.Run(name, func(t *testing.T) {
			r, work := newStringRun(t, skeletons)

			locations := map[string]string{}
			for at, item := range r.staged {
				locations[at] = "s3://bucket" + item
			}

			if err := r.writeOuts(locations); err != nil {
				t.Fatal(err)
			}

			made := "s3://bucket" + work + "/outs/made/f/L0000/made.txt"
			want := map[string]any{
				"names": []any{made, "/elsewhere/f/L0000/made.txt"},
				"all":   map[string]any{"made": made, "d": "s3://bucket" + work + "/outs/d/f/L0000/d"},
			}

			if d := cmp.Diff(want, outsJSON(t, "pipeline_outs.json")); d != "" {
				t.Errorf("pipeline_outs.json (-want +got):\n%s", d)
			}
		})
	}
}

// TestAStringNeedsItsFilesLocation: a string bound to a file whose staged
// bundle has no location fails the pipeline outs rather than name the file
// in OUTS's own dir.
func TestAStringNeedsItsFilesLocation(t *testing.T) {
	r, _ := newStringRun(t, true)

	if err := r.writeOuts(nil); !errors.Is(err, errNoLocation) {
		t.Errorf("pipeline outs without their bundles' locations: %v, want %v", err, errNoLocation)
	}
}
