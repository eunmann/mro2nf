//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hostWritesMRO returns, by a string, the path of a file a chunk wrote
// outside its work dir, which the split's join returns as a file, a dir of
// the host a stage wrote deep inside of, and one it made there that holds a
// named pipe, which the pipeline does not publish.
const hostWritesMRO = `filetype txt;

stage SCATTER(
    in  string dir,
    out txt    wrote,
    src py     "stages/scatter",
) split (
    in  int    c,
    out string at,
)

stage CACHE(
    in  string dir,
    out path   cache,
    out path   pipes,
    src py     "stages/cache",
)

stage READ(
    in  txt    wrote,
    in  path   cache,
    in  path   pipes,
    out string seen,
    src py     "stages/read",
)

pipeline HOST_WRITES(
    in  string dir,
    out txt    wrote,
    out path   cache,
    out string seen,
)
{
    call SCATTER(
        dir = self.dir,
    )

    call CACHE(
        dir = self.dir,
    )

    call READ(
        wrote = SCATTER.wrote,
        cache = CACHE.cache,
        pipes = CACHE.pipes,
    )

    return (
        wrote = SCATTER.wrote,
        cache = CACHE.cache,
        seen  = READ.seen,
    )
}

call HOST_WRITES(
    dir = %q,
)
`

const (
	// The chunk outlasts what a file system's clock may lag, so its file is
	// older than its join.
	hostScatterPy = `import os
import tempfile
import time


def split(args):
    return {"chunks": [{"c": 1}]}


def main(args, outs):
    outs.at = os.path.join(tempfile.mkdtemp(dir=args.dir), "chunk.txt")
    with open(outs.at, "w") as f:
        f.write("the chunk's")
    time.sleep(2.5)


def join(args, outs, chunk_defs, chunk_outs):
    outs.wrote = chunk_outs[0].at
`
	hostCachePy = `import os
import tempfile


def main(args, outs):
    outs.cache = os.path.join(args.dir, "cache")
    with open(os.path.join(outs.cache, "a", "b", "index.txt"), "w") as f:
        f.write("the index")
    outs.pipes = tempfile.mkdtemp(dir=args.dir)
    os.mkfifo(os.path.join(outs.pipes, "pipe"))
`
	hostReadPy = `import os
import stat


def main(args, outs):
    with open(args.wrote) as f, open(os.path.join(args.cache, "a", "b", "index.txt")) as g:
        outs.seen = f.read() + ", " + g.read()
    outs.seen += ", a pipe: %s" % stat.S_ISFIFO(os.stat(os.path.join(args.pipes, "pipe")).st_mode)
`
)

// writeFixture writes files, by their paths in it, to a new code dir.
func writeFixture(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "code")

	for path, body := range files {
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		writeTestFile(t, p, body)
	}

	return dir
}

// TestMrpDiffHostWrites: a file a stage's chunk wrote outside its work dir
// is the stage's own to its join, though older than the join's job, and a
// host dir a job wrote deep inside of is the job's: each is copied into the
// outs, as it may be gone before a reader opens it. So is a dir that holds a
// named pipe, which no task may open.
func TestMrpDiffHostWrites(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)

	shardSkip(t)

	in := t.TempDir()
	if err := os.MkdirAll(filepath.Join(in, "cache", "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}

	dir := writeFixture(t, map[string]string{
		"pipeline.mro":               fmt.Sprintf(hostWritesMRO, in),
		"stages/scatter/__init__.py": hostScatterPy,
		"stages/cache/__init__.py":   hostCachePy,
		"stages/read/__init__.py":    hostReadPy,
	})

	tmp := t.TempDir()
	runMrpAt(t, bin, dir, "pipeline.mro", tmp)

	for _, cloud := range []bool{false, true} {
		t.Run(fmt.Sprintf("cloud=%t", cloud), func(t *testing.T) {
			t.Parallel()

			proj := transpileDir(t, dir)
			args := mrpPoolArgs(t, proj)

			if cloud {
				writeCloudConfig(t, proj)
				args = append(args, "-c", "cloud.config")
			}

			if err := runNextflow(t, proj, args...); err != nil {
				t.Fatalf("nextflow: %v", err)
			}

			compareMrpToNextflow(t, "host_writes", tmp, proj)

			for _, leaf := range []string{"wrote/f/L0000/chunk.txt", "cache/f/L0000/cache/a/b/index.txt"} {
				found, err := filepath.Glob(filepath.Join(proj, "work", "*", "*", "outs", leaf))
				if err != nil {
					t.Fatal(err)
				}

				if len(found) != 1 {
					t.Errorf("%d tasks' outs hold %s, want the one of the stage that wrote it", len(found), leaf)
				}
			}
		})
	}
}

// TestMrpDiffPathCarriedAsText (path-carried-as-text): a stage that returns a
// path it was given as a string, for another to read as a file, works as
// under mrp where the first stage's work dir outlives it, and fails, naming
// the path and why, where that stage ran in a scratch dir.
func TestMrpDiffPathCarriedAsText(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)

	shardSkip(t)

	const fixture = "path_carried_as_text"

	tmp := t.TempDir()
	runMrp(t, bin, fixture, tmp)

	t.Run("shared", func(t *testing.T) {
		t.Parallel()

		proj := transpile(t, fixture)
		if err := runNextflow(t, proj, mrpPoolArgs(t, proj)...); err != nil {
			t.Fatalf("nextflow: %v", err)
		}

		compareMrpToNextflow(t, fixture, tmp, proj)
	})

	t.Run("scratch", func(t *testing.T) {
		t.Parallel()

		proj := transpile(t, fixture)
		writeCloudConfig(t, proj)

		if err := runNextflowAllowingFailedAttempts(t, proj, "-c", "cloud.config"); err == nil {
			t.Fatal("the run passed on a path in a scratch dir that ended with its task")
		}

		log := readRunLog(t, proj)
		for _, want := range []string{"another task's scratch dir", "made.txt", "return it as a file", "CARRY_MAIN"} {
			if !strings.Contains(log, want) {
				t.Errorf("the run log lacks %q:\n%s", want, log)
			}
		}
	})
}
