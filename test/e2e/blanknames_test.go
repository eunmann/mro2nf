//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

// blankNamesMRO returns files whose names end in what Nextflow reads as a
// blank, and dirs that do, or hold one or an empty dir, published at paths
// that end in one.
const blankNamesMRO = `filetype txt;

stage NAMES(
    out map<txt>  files,
    out map<path> dirs,
    src py        "stages/names",
)

pipeline BLANK_NAMES(
    out map<txt>  files,
    out map<path> dirs,
)
{
    call NAMES()

    return (
        files = NAMES.files,
        dirs  = NAMES.dirs,
    )
}

call BLANK_NAMES()
`

// The names of the first files end in each character Java's \s matches and in
// a blank before a Unicode line end, and the last in characters it does not.
const blankNamesPy = `import io
import os

import martian

FILES = ["a ", "b\t", "c\n", "d\x0b", "e\x0c", "f\r", "g \u2028", "h \u0085", " i\u2028", "j\u00a0", "k\x01"]
DIRS = {
    "end ": ["in "],
    "hollow": ["x ", "empty /"],
    "none ": ["/"],
    "sub": ["y /z "],
}


def make(name):
    path = martian.make_path(name.encode("utf-8"))
    return path.decode("utf-8") if isinstance(path, bytes) else path


def write(path, text):
    if not os.path.isdir(os.path.dirname(path)):
        os.makedirs(os.path.dirname(path))
    if not path.endswith("/"):
        with io.open(path, "w") as f:
            f.write(text)


def main(args, outs):
    outs.files, outs.dirs = {}, {}
    for i, name in enumerate(FILES):
        path = make(name)
        write(path, u"file %d" % i)
        outs.files["f%02d" % i] = path
    for name, held in DIRS.items():
        path = make(name)
        for h in held:
            write(path + "/" + h, u"held")
        outs.dirs[name] = path
`

// TestBlankNamesPublish: files and dirs named with a blank at the end
// publish as mrp's do, though Nextflow before 26.10 reads no path from a text
// that ends in one, and there ends such a run with exit 0 and without them.
// The driver may not write into the dir OUTS made, as where its container ran
// as another user. A -resume publishes them again and runs no task.
func TestBlankNamesPublish(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")
	shardSkip(t)

	bin := martianBin(t)

	dir := writeFixture(t, map[string]string{
		"pipeline.mro":             blankNamesMRO,
		"stages/names/__init__.py": blankNamesPy,
	})
	tmp := t.TempDir()
	runMrpAt(t, bin, dir, "pipeline.mro", tmp)

	proj := transpileDir(t, dir)
	config := writeTestFile(t, filepath.Join(proj, "outs.config"), "process { withName: 'OUTS' { afterScript = 'chmod a-w publish' } }\n")

	t.Cleanup(func() { makeOutsWritable(t, proj) })

	if err := runNextflow(t, proj, "-c", config); err != nil {
		t.Fatalf("nextflow: %v", err)
	}

	compareMrpToNextflow(t, "blank_names", tmp, proj)

	if err := os.Rename(filepath.Join(proj, "results"), filepath.Join(proj, "first")); err != nil {
		t.Fatal(err)
	}

	if err := runNextflow(t, proj, "-c", config, "-resume", "-with-trace", "resume.txt"); err != nil {
		t.Fatalf("-resume: %v", err)
	}

	assertAllCached(t, readTrace(t, filepath.Join(proj, "resume.txt")))
	compareMrpToNextflow(t, "blank_names", tmp, proj)
}

// makeOutsWritable undoes afterScript's chmod, so the test's dirs can be
// removed.
func makeOutsWritable(t *testing.T, proj string) {
	t.Helper()

	dirs, err := filepath.Glob(filepath.Join(proj, "work", "*", "*", "publish"))
	if err != nil {
		t.Fatal(err)
	}

	if len(dirs) != 1 {
		t.Errorf("OUTS made %q, want one publish dir", dirs)
	}

	for _, d := range dirs {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}
