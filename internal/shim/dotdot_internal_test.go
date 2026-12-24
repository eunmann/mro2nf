package shim

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestDotDotAfterALink: a path with a ".." after a symlink is the file the
// kernel opens, the parent of what the link reaches, for the check and the
// copy alike: a strict confinement refuses one outside the task though the
// path reads as inside it, and accepts the stage's own file though the path
// reads as naming none. So is a link whose target text holds one.
func TestDotDotAfterALink(t *testing.T) {
	const outside, inside = "outside", "inside"

	cases := map[string]struct {
		link, target, out string
		viaLink           string
		want              string
	}{
		"outside, over a file of the stage's": {link: "s", target: "../../../host/refdir", out: "s/../dummy.txt", want: outside},
		"the stage's own":                     {link: "s", target: "sub/deep", out: "s/../own.txt", want: inside},
		"a link's target outside":             {link: "s", target: "../../../host/refdir", viaLink: "s/../dummy.txt", want: outside},
		"a link's target of the stage's own":  {link: "s", target: "sub/deep", viaLink: "s/../own.txt", want: inside},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newConfineEnv(t)

			mkdirs(t, filepath.Join(e.files, "sub", "deep"))
			writeTestFile(t, filepath.Join(filepath.Dir(e.host), "dummy.txt"), outside)
			writeTestFile(t, filepath.Join(e.files, "dummy.txt"), "dummy")
			writeTestFile(t, filepath.Join(e.files, "sub", "own.txt"), inside)
			symlink(t, filepath.Join(e.files, tc.link), tc.target)

			// Joined as text, as a stage would write it: filepath.Join drops
			// the "..".
			out := e.files + "/" + tc.out
			if tc.viaLink != "" {
				out = filepath.Join(e.files, "via.txt")
				symlink(t, out, tc.viaLink)
			}

			got, err := e.markOut(t, out, true)
			if tc.want == outside {
				if !errors.Is(err, errOutsideWork) {
					t.Errorf("strict confinement: got %q, %v, want %v", got, err, errOutsideWork)
				}

				got, err = e.markOut(t, out, false)
			}

			if err != nil {
				t.Fatal(err)
			}

			raw, err := os.ReadFile(got)
			if err != nil {
				t.Fatal(err)
			}

			if string(raw) != tc.want {
				t.Errorf("%s holds %q, want %q", out, raw, tc.want)
			}
		})
	}
}
