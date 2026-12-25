//go:build e2e

// Package e2e drives the transpiled pipelines end-to-end under real Nextflow.
// It is the Go replacement for the test/e2e/*.sh harnesses (ported script by
// script; the live AWS runbooks stay shell). Run via:
//
//	make test-e2e   # go test -tags e2e -count=1 ./test/e2e/
//
// -count=1 is load-bearing: Go's test cache would otherwise return a cached
// "ok" without running Nextflow — the Go-native version of a silent skip.
package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/eunmann/mro2nf/test/shard"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/util"
)

// root is the repo root, resolved once in TestMain.
var root string

// shardSkip partitions the Nextflow-running subtests across CI runners. Every
// `nextflow run` is a fresh JVM, so the golden suite is JVM-boot-bound and
// core-throttled; sharding it across matrix jobs cuts wall time near-linearly.
// With E2E_SHARD_TOTAL=N>1, a subtest runs only on the shard its name is
// assigned (shard.Plan, by the durations `make shard-weights` recorded, so the
// partition is deterministic and disjoint — full coverage is the union of
// shards, enforced by the gate job). Unset or N<=1 runs everything, so local
// `make test-e2e` is unaffected.
// Gating here (rather than at each t.Run) covers every suite uniformly through
// the single chokepoint; the preceding transpile is milliseconds against a
// multi-second run, so the skipped work is negligible.
//
// A test admitted to this shard claims it for its subtests: they run here
// whatever shard their own names have, so a test's name may not nest under
// that of a test it is no subtest of. A test that does expensive shared work
// before its legs (TestMrpDiff's one mrp run per fixture) gates itself first,
// so that work runs on one shard and every leg runs beside it.
func shardSkip(tb testing.TB) {
	tb.Helper()

	total, err := strconv.Atoi(os.Getenv("E2E_SHARD_TOTAL"))
	if err != nil || total <= 1 {
		return
	}

	index, err := strconv.Atoi(os.Getenv("E2E_SHARD_INDEX"))
	if err != nil || index < 0 || index >= total {
		tb.Fatalf("E2E_SHARD_INDEX=%q invalid for E2E_SHARD_TOTAL=%d", os.Getenv("E2E_SHARD_INDEX"), total)

		return
	}

	name := tb.Name()
	if claimedAncestor(name) {
		return
	}

	if shardOf(name, total) != index {
		tb.Skipf("%s", shard.SkipMessage(index, total, name))

		return
	}

	shardClaims.Store(name, true)
}

// shardClaims holds the names of the tests shardSkip admitted to this shard.
var shardClaims sync.Map

// claimedAncestor reports whether the test name, or a test it is nested
// under, was admitted to this shard.
func claimedAncestor(name string) bool {
	for {
		if _, ok := shardClaims.Load(name); ok {
			return true
		}

		i := strings.LastIndex(name, "/")
		if i < 0 {
			return false
		}

		name = name[:i]
	}
}

// shardWeights are the recorded weights of the tests go test's -skip leaves
// in the run, the same in every shard: a job's shards run one make target.
var shardWeights = sync.OnceValue(func() map[string]int {
	weights, err := shard.Recorded()
	if err != nil {
		panic(err)
	}

	if skip := flag.Lookup("test.skip").Value.String(); skip != "" {
		return shard.Without(weights, regexp.MustCompile(skip))
	}

	return weights
})

// shardOf is the shard of total that runs the test name.
func shardOf(name string, total int) int {
	return shard.NewPlan(shardWeights(), total).Of(name)
}

// TestMain builds the transpiler + shim once and pins the Nextflow environment
// the shell harnesses used (no ANSI redraw, no version check, small JVM).
func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}

	root = filepath.Dir(filepath.Dir(wd)) // test/e2e -> repo root

	mustSetenv("NXF_ANSI_LOG", "false")
	mustSetenv("NXF_DISABLE_CHECK_LATEST", "true")

	if os.Getenv("NXF_OPTS") == "" {
		mustSetenv("NXF_OPTS", "-Xms256m -Xmx1g -XX:+UseSerialGC")
	}

	// Martian's runtime, which the call-graph drift guard runs in-process,
	// finds jobmanagers/ beside MARTIAN_BASE; the test binary's own dir has
	// none.
	if bin, err := lookupMartianBin(); err == nil && os.Getenv("MARTIAN_BASE") == "" {
		mustSetenv("MARTIAN_BASE", bin)
	}

	stopAOT := driverAOT.enable()
	code := m.Run()

	stopAOT()
	removeTestImages()
	os.Exit(code)
}

// mustSetenv sets an env var in TestMain (where t.Setenv is unavailable). The
// pinned Nextflow environment is load-bearing for every test, so a failure to
// set it aborts the run instead of silently proceeding unpinned.
func mustSetenv(key, value string) {
	if err := os.Setenv(key, value); err != nil {
		fmt.Fprintf(os.Stderr, "setenv %s: %v\n", key, err)
		os.Exit(1)
	}
}

// requireTools skips the test when a prerequisite is missing, or fails it
// under E2E_REQUIRE=1 (missingPrereqf).
func requireTools(t *testing.T, tools ...string) {
	t.Helper()

	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			missingPrereqf(t, "%s not found", tool)
		}
	}
}

// missingPrereqf skips the test for an absent prerequisite — unless
// E2E_REQUIRE=1 (set in CI), where a missing tool must FAIL, not silently
// green-skip the gate.
func missingPrereqf(tb testing.TB, format string, args ...any) {
	tb.Helper()

	if os.Getenv("E2E_REQUIRE") == "1" {
		tb.Fatalf(format+" (required by E2E_REQUIRE=1)", args...)

		return
	}

	tb.Skipf(format, args...)
}

var buildOnce sync.Once

// builtBinaries are the binaries `make build` writes at the repo root, each
// with its package: mrjob is the pinned Martian module's.
var builtBinaries = map[string]string{
	"mro2nf": "./cmd/mro2nf",
	"mre":    "./cmd/mre",
	"mrjob":  "github.com/martian-lang/martian/cmd/mrjob",
}

// fixtureBinaries are the stage code fixtures run that is built, not
// committed, each at its path below the repo root, with its package.
// split_test_go's comp stage is Martian's Go sum_squares, which Martian's
// own test builds from the same package; both runners find it in the
// fixture's dir on MROPATH.
var fixtureBinaries = map[string]string{
	filepath.Join("testdata", "split_test_go", "sum_squares"): "github.com/martian-lang/martian/martian/test/sum_squares",
}

// buildBinaries builds builtBinaries at the repo root and fixtureBinaries
// exactly once per test process, static and path-free like `make build`, so
// the suites run (and the docker images bake) the binary a user builds.
func buildBinaries(t *testing.T) {
	t.Helper()

	buildOnce.Do(func() {
		for _, bins := range []map[string]string{builtBinaries, fixtureBinaries} {
			for _, bin := range slices.Sorted(maps.Keys(bins)) {
				cmd := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(root, bin), bins[bin])
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "CGO_ENABLED=0")

				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("build %s: %v\n%s", bin, err, out)
				}
			}
		}
	})
}

// transpile runs mro2nf on a testdata fixture into a fresh temp project dir,
// whose stages run under the pinned Martian mrjob buildBinaries builds.
// extra flags are appended before the .mro argument.
func transpile(t *testing.T, fixture string, extra ...string) string {
	t.Helper()

	return transpileDir(t, filepath.Join(root, "testdata", fixture), extra...)
}

// transpileDir is transpile for a fixture at an arbitrary directory (e.g. the
// bench/ pipelines).
func transpileDir(t *testing.T, dir string, extra ...string) string {
	t.Helper()

	return transpileMRO(t, dir, "pipeline.mro", extra...)
}

// transpileMRO is transpileDir for a named entry .mro inside the fixture dir —
// used by fixtures that ship several top-level invocations of one pipeline
// (e.g. the bench two-width variants pipeline_w4.mro / pipeline_w16.mro).
func transpileMRO(t *testing.T, dir, mro string, extra ...string) string {
	t.Helper()
	buildBinaries(t)

	proj := t.TempDir()
	if err := transpileInto(repoTools(), dir, mro, proj, extra...); err != nil {
		t.Fatalf("transpile %s: %v", dir, err)
	}

	return proj
}

// transpileRefused are the fixtures mro2nf must refuse to transpile, each
// with what its error says, so another transpile failure is no refusal: mrp
// refuses it before any stage runs, or Nextflow could not parse the project.
// Each is an mrpOutcomeCases entry, and TestNextflowLint requires the refusal
// in place of a lint verdict.
var transpileRefused = map[string]string{
	"keyword_input": keywordInputRefusal,
}

// toolchain is the mro2nf binary a test transpiles with and the mre binary
// the generated project runs.
type toolchain struct {
	mro2nf string
	mre    string
}

// repoTools is the toolchain buildBinaries builds at the repo root.
func repoTools() toolchain {
	return toolchain{mro2nf: filepath.Join(root, "mro2nf"), mre: filepath.Join(root, "mre")}
}

// transpileInto runs tools' mro2nf for the fixture mro under dir, emitting
// into proj. It returns the failure (with the tool output) instead of failing
// the test, so batch callers can attribute a broken combo without aborting the
// rest. The binaries must exist: buildBinaries builds repoTools. Every stage
// runs under the real mrjob beside tools' mre, as mrp runs py and comp
// stages.
func transpileInto(tools toolchain, dir, mro, proj string, extra ...string) error {
	return transpileWith(tools, []string{dir}, filepath.Join(dir, mro), proj, extra...)
}

// transpileWith is transpileInto for the invocation at mro, compiled with
// the include path mroPath.
func transpileWith(tools toolchain, mroPath []string, mro, proj string, extra ...string) error {
	args := slices.Concat([]string{"-o", proj, "-mropath", strings.Join(mroPath, string(os.PathListSeparator))}, extra, []string{mro})

	cmd := exec.Command(tools.mro2nf, args...)
	cmd.Dir = root

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("mro2nf: %w\n%s", err, out)
	}

	if tools.mre != repoTools().mre {
		projectMre.Store(proj, tools.mre)
	}

	return nil
}

// projectMre maps each project transpileInto emitted for another mre than
// the repo's, which every run finds on PATH, to that mre, which its runs
// name with the project's mro2nf_mre param.
var projectMre sync.Map

// launchArgs are the args every run of proj gets: the mre it runs, when
// not the repo's.
func launchArgs(proj string) []string {
	v, _ := projectMre.Load(proj)
	if mre, ok := v.(string); ok {
		return []string{"--mro2nf_mre", mre}
	}

	return nil
}

// runNextflow runs `nextflow run main.nf <args...>` in proj, always capturing
// the combined output to proj/run.log and tracing every task attempt (to the
// caller's -with-trace file, or a temp one). On error the log tail is attached
// to the returned error so failures are never silent. A run that succeeds
// still fails if any attempt in its trace did not complete: the generated
// config retries failed tasks, so a flaky failure that passes on retry would
// otherwise keep the suite green (#269).
func runNextflow(t *testing.T, proj string, args ...string) error {
	t.Helper()

	return runNextflowJVM(t, proj, "", args...)
}

// runNextflowJVM is runNextflow with jvm appended to the driver's NXF_OPTS,
// after the harness's own options, so a flag in it wins.
func runNextflowJVM(t *testing.T, proj, jvm string, args ...string) error {
	t.Helper()

	args, trace, err := traceArgs(proj, args, filepath.Join(t.TempDir(), "trace.txt"))
	if err != nil {
		t.Fatal(err)
	}

	if err := execNextflowJVM(t, proj, jvm, args); err != nil {
		return err
	}

	return checkAttempts(readTrace(t, trace))
}

// runNextflowAllowingFailedAttempts is runNextflow for a test that makes
// tasks fail on purpose — a retry, an assertion, a run that must fail — so
// its own assertions on the run and the trace decide, not the failed-attempt
// check.
func runNextflowAllowingFailedAttempts(t *testing.T, proj string, args ...string) error {
	t.Helper()

	return execNextflow(t, proj, args)
}

// errTraceArg reports a -with-trace flag runNextflow cannot locate a file for.
var errTraceArg = errors.New("-with-trace needs a file name")

// traceArgs returns args with a -with-trace flag and the trace file the run
// will write: the caller's own -with-trace file (relative to proj, where
// Nextflow runs), or else fallback, appended as a new flag.
func traceArgs(proj string, args []string, fallback string) ([]string, string, error) {
	for i, a := range args {
		if a != "-with-trace" {
			continue
		}

		if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
			return nil, "", fmt.Errorf("runNextflow %v: %w", args, errTraceArg)
		}

		if filepath.IsAbs(args[i+1]) {
			return args, args[i+1], nil
		}

		return args, filepath.Join(proj, args[i+1]), nil
	}

	return append(slices.Clone(args), "-with-trace", fallback), fallback, nil
}

// errFailedAttempt reports a task attempt that did not complete in a run
// that succeeded.
var errFailedAttempt = errors.New("task attempt did not complete")

// checkAttempts fails on any trace row that is neither COMPLETED nor CACHED
// (a FAILED attempt a retry recovered, an ABORTED one), naming each.
func checkAttempts(rows []traceRow) error {
	var bad []string

	for _, r := range rows {
		if r.Status != "COMPLETED" && r.Status != "CACHED" {
			bad = append(bad, fmt.Sprintf("%s %s (exit %d)", r.Name, r.Status, r.Exit))
		}
	}

	if len(bad) > 0 {
		return fmt.Errorf("%w: the run succeeded but %d attempt(s) failed, which a retry hid: %s",
			errFailedAttempt, len(bad), strings.Join(bad, "; "))
	}

	return nil
}

// execNextflow runs Nextflow in proj with args as given.
func execNextflow(t *testing.T, proj string, args []string) error {
	t.Helper()

	return execNextflowJVM(t, proj, "", args)
}

// execNextflowJVM is execNextflow with jvm appended to the driver's NXF_OPTS.
func execNextflowJVM(t *testing.T, proj, jvm string, args []string) error {
	t.Helper()
	shardSkip(t)

	cmd := exec.Command("nextflow", slices.Concat([]string{"run", "main.nf"}, args, launchArgs(proj))...)
	cmd.Dir = proj
	cmd.Env = driverEnv(jvm)

	// A run with JVM options of its own measures the JVM (the scale tier).
	if jvm == "" {
		cmd.Env = append(cmd.Env, driverAOT.launchJVMArgs())
	}

	keepRunLogsOnFailure(t, proj)

	// The driver ends with the thread that started it, so with a test binary
	// that times out or is killed.
	cmd.SysProcAttr = util.Pdeathsig(&syscall.SysProcAttr{}, syscall.SIGTERM)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	out, err := cmd.CombinedOutput()

	_ = os.WriteFile(filepath.Join(proj, "run.log"), out, 0o644)

	return nextflowRunError(err, out)
}

// driverEnv is the environment of a driver run, with jvm appended to its
// NXF_OPTS.
//
// Every run pays a fresh JVM, so startup dominates suite time: skip the
// remote version/plugin check (no fixture declares plugins), drop ANSI
// rendering, and cap JIT tiering + heap — the pipelines are trivial
// compute, and the smaller heap lets more runs overlap under -parallel.
// An inherited NXF_OPTS (proxy, truststore) is PREPENDED so it survives:
// within one NXF_OPTS the later flags win, keeping the heap cap. An
// explicitly exported NXF_OFFLINE is honored (fresh-launcher bootstrap
// needs the network once).
// The tasks find the repo's mre on PATH, as a project's tasks do by
// default.
func driverEnv(jvm string) []string {
	env := append(os.Environ(),
		"PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"),
		"NXF_ANSI_LOG=false",
		"NXF_OPTS="+strings.TrimSpace(os.Getenv("NXF_OPTS")+" -XX:TieredStopAtLevel=1 -Xms64m -Xmx512m "+jvm),
	)
	if os.Getenv("NXF_OFFLINE") == "" {
		env = append(env, "NXF_OFFLINE=true")
	}

	return env
}

// runLogTailLines is how much of a failed run's output its error carries:
// enough for Nextflow's whole error report, whose "Command error" block
// follows the failed task's command, exit status and output.
const runLogTailLines = 40

// nextflowRunError is the error for a `nextflow run` that returned err, with
// the end of its output out attached.
func nextflowRunError(err error, out []byte) error {
	if err != nil {
		return fmt.Errorf("nextflow run: %w\n%s", err, tail(out, runLogTailLines))
	}

	return nil
}

// tail returns the last n lines of b, indented for log attachment.
func tail(b []byte, n int) string {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}

	return "    " + strings.Join(lines, "\n    ")
}

// goldenJSON asserts the JSON document at gotPath, a pipeline_outs.json of
// fixture read as the published-output comparison reads it, equals the golden
// at goldenPath, number tokens and key order included.
func goldenJSON(t *testing.T, fixture, gotPath, goldenPath string) {
	t.Helper()

	got, err := normalizeOutsFile(gotPath, nfOutsRewrite(mustAllowlist(t), fixture))
	if err != nil {
		t.Fatal(err)
	}

	want, err := normalizeOutsFile(goldenPath, nil)
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff(indentJSON(want), indentJSON(got)); diff != "" {
		t.Errorf("pipeline outs mismatch (-golden +got):\n%s", diff)
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	if err := decodeJSONNumber(data, v); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

// decodeJSONNumber decodes JSON with UseNumber so numbers keep their exact token
// (json.Number), not float64: a plain json.Unmarshal would make a comparator
// blind to an int-vs-float regression (21 vs 21.0)
// and to >2^53 integer precision loss (the literals_edge / src_args fixtures
// target exactly those ranges). The producer keeps the token via UseNumber
// (cmd/mre/bundle.go rawToMap); a comparison must decode BOTH sides this way, so
// use it for every want/got side, not just readJSON. It also rejects trailing
// data so a malformed multi-document output still fails loudly (#188).
func decodeJSONNumber(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	if err := dec.Decode(v); err != nil {
		return err
	}

	if dec.More() {
		return errTrailingJSON
	}

	return nil
}

// errTrailingJSON reports a comparator input file that is a valid JSON value
// followed by more data (a malformed multi-document output) — kept loud rather
// than silently accepting only the first document.
var errTrailingJSON = errors.New("trailing data after JSON value")

func fileExists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

// traceRow is one task attempt from a `-with-trace` TSV file. Hash is the
// work dir prefix (`ab/cdef12`).
type traceRow struct {
	Hash   string
	Name   string
	Status string
	Exit   int
}

// readTrace parses a Nextflow trace file into typed rows (replacing the awk
// column indexing that already caused one harness bug).
func readTrace(t *testing.T, path string) []traceRow {
	t.Helper()

	rows, err := parseTrace(path)
	if err != nil {
		t.Fatal(err)
	}

	return rows
}

// parseTrace is readTrace returning its error.
func parseTrace(path string) ([]traceRow, error) {
	cols, err := traceColumns(path, "hash", "name", "status", "exit")
	if err != nil {
		return nil, err
	}

	rows := make([]traceRow, len(cols))

	for i, c := range cols {
		rows[i] = traceRow{Hash: c[0], Name: c[1], Status: c[2], Exit: -1}
		if n, err := strconv.Atoi(c[3]); err == nil {
			rows[i].Exit = n
		}
	}

	return rows, nil
}

// errTraceColumn reports a trace without a column a test reads.
var errTraceColumn = errors.New("trace has no such column")

// traceColumns returns the named columns of every row of a Nextflow trace,
// none for an empty one.
func traceColumns(path string, names ...string) ([][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read trace %s: %w", path, err)
	}

	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	header := strings.Split(lines[0], "\t")
	at := make([]int, len(names))

	for i, n := range names {
		if at[i] = slices.Index(header, n); at[i] < 0 {
			return nil, fmt.Errorf("%w: %s in %s", errTraceColumn, n, path)
		}
	}

	rows := make([][]string, 0, len(lines)-1)

	for _, line := range lines[1:] {
		f := strings.Split(line, "\t")
		row := make([]string, len(names))

		for i, c := range at {
			row[i] = f[c]
		}

		rows = append(rows, row)
	}

	return rows, nil
}

// readTraceColumns is traceColumns failing the test on an error.
func readTraceColumns(t *testing.T, path string, names ...string) [][]string {
	t.Helper()

	rows, err := traceColumns(path, names...)
	if err != nil {
		t.Fatal(err)
	}

	return rows
}

// attempts counts trace rows whose task name contains name.
func attempts(rows []traceRow, name string) []traceRow {
	var out []traceRow

	for _, r := range rows {
		if strings.Contains(r.Name, name) {
			out = append(out, r)
		}
	}

	return out
}
