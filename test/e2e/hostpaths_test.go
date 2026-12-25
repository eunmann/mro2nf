//go:build e2e

package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// hostPathsMRO returns, as Cell Ranger's config parser does, paths a string
// input's dir %q holds: a reference dir, a file in an array and one in a
// struct, beside a file the stage writes; a later stage reads each, and
// passes the reference on; and a split names one of them, and a file it
// writes, outside its work dir if %t, in every chunk def, and its join reads
// both.
const hostPathsMRO = `filetype txt;

struct Sample(
    txt    reads,
    txt    own,
    string name,
)

stage NAME_PATHS(
    in  string dir,
    out path   ref,
    out txt[]  reads,
    out Sample sample,
    src py     "stages/name_paths",
)

stage READ(
    in  path   ref,
    in  txt[]  reads,
    in  Sample sample,
    out string seen,
    out path   ref2,
    src py     "stages/read",
)

stage SCATTER(
    in  string dir,
    in  bool   outside,
    out string found,
    out txt    wrote,
    src py     "stages/scatter",
) split (
    in  txt    h,
    in  txt    w,
    out txt    h2,
    out txt    w2,
)

pipeline HOST_PATHS(
    in  string dir,
    in  bool   outside,
    out string seen,
    out string found,
    out txt    wrote,
    out path   ref,
    out txt    own,
)
{
    call NAME_PATHS(
        dir = self.dir,
    )

    call READ(
        ref    = NAME_PATHS.ref,
        reads  = NAME_PATHS.reads,
        sample = NAME_PATHS.sample,
    )

    call SCATTER(
        dir     = self.dir,
        outside = self.outside,
    )

    return (
        seen  = READ.seen,
        found = SCATTER.found,
        wrote = SCATTER.wrote,
        ref  = READ.ref2,
        own  = NAME_PATHS.sample.own,
    )
}

call HOST_PATHS(
    dir     = %q,
    outside = %t,
)
`

const (
	namePathsPy = `import os

import martian


def main(args, outs):
    own = martian.make_path("own.txt")
    with open(own, "w") as h:
        h.write("the stage's own")
    outs.ref = os.path.join(args.dir, "ref")
    outs.reads = [os.path.join(args.dir, "reads", "r%d.txt" % i) for i in (1, 2)]
    outs.sample = {"reads": outs.reads[0], "own": own, "name": "s"}
`
	readPathsPy = `import os


def read(path):
    with open(path) as h:
        return h.read()


def main(args, outs):
    paths = [os.path.join(args.ref, "genome.fa")] + args.reads + [args.sample["reads"], args.sample["own"]]
    outs.seen = "; ".join(read(p) for p in paths)
    outs.ref2 = args.ref
`
	scatterPy = `import os
import tempfile

import martian


def split(args):
    w = martian.make_path("w.txt")
    if args.outside:
        w = os.path.join(tempfile.mkdtemp(dir=os.path.dirname(args.dir)), "w.txt")
    with open(w, "w") as f:
        f.write("the split's own")
    h = os.path.join(args.dir, "reads", "r1.txt")
    return {"chunks": [{"h": h, "w": w} for _ in range(3)]}


def main(args, outs):
    outs.h2, outs.w2 = args.h, args.w


def join(args, outs, chunk_defs, chunk_outs):
    h = {d.h for d in chunk_defs} | {o.h2 for o in chunk_outs}
    w = {d.w for d in chunk_defs} | {o.w2 for o in chunk_outs}
    at_host = h == {os.path.join(args.dir, "reads", "r1.txt")}
    outs.wrote = w.pop()
    with open(outs.wrote) as f:
        outs.found = "%s, %d more, %s" % (at_host, len(w), f.read())
`
)

// hostPathsFixture writes the fixture and the inputs its stage names, and
// returns the fixture's dir and the inputs'. With outside, its split writes
// a file outside its work dir.
func hostPathsFixture(t *testing.T, outside bool) (string, string) {
	t.Helper()

	// The inputs' name holds what a shell would act on unquoted.
	dir, in := filepath.Join(t.TempDir(), "code"), filepath.Join(t.TempDir(), "R&D (in);exit 3 #")

	for path, body := range map[string]string{
		filepath.Join(in, "ref", "genome.fa"):                     "genome",
		filepath.Join(in, "reads", "r1.txt"):                      "read 1",
		filepath.Join(in, "reads", "r2.txt"):                      "read 2",
		filepath.Join(dir, "pipeline.mro"):                        fmt.Sprintf(hostPathsMRO, in, outside),
		filepath.Join(dir, "stages", "name_paths", "__init__.py"): namePathsPy,
		filepath.Join(dir, "stages", "read", "__init__.py"):       readPathsPy,
		filepath.Join(dir, "stages", "scatter", "__init__.py"):    scatterPy,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		writeTestFile(t, path, body)
	}

	return dir, in
}

// TestMrpDiffNamedHostPaths: a file or dir a stage's outputs name and no
// task wrote stays at its path where every task sees the host, as under mrp:
// each reader's _args names it there, no task but OUTS, which publishes it,
// holds a copy, and the run publishes what mrp does, from scratch dirs too.
func TestMrpDiffNamedHostPaths(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)

	shardSkip(t)

	for _, cloud := range []bool{false, true} {
		t.Run(fmt.Sprintf("cloud=%t", cloud), func(t *testing.T) {
			t.Parallel()

			// Inputs of its own: OUTS hard-links those it publishes, which
			// changes their change time, by which another run beside it would
			// take them for its stage's and copy them.
			dir, in := hostPathsFixture(t, true)
			tmp := t.TempDir()
			runMrpAt(t, bin, dir, "pipeline.mro", tmp)

			proj := transpileDir(t, dir)
			args := mrpPoolArgs(t, proj)

			if cloud {
				writeCloudConfig(t, proj)
				args = append(args, "-c", "cloud.config")
			}

			if err := runNextflow(t, proj, args...); err != nil {
				t.Fatalf("nextflow: %v", err)
			}

			compareMrpToNextflow(t, "named_host_paths", tmp, proj)
			assertOnlyOutsHolds(t, proj, "genome.fa", "r1.txt", "r2.txt")

			if cloud {
				return
			}

			compareStageABI(t, "named_host_paths", tmp, proj)

			mrpArgs, err := filepath.Glob(filepath.Join(tmp, "mrp", "HOST_PATHS", "*", "fork0", "*", "_args"))
			if err != nil {
				t.Fatal(err)
			}

			nfArgs, err := filepath.Glob(filepath.Join(proj, "work", "*", "*", "*", "_args"))
			if err != nil {
				t.Fatal(err)
			}

			mrpPaths, nfPaths := pathsUnder(t, in, ran(mrpArgs, "_jobinfo")), pathsUnder(t, in, ran(nfArgs, mreStageFile))
			if len(mrpPaths) == 0 {
				t.Fatal("no _args of mrp's names a path below the inputs")
			}

			if d := cmp.Diff(mrpPaths, nfPaths); d != "" {
				t.Errorf("the paths below the inputs the stages' _args name (-mrp +mro2nf):\n%s", d)
			}
		})
	}
}

// assertOnlyOutsHolds requires no file below work/, but a link, named one of
// names but in the dirs OUTS lays out and publishes from.
func assertOnlyOutsHolds(t *testing.T, proj string, names ...string) {
	t.Helper()

	work := filepath.Join(proj, "work")

	err := filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && slices.Contains(names, d.Name()) &&
			!strings.Contains(path, "/external/") && !strings.Contains(path, "/pipestance/") {
			t.Errorf("%s is a copy of a file its task was only given the path of", path)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestDockerInputRoots: a container's stage that returns a path outside its
// task fails, naming the param that lets it, whether or not its container
// sees the path; --mro2nf_input_roots, or its param in a -c config, mounts the
// dir into every container beside the config's own docker.runOptions, and the
// path stays the path, with no copy; and a root no container sees fails PLAN.
func TestDockerInputRoots(t *testing.T) {
	t.Parallel()

	requireDocker(t)

	dir, in := hostPathsFixture(t, false)
	image := pipelineImage(t, dir, "hostpaths")

	run := func(t *testing.T, extra ...string) (string, error) {
		t.Helper()

		proj := transpileDir(t, dir)
		writeCloudConfig(t, proj)
		writeTestFile(t, filepath.Join(proj, "user.config"), dockerProfileConfig())

		return proj, runNextflowAllowingFailedAttempts(t, proj, append([]string{"-profile", "docker", "-c", "user.config", "-c", "cloud.config", "--mro2nf_image", image}, extra...)...)
	}

	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"mounted":   {[]string{"-c", writeOverlay(t, t.TempDir(), "docker.runOptions = \"-v '"+in+"':'"+in+"':ro\"\n")}, "outside the task work dir"},
		"unmounted": {nil, "names a file the task does not see"},
	} {
		t.Run("unlisted "+name, func(t *testing.T) {
			t.Parallel()

			proj, err := run(t, tc.args...)
			if err == nil {
				t.Fatal("a stage returned a path outside its task under the docker profile")
			}

			if log := readRunLog(t, proj); !strings.Contains(log, tc.want) || !strings.Contains(log, "--mro2nf_input_roots") {
				t.Errorf("the run log does not hold %q and name the param:\n%s", tc.want, log)
			}
		})
	}

	for name, args := range map[string][]string{
		"flag":   {"--mro2nf_input_roots", in, "-c", writeOverlay(t, t.TempDir(), "docker.runOptions = '-e KEPT=1'\n")},
		"config": {"-c", writeOverlay(t, t.TempDir(), "docker.runOptions = '-e KEPT=1'\nparams.mro2nf_input_roots = '"+in+"'\n")},
	} {
		t.Run("listed by "+name, func(t *testing.T) {
			t.Parallel()

			proj, err := run(t, args...)
			if err != nil {
				t.Fatal(err)
			}

			var got struct{ Seen string }

			readJSON(t, filepath.Join(proj, "results", "pipeline_outs.json"), &got)

			if want := "genome; read 1; read 2; read 1; the stage's own"; got.Seen != want {
				t.Errorf("the reader saw %q, want %q", got.Seen, want)
			}

			assertFileContent(t, filepath.Join(proj, "results", "ref", "genome.fa"), "genome")
			assertOnlyOutsHolds(t, proj, "genome.fa", "r1.txt", "r2.txt")
			assertEveryTaskRan(t, proj, "-e KEPT=1", "--mount 'type=bind,source="+in+",target="+in+",readonly'")
		})
	}

	t.Run("missing", func(t *testing.T) {
		t.Parallel()

		empty := t.TempDir()

		proj, err := run(t, "--mro2nf_input_roots", empty)
		if err == nil {
			t.Fatal("a run with an input root that holds nothing succeeded")
		}

		if log := readRunLog(t, proj); !strings.Contains(log, "input root refused: "+empty) {
			t.Errorf("the run log does not name the root PLAN refused:\n%s", log)
		}
	})
}

// assertEveryTaskRan requires the run script of every task of proj to hold
// each of flags.
func assertEveryTaskRan(t *testing.T, proj string, flags ...string) {
	t.Helper()

	scripts, err := filepath.Glob(filepath.Join(proj, "work", "*", "*", ".command.run"))
	if err != nil || len(scripts) == 0 {
		t.Fatalf("no task's run script: %v", err)
	}

	for _, s := range scripts {
		raw, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}

		for _, flag := range flags {
			if !strings.Contains(string(raw), flag) {
				t.Errorf("%s runs its container without %s", s, flag)
			}
		}
	}
}

// TestRunRefusesAnInputRoot: a value of mro2nf_input_roots or
// mro2nf_s3_mount no container option can hold, or no dir below /, and an
// input root that leads to a dir holding the run's work dir, fail the run
// before any task.
func TestRunRefusesAnInputRoot(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	proj := transpile(t, "diamond_min")

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(proj, link); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ param, value string }{
		{"mro2nf_input_roots", "/"},
		{"mro2nf_input_roots", "data"},
		{"mro2nf_input_roots", "/data::/ref"},
		{"mro2nf_input_roots", "/data,readonly"},
		{"mro2nf_input_roots", "/data/../etc"},
		{"mro2nf_input_roots", "/da'ta"},
		{"mro2nf_input_roots", "/data$(id)"},
		{"mro2nf_input_roots", link},
		{"mro2nf_s3_mount", "/"},
		{"mro2nf_s3_mount", "/mnt/s3,readonly"},
	} {
		if err := runNextflowAllowingFailedAttempts(t, proj, "--"+tc.param, tc.value); err == nil {
			t.Errorf("%s %q: the run succeeded", tc.param, tc.value)
		}

		if log := readRunLog(t, proj); !strings.Contains(log, tc.param+" names '") || strings.Contains(log, "PLAN") {
			t.Errorf("%s %q: the run log does not name the param, or PLAN started:\n%s", tc.param, tc.value, log)
		}
	}
}
