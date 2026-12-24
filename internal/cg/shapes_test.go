package cg

import (
	"strings"
	"testing"
)

// TestTopologyNamesTheFirstBadStage: of several stages of unsupported
// shape, every transpile refuses the same one.
func TestTopologyNamesTheFirstBadStage(t *testing.T) {
	const src = gateDecls + `
stage OTHER(
    out int[] xs,
    src py    "stages/other",
)

pipeline P()
{
    call SRC()

    call OTHER()

    map call INNER as B(
        x    = split OTHER.xs,
        skip = split SRC.skips,
    )

    map call INNER as A(
        x    = split OTHER.xs,
        skip = split SRC.skips,
    )

    map call INNER as C(
        x    = split OTHER.xs,
        skip = split SRC.skips,
    )

    return ()
}

call P()
`

	g, err := Compile([]byte(src), "pipeline.mro", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	for range 20 {
		if _, err := g.Topology(); err == nil || !strings.Contains(err.Error(), "P.A.WORK") {
			t.Fatalf("Topology = %v, want it to name P.A.WORK", err)
		}
	}
}
