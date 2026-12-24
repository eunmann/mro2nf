package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// runFixture runs mro2nf on a testdata fixture into a fresh dir and returns
// the project dir and the error.
func runFixture(t *testing.T, fixture string, flags ...string) (string, error) {
	t.Helper()

	out := filepath.Join(t.TempDir(), "proj")
	dir := filepath.Join("..", "..", "testdata", fixture)
	args := append([]string{"-o", out, "-mropath", dir}, flags...)

	return out, run(append(args, filepath.Join(dir, "pipeline.mro")))
}

func readConfig(t *testing.T, proj string) string {
	t.Helper()

	cfg, err := os.ReadFile(filepath.Join(proj, "conf", "base.config"))
	if err != nil {
		t.Fatal(err)
	}

	return string(cfg)
}

// TestRunEmitsCallGraphProject checks a transpile of a py pipeline that
// names no tools emits the call-graph project, whose tasks run the mre on
// PATH with its own mrjob and adapters, unconfined unless the run says so.
func TestRunEmitsCallGraphProject(t *testing.T) {
	out, err := runFixture(t, "file_min")
	if err != nil {
		t.Fatal(err)
	}

	cfg := readConfig(t, out)
	for _, want := range []string{"params.mro2nf_mre = 'mre'", "params.mro2nf_mrjob = null", "params.mro2nf_adapters = null", "params.mro2nf_confine = false", "params.mro2nf_s3_mount = null"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("conf/base.config lacks %q:\n%s", want, cfg)
		}
	}

	if _, err := os.Stat(filepath.Join(out, "stage.nf")); err != nil {
		t.Errorf("no stage module: %v", err)
	}

	mainNF, err := os.ReadFile(filepath.Join(out, "main.nf"))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"\n    x: Object? = default_x()\n", "\ndef default_x() {\n    return 42\n}\n"} {
		if !strings.Contains(string(mainNF), want) {
			t.Errorf("main.nf does not declare the entry input x with the call's value, %q:\n%s", want, mainNF)
		}
	}
}

// TestUsageShowsDefaults checks the transpile takes only -o, -mropath and
// -version, and the usage text lists each with its default.
func TestUsageShowsDefaults(t *testing.T) {
	fs := flag.NewFlagSet("mro2nf", flag.ContinueOnError)

	var usage bytes.Buffer

	fs.SetOutput(&usage)
	defineTranspileFlags(fs)
	fs.PrintDefaults()

	var names []string

	fs.VisitAll(func(f *flag.Flag) { names = append(names, f.Name) })

	if diff := cmp.Diff([]string{"mropath", "o", "version"}, names); diff != "" {
		t.Errorf("flags (-want +got):\n%s", diff)
	}

	for _, want := range []string{"-mropath", `(default "out")`, "-version"} {
		if !strings.Contains(usage.String(), want) {
			t.Errorf("usage lacks %s:\n%s", want, usage.String())
		}
	}
}

// TestRunRefusesBadInvocations checks a transpile fails, emitting no
// project and printing nothing main's error does not say, on an undefined
// flag, a missing .mro or one too many, a flag after the .mro and a .mro
// that does not exist, and that -version transpiles nothing.
func TestRunRefusesBadInvocations(t *testing.T) {
	mro := filepath.Join("..", "..", "testdata", "file_min", "pipeline.mro")
	out := filepath.Join(t.TempDir(), "proj")

	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"flag":       {[]string{"-bogus", mro}, "flag provided but not defined: -bogus: see mro2nf -h"},
		"no mro":     {[]string{"-o", out}, "no .mro file: "},
		"two mro":    {[]string{"-o", out, mro, "b.mro"}, "want one .mro file, got " + mro + " b.mro: "},
		"flag after": {[]string{mro, "-o", out}, "-o follows the .mro file " + mro + ", and flags come before it: "},
		"mro":        {[]string{"-o", out, filepath.Join(t.TempDir(), "absent.mro")}, "absent.mro: no such file or directory"},
	} {
		t.Run(name, func(t *testing.T) {
			var err error

			printed := captureStderr(t, func() { err = run(tc.args) })
			if err == nil || !strings.Contains(err.Error(), tc.want) || printed != "" {
				t.Errorf("run(%v) = %v and printed %q, want an error holding %q and no output", tc.args, err, printed, tc.want)
			}
		})
	}

	if err := run([]string{"-version", "-o", out, mro}); err != nil {
		t.Errorf("-version: %v", err)
	}

	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused transpile left %s (stat: %v)", out, err)
	}
}

// TestHelpSucceeds checks -h and -help print the synopsis and the flags to
// stderr and succeed, so mro2nf exits 0, transpiling nothing.
func TestHelpSucceeds(t *testing.T) {
	mro := filepath.Join("..", "..", "testdata", "file_min", "pipeline.mro")

	for _, help := range []string{"-h", "-help", "--help"} {
		out := filepath.Join(t.TempDir(), "proj")

		var err error

		printed := captureStderr(t, func() { err = run([]string{help, "-o", out, mro}) })
		if err != nil {
			t.Errorf("run(%s) = %v, want nil", help, err)
		}

		for _, want := range []string{usage, "-mropath string"} {
			if !strings.Contains(printed, want) {
				t.Errorf("%s printed no %q:\n%s", help, want, printed)
			}
		}

		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s transpiled into %s (stat: %v)", help, out, err)
		}
	}
}

// captureStderr returns what fn writes to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	stderr := os.Stderr
	os.Stderr = w

	fn()

	os.Stderr = stderr

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}

	return string(got)
}

// TestBuildVersionReachesOptions checks the -ldflags version reaches the
// emitted options, whose every task names it in its -resume cache key
// (#449). A test binary has no stamped module version, so an unstamped build
// is dev.
func TestBuildVersionReachesOptions(t *testing.T) {
	for _, stamp := range []string{"v1.2.3-4-gabcdef0-dirty", "dev"} {
		t.Run(stamp, func(t *testing.T) {
			old := version
			version = stamp

			t.Cleanup(func() { version = old })

			fs := flag.NewFlagSet("t", flag.ContinueOnError)
			f := defineTranspileFlags(fs)
			_ = fs.Parse(nil)

			opts, err := f.options("p.mro")
			if err != nil {
				t.Fatal(err)
			}

			if opts.Version != stamp {
				t.Errorf("Version = %q, want %q", opts.Version, stamp)
			}
		})
	}
}

// TestSearchPathReachesOptions checks the include paths the project compiles
// with: -mropath, else $MROPATH, else the .mro's directory, as mrp, each
// made absolute, each once, and never the .mro's directory the search path
// does not name.
func TestSearchPathReachesOptions(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	abs := func(dirs ...string) []string {
		out := make([]string, len(dirs))
		for i, d := range dirs {
			out[i] = filepath.Join(cwd, d)
		}

		return out
	}
	list := func(dirs ...string) string { return strings.Join(dirs, string(os.PathListSeparator)) }

	for _, tc := range []struct {
		name string
		env  string
		args []string
		want []string
	}{
		{"default", "", []string{"proj/p.mro"}, abs("proj")},
		{"env", list("m1", "m2", "m1"), []string{"proj/p.mro"}, abs("m1", "m2")},
		{"flag_beats_env", "m1", []string{"-mropath", "a", "proj/p.mro"}, abs("a")},
		{"explicit_cwd", "", []string{"-mropath", ".", "p.mro"}, []string{cwd}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MROPATH", tc.env)

			fs := flag.NewFlagSet("t", flag.ContinueOnError)
			f := defineTranspileFlags(fs)

			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}

			opts, err := f.options(fs.Arg(0))
			if err != nil {
				t.Fatal(err)
			}

			if diff := cmp.Diff(tc.want, opts.MroPaths); diff != "" {
				t.Errorf("MroPaths (-want +got):\n%s", diff)
			}
		})
	}
}

const includingMRO = `@include "lib.mro"

pipeline EP(
    in  path reads,
    out int  total,
)
{
    call COUNT(
        reads = self.reads,
    )

    return (
        total = COUNT.total,
    )
}

call EP(
    reads = "input.txt",
)
`

const libMRO = `stage COUNT(
    in  path reads,
    out int  total,
    src py   "stages/count",
)
`

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRunDefaultSearchPath checks @include is searched as mrp searches it
// when -mropath is not given: $MROPATH when set, else the .mro's directory —
// never the working directory, whose unrelated lib.mro would make the
// include ambiguous or resolve it to the wrong stages.
func TestRunDefaultSearchPath(t *testing.T) {
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "lib.mro"), "stage OTHER(\n    src py \"stages/other\",\n)\n")
	t.Chdir(cwd)

	beside := t.TempDir()
	writeTestFile(t, filepath.Join(beside, "lib.mro"), libMRO)
	writeTestFile(t, filepath.Join(beside, "stages", "count", "__init__.py"), "")

	libDir := t.TempDir()
	writeTestFile(t, filepath.Join(libDir, "lib.mro"), libMRO)
	writeTestFile(t, filepath.Join(libDir, "stages", "count", "__init__.py"), "")

	for _, tc := range []struct{ name, env, dir string }{
		{"mro_dir", "", beside},
		{"env", libDir, t.TempDir()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MROPATH", tc.env)

			writeTestFile(t, filepath.Join(tc.dir, "input.txt"), "reads")
			mro := filepath.Join(tc.dir, "pipeline.mro")
			writeTestFile(t, mro, includingMRO)

			if err := run([]string{"-o", t.TempDir(), mro}); err != nil {
				t.Errorf("transpile: %v", err)
			}
		})
	}
}

// TestRunRefusesPipelineMrpCannotInstantiate checks a pipeline mrp refuses
// before any stage runs, here a disable gate bound to null, fails the
// transpile with mrp's binding error, and emits no project.
func TestRunRefusesPipelineMrpCannotInstantiate(t *testing.T) {
	dir := t.TempDir()
	mro := filepath.Join(dir, "pipeline.mro")
	src := `stage WORK(in int x, out int y, src py "stages/work",)

pipeline P(in int x, in bool b, out int y,)
{
    call WORK(x = self.x,) using (disabled = self.b,)
    return (y = WORK.y,)
}

call P(x = 3, b = null,)
`

	if err := os.WriteFile(mro, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "proj")

	err := run([]string{"-o", out, "-mropath", dir, mro})
	if err == nil || !strings.Contains(err.Error(), "disabled cannot be bound to a null value") {
		t.Fatalf("run: %v, want mrp's refusal of the null gate", err)
	}

	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused transpile left %s (stat: %v)", out, err)
	}
}
