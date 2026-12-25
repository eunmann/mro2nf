//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// republishMRO returns the inputs it was given under other names, beside a
// stage's output, cur, of the name of the one it read, a path the stage only
// names and a link the stage wrote.
const republishMRO = `filetype txt;

stage NEXT(
    in  txt  prev,
    out txt  cur,
    out txt  named,
    out txt  linked,
    src py   "stages/next",
)

pipeline REPUBLISH(
    in  txt  prev,
    in  path ref,
    in  path above,
    out txt  cur,
    out txt  named,
    out txt  linked,
    out txt  old,
    out txt  again,
    out path ref,
    out path above,
)
{
    call NEXT(
        prev = self.prev,
    )

    return (
        cur    = NEXT.cur,
        named  = NEXT.named,
        linked = NEXT.linked,
        old    = self.prev,
        again  = self.prev,
        ref    = self.ref,
        above  = self.above,
    )
}

call REPUBLISH(
    prev  = %q,
    ref   = %q,
    above = %q,
)
`

const republishPy = `import os


def main(args, outs):
    with open(args.prev) as f, open(outs.cur, "w") as g:
        g.write("after " + f.read())
    outs.named = args.prev
    os.symlink(args.prev, outs.linked)
`

// TestRunTakesItsOwnResults: a run given files of the results dir it
// publishes to, by the paths of its own outputs, below one or above the
// results dir, publishes what each held when its stages read it, though it
// replaces them, and changes no other file. The results dir is reached by a
// link.
func TestRunTakesItsOwnResults(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")
	shardSkip(t)

	above := filepath.Join(t.TempDir(), "above")
	res := filepath.Join(above, "res")
	given := map[string]string{"keep.txt": "kept", "res/cur.txt": "first", "res/other.txt": "other", "res/ref/sub/a.txt": "a", "res/ref/sub/deep/b.txt": "b"}

	for rel, body := range given {
		p := filepath.Join(above, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		writeTestFile(t, p, body)
	}

	if err := os.Symlink("res/cur.txt", filepath.Join(above, "link.txt")); err != nil {
		t.Fatal(err)
	}

	dir := writeFixture(t, map[string]string{
		"pipeline.mro":            fmt.Sprintf(republishMRO, filepath.Join(res, "cur.txt"), filepath.Join(res, "ref", "sub"), above),
		"stages/next/__init__.py": republishPy,
	})
	proj := transpileDir(t, dir)

	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(res, alias); err != nil {
		t.Fatal(err)
	}

	if err := runNextflow(t, proj, "-output-dir", alias); err != nil {
		t.Fatalf("nextflow: %v", err)
	}

	want := map[string]string{
		"keep.txt": "kept", "link.txt": "after first", "res/other.txt": "other",
		"res/cur.txt": "after first", "res/named.txt": "first", "res/linked.txt": "first", "res/old.txt": "first", "res/again.txt": "first",
		"res/ref/a.txt": "a", "res/ref/deep/b.txt": "b", "res/above/link.txt": "first",
	}
	for rel, body := range given {
		want["res/above/"+rel] = body
	}

	got := regularFiles(t, above)
	delete(got, "res/pipeline_outs.json")

	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("the files after the run (-want +got):\n%s", d)
	}
}

// regularFiles are the contents of the files below dir, by their paths in
// it, a link's its target's.
func regularFiles(t *testing.T, dir string) map[string]string {
	t.Helper()

	out := map[string]string{}

	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		body, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}

		rel, err := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = string(body)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}
