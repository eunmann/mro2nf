package cgnf

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestEmitRefusesAnOutputNamedAsTheOutsJSON: an output mrp would publish as
// outs/pipeline_outs.json, by its declared name or its filetype's, would
// replace the outs JSON in the published tree, so the transpile refuses it;
// one published in a dir of its fork's does not collide.
func TestEmitRefusesAnOutputNamedAsTheOutsJSON(t *testing.T) {
	const file, call = `out json f "" "pipeline_outs.json"`, "call P(n = 1,)"

	for name, tc := range map[string]struct {
		out, id, call string
		refused       bool
	}{
		"out name":   {file, "f", call, true},
		"filetype":   {"out json pipeline_outs", "pipeline_outs", call, true},
		"an array":   {`out json[] f "" "pipeline_outs.json"`, "f", call, true},
		"no file":    {"out int pipeline_outs", "pipeline_outs", call, false},
		"other name": {"out json f", "f", call, false},
		"a map call": {file, "f", "map call P(n = split [1, 2],)", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := "filetype json;\nstage S(in int n, " + tc.out + `, src py "stages/s",)
pipeline P(in int n, ` + tc.out + ",)\n{\n    call S(n = self.n,)\n    return (" + tc.id + " = S." + tc.id + ",)\n}\n" + tc.call + "\n"

			mro := filepath.Join(dir, "pipeline.mro")
			if err := os.WriteFile(mro, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}

			err := Emit(mro, Options{OutDir: filepath.Join(dir, "out"), MroPaths: []string{dir}})
			if tc.refused != errors.Is(err, errOutsJSONName) || !tc.refused && err != nil {
				t.Errorf("Emit = %v, want refused %t", err, tc.refused)
			}
		})
	}
}
