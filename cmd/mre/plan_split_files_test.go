package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eunmann/mro2nf/internal/cg"
)

// splitFilesMRO is a top-level map call over a file input.
const splitFilesMRO = `filetype txt;

stage USE(
    in  txt f,
    out int n,
    src py  "stages/use",
)

pipeline P(
    in  txt f,
    out int n,
)
{
    call USE(
        f = self.f,
    )

    return (
        n = USE.n,
    )
}

map call P(
    f = split ["s3://b/a.txt"],
)
`

// TestPlanVetsSplitEntryFiles: a file value inside a split entry input, an
// array's or a map's, given at launch, is vetted as an unsplit one is: a
// head-node path the run may not read, an unknown scheme, and an unsafe
// name are refused, and an s3:// one is staged by the fork that reads it.
func TestPlanVetsSplitEntryFiles(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "pipeline.mro"), splitFilesMRO)

	for value, flags := range map[string][]string{
		"/etc/hosts":        {"-host-inputs=false"},
		"http://host/a.txt": nil,
		"s3://b/a[1].txt":   nil,
	} {
		for _, split := range []string{`["s3://b/a.txt", "` + value + `"]`, `{"a": "s3://b/a.txt", "b": "` + value + `"}`} {
			_, err := planEntry(t, dir, `{"f": {"split": `+split+`}}`, flags...)
			if !errors.Is(err, cg.ErrEntryFile) || !strings.Contains(err.Error(), "entry input 'f'") {
				t.Errorf("plan with f split %s: %v, want it refused naming f", split, err)
			}
		}
	}

	work, err := planEntry(t, dir, `{"f": {"split": {"a": "s3://b/a.txt", "b": "s3://b/b.txt"}}}`, "-host-inputs=false")
	if err != nil {
		t.Fatal(err)
	}

	if got, want := readText(t, filepath.Join(work, "files")), "P.USE 0 0\nP.USE 1 1\n"; got != want {
		t.Errorf("files %q, want each fork's own %q", got, want)
	}
}
