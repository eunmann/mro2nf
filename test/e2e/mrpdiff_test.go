//go:build e2e

package e2e

// True differential test (port of mrp_diff.sh): run each fixture through REAL
// Martian (mrp) AND the transpiled Nextflow, then compare the published outs/
// tree — the set of output file paths relative to the outs dir plus their
// contents — the (path-normalized) _outs JSON, and every stage invocation's
// _args, _outs and _jobinfo allocation (abidiff_test.go). This validates mre's
// publish layout and the whole transpile+runtime path against Martian itself,
// not a hand-written golden.
//
// Requires a Martian build: set MARTIAN_BIN (default ~/workdir/martian/bin).
// Without one it skips locally and fails under E2E_REQUIRE=1, where CI builds
// it (.github/actions/setup-martian).

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// martianBin resolves the Martian bin dir and, like requireTools, skips the
// test when mrp is absent or fails it under E2E_REQUIRE=1.
func martianBin(tb testing.TB) string {
	tb.Helper()

	bin, err := lookupMartianBin()
	if err != nil {
		missingPrereqf(tb, "%v", err)
	}

	return bin
}

// errNoMrp reports that MARTIAN_BIN holds no executable mrp.
var errNoMrp = errors.New("mrp not found (set MARTIAN_BIN=<martian>/bin)")

// lookupMartianBin resolves the Martian bin dir from MARTIAN_BIN (default
// ~/workdir/martian/bin) and requires an executable mrp in it.
func lookupMartianBin() (string, error) {
	bin := os.Getenv("MARTIAN_BIN")
	if bin == "" {
		bin = filepath.Join(os.Getenv("HOME"), "workdir", "martian", "bin")
	}

	info, err := os.Stat(filepath.Join(bin, "mrp"))
	if err != nil || info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("%s/mrp: %w", bin, errNoMrp)
	}

	return bin, nil
}

// TestMartianBinMissing checks a missing mrp fails the differential under
// E2E_REQUIRE=1 and skips it otherwise.
func TestMartianBinMissing(t *testing.T) {
	for _, require := range []string{"1", ""} {
		t.Run("E2E_REQUIRE="+require, func(t *testing.T) {
			t.Setenv("MARTIAN_BIN", t.TempDir())
			t.Setenv("E2E_REQUIRE", require)

			fake := &fakeTB{}
			martianBin(fake)

			if failed := fake.fatal != ""; failed != (require == "1") {
				t.Errorf("fatal=%q skip=%q, want a failure only under E2E_REQUIRE=1", fake.fatal, fake.skip)
			}

			if fake.fatal == "" && fake.skip == "" {
				t.Error("a missing mrp neither failed nor skipped the test")
			}
		})
	}
}

// runMrp runs the real Martian pipeline runner on a fixture inside tmp,
// producing <tmp>/mrp as the pipestance dir. mrp requires a plain pipestance
// name and creates it in the cwd, so it runs from tmp.
func runMrp(t *testing.T, bin, fixture, tmp string) {
	t.Helper()

	runMrpAt(t, bin, filepath.Join(root, "testdata", fixture), "pipeline.mro", tmp)
}

// runMrpAt is runMrp for the entry .mro of a fixture at an arbitrary dir (e.g.
// a bench/ width variant), with extra flags.
func runMrpAt(t *testing.T, bin, dir, mro, tmp string, extra ...string) {
	t.Helper()

	if out, err := execMrp(t.Context(), bin, dir, mro, tmp, extra...); err != nil {
		t.Fatalf("mrp %s: %v\n%s", filepath.Join(dir, mro), err, tail(out, 12))
	}
}

// errMrpUnfinished reports an mrp run its context stopped before it ended.
var errMrpUnfinished = errors.New("mrp did not finish")

// execMrp runs mrp as runMrpAt does and returns its combined output, which it
// also writes to <tmp>/mrp.log, and its error. When ctx ends first, mrp is
// sent SIGTERM, on which it stops its jobs, and the error wraps
// errMrpUnfinished.
func execMrp(ctx context.Context, bin, dir, mro, tmp string, extra ...string) ([]byte, error) {
	// disable keeps intermediate stage files, which the stage-ABI diff hashes
	// through the paths in each invocation's _args/_outs; mrp's default rolling
	// VDR deletes them once their consumers finish.
	return execMrpVDR(ctx, bin, dir, mro, tmp, "disable", nil, extra...)
}

// The pool mrp's local job manager grants the differential's jobs from, its
// --localcores and --localmem, which a transpiled project's tasks are
// clamped to (mrpPoolArgs) so their jobs are granted the same.
const (
	mrpLocalCores = 2
	mrpLocalMemGB = 4
)

// mrpPoolArgs writes a config into proj that clamps its tasks to mrp's pool,
// and returns the flags that launch the project with it.
func mrpPoolArgs(t *testing.T, proj string) []string {
	t.Helper()

	path := filepath.Join(proj, "mrp-pool.config")
	body := fmt.Sprintf("process.resourceLimits = [cpus: %d, memory: %d.GB]\n", mrpLocalCores, mrpLocalMemGB)

	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	return []string{"-c", path}
}

// mrpJobsGrace is how long the jobs mrp leaves running as it ends get to end
// too. Martian signals each when mrp ends (martian/core/jobmanager_local.go
// executeLocal), on which its mrjob gives the stage 5 s and records the
// signal in the pipestance (cmd/mrjob HandleSignal).
const mrpJobsGrace = 15 * time.Second

// execMrpVDR is execMrp under the given --vdrmode, with env added to mrp's
// environment, which its jobs inherit. It returns once mrp's jobs have
// ended, so none writes to the pipestance after it: Martian starts them in
// mrp's process group.
func execMrpVDR(ctx context.Context, bin, dir, mro, tmp, vdrMode string, env []string, extra ...string) ([]byte, error) {
	// Preflight stages run (no --nopreflight) because mro2nf runs them, so their
	// invocations pair up.
	cmd := exec.CommandContext(ctx, filepath.Join(bin, "mrp"), slices.Concat([]string{
		filepath.Join(dir, mro), "mrp",
		"--jobmode=local", "--localcores=" + strconv.Itoa(mrpLocalCores), "--localmem=" + strconv.Itoa(mrpLocalMemGB),
		"--disable-ui", "--vdrmode=" + vdrMode,
	}, extra)...)
	cmd.Dir = tmp
	cmd.Env = slices.Concat(os.Environ(), []string{"MROPATH=" + dir}, env)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 30 * time.Second

	run, err := runGroup(ctx, cmd, mrpJobsGrace)

	_ = os.WriteFile(filepath.Join(tmp, "mrp.log"), run.out, 0o644)

	switch {
	case run.stopped != nil:
		return run.out, fmt.Errorf("run mrp: %w: %w", errMrpUnfinished, run.stopped)
	case err != nil:
		return run.out, fmt.Errorf("run mrp: %w", err)
	default:
		return run.out, nil
	}
}

// nfResultsMeta is mro2nf's own metadata at the root of results/, the outs
// JSON. mrp keeps its outs JSON outside outs/, so a tree compared with mrp's
// drops it only under the allowlist's results-metadata rule, and only at the
// root, because a stage may publish a file of the same name deeper in the
// tree.
var nfResultsMeta = []string{"pipeline_outs.json"}

// emptyDirMark is hashTree's value for an empty directory, keyed by its path
// plus a trailing slash so it cannot collide with a file's digest entry.
const emptyDirMark = "<empty dir>"

// linkMark prefixes publishedTree's value for a file reached through a
// symlink, so a published link and a published copy of its target differ.
const linkMark = "<symlink> "

// hashTree maps relpath -> sha256 for every file under dir, plus relpath/ ->
// emptyDirMark for every empty directory, skipping the rootMeta names at the
// top level. Symlinks are followed, so trees compare by content however they
// were materialised. An absent dir (a pipeline with no file outputs) yields an
// empty tree, matching mrp_diff.sh's tree() helper.
func hashTree(t *testing.T, dir string, rootMeta ...string) map[string]string {
	t.Helper()

	tree, err := publishedTree(dir, true, rootMeta)
	if err != nil {
		t.Fatal(err)
	}

	return tree
}

// publishedTree is hashTree's map, except that unless followLinks an entry
// reached through a symlink has linkMark before its value.
func publishedTree(dir string, followLinks bool, rootMeta []string) (map[string]string, error) {
	tree := map[string]string{}

	err := walkPublished(dir, rootMeta, func(rel, path string, emptyDir, linked bool) error {
		mark := ""
		if linked && !followLinks {
			mark = linkMark
		}

		if emptyDir {
			tree[rel+"/"] = mark + emptyDirMark

			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		sum := sha256.Sum256(data)
		tree[rel] = mark + hex.EncodeToString(sum[:])

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", dir, err)
	}

	return tree, nil
}

// errUnpublishable reports a tree entry that is neither a file nor a
// directory (a socket, device or named pipe).
var errUnpublishable = errors.New("not a regular file or directory")

// walkPublished calls visit for every file and every empty directory under
// dir (following symlinks), skipping the rootMeta names directly under dir.
// linked reports that the entry or a directory above it, below dir, is a
// symlink. An absent dir visits nothing.
func walkPublished(dir string, rootMeta []string, visit func(rel, path string, emptyDir, linked bool) error) error {
	if !fileExists(dir) {
		return nil
	}

	return walkPublishedRel(dir, "", false, rootMeta, visit)
}

func walkPublishedRel(path, rel string, linked bool, rootMeta []string, visit func(rel, path string, emptyDir, linked bool) error) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}

	if len(entries) == 0 && rel != "" {
		return visit(rel, path, true, linked)
	}

	for _, e := range entries {
		if rel == "" && slices.Contains(rootMeta, e.Name()) {
			continue
		}

		child, childRel := filepath.Join(path, e.Name()), filepath.Join(rel, e.Name())
		childLinked := linked || e.Type()&fs.ModeSymlink != 0

		info, err := os.Stat(child)
		if err != nil {
			return err
		}

		switch {
		case info.IsDir():
			err = walkPublishedRel(child, childRel, childLinked, nil, visit)
		case info.Mode().IsRegular():
			err = visit(childRel, child, false, childLinked)
		default:
			err = fmt.Errorf("%s (%s): %w", child, info.Mode(), errUnpublishable)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// mrpDiffCase is one fixture of the differential, run from its pipeline.mro
// invocation.
//
// mro names the entry invocation of a bench/ fixture, whose name is then its
// repo-relative dir (bench/<shape>), or another invocation of a testdata/
// fixture than its pipeline.mro, a variant beside the fixture's own case.
// cloud adds a leg run under cloudConfig, each task in its own scratch dir
// with its inputs copied in, as on an object-store work dir. overrides names
// an mrp --overrides file in the fixture's dir, which both runs are launched
// with. overwrites marks a stage that writes over its input, so mrp's
// finished pipestance holds that file as no producer wrote it. launch, where
// set, is the params file that launches the project of the fixture's
// pipeline.mro with the values mro's invocation has.
type mrpDiffCase struct {
	name       string
	mro        string
	cloud      bool
	overrides  string
	overwrites bool
	launch     string
	// reattachPanics marks a case mrp runs, but panics on when it attaches
	// to the finished pipestance anew: it reads a gate before it restores
	// the forks of the gate's stage (core/fork.go getDisabledSource).
	reattachPanics bool
	// unresolved are the stages whose forks mrp cannot resolve, and leaves
	// disabled in fork dirs of other numbers, as a gate disables each
	// (post_outer_fork, where none does).
	unresolved []string
}

// launchParams names, in a project, the params file of a case's launch.
const launchParams = "params.json"

// benchCase reports whether the case is a bench/ fixture's.
func (tc mrpDiffCase) benchCase() bool {
	return strings.HasPrefix(tc.name, "bench/")
}

// source returns the dir and entry .mro the case runs.
func (tc mrpDiffCase) source() (string, string) {
	if tc.benchCase() {
		return filepath.Join(root, tc.name), tc.mro
	}

	return filepath.Join(root, "testdata", tc.name), cmp.Or(tc.mro, "pipeline.mro")
}

// label is the case's subtest name: its fixture, and the invocation of a
// testdata/ fixture's variant, not after a slash, which would nest it under
// the fixture's own case for shardSkip.
func (tc mrpDiffCase) label() string {
	if tc.mro == "" || tc.benchCase() {
		return tc.name
	}

	return tc.name + ":" + strings.TrimSuffix(tc.mro, ".mro")
}

// project is the case's transpiled project, with its params file.
func (tc mrpDiffCase) project(t *testing.T) string {
	t.Helper()

	dir, mro := tc.source()
	if tc.launch == "" {
		return transpileMRO(t, dir, mro)
	}

	proj := transpileMRO(t, dir, "pipeline.mro")
	writeTestFile(t, filepath.Join(proj, launchParams), tc.launch)

	return proj
}

// flags are the case's launch flags of mrp and of Nextflow.
func (tc mrpDiffCase) flags() ([]string, []string) {
	dir, _ := tc.source()
	mrp, nf := overridesFlags(dir, tc.overrides)

	if tc.launch != "" {
		nf = append(nf, "-params-file", launchParams)
	}

	return mrp, nf
}

// overridesFlags are the flags that launch mrp, and a transpiled project,
// with the overrides file named file in dir, or none.
func overridesFlags(dir, file string) ([]string, []string) {
	if file == "" {
		return nil, nil
	}

	path := filepath.Join(dir, file)

	return []string{"--overrides=" + path}, []string{"--mro2nf_overrides", path}
}

// mrpDiffCases are the fixtures run under both mrp and Nextflow; every other
// pipeline fixture is in mrpUnrunnable (coverage_test.go) with the reason.
var mrpDiffCases = []mrpDiffCase{
	{name: "file_min"},
	// #243: fractional mem_gb (and split-returned chunk/join mem) reaches the
	// stage as mrp resolves it, not Nextflow's truncated GB.
	{name: "frac_mem"},
	// #370: fractional threads reach the stage as mrp resolves them, not
	// Nextflow's integer cpus.
	{name: "frac_threads"},
	// #545: adaptive and oversized requests are granted from the pool, in
	// _jobinfo, _args and the thread variables, as mrp's local job manager
	// grants them.
	{name: "res_pool"},
	{name: "dir_out"},
	// #242: dotfiles and an empty subdirectory inside directory outputs.
	{name: "dir_hidden"},
	// #624: a link that reaches nothing inside a directory output reaches its
	// reader, from the producer's bundle and from a copy of it.
	{name: "dir_dangling_link", cloud: true},
	// So do links to themselves, through a file and to a directory that
	// holds them.
	{name: "dir_odd_links", cloud: true},
	// #665: a link to a subdirectory inside a directory output reaches its
	// reader, from the producer's bundle and from a copy of it.
	{name: "dir_link_dir", cloud: true},
	// #328: string values shaped like @mre: markers reach the stage and the
	// published outs exactly as mrp gives them.
	{name: "marker_strings"},
	// #284: every file a stage receives keeps the basename mrp passes it.
	{name: "basename_echo"},
	// #665: relative path literals reach the stage as written, unstaged.
	{name: "rel_path_literal"},
	// #543: a stage opening a companion file beside its entry file input
	// finds it, as under mrp: every task reads a head-node path in place.
	{name: "entry_file_sibling"},
	// An index a stage writes beside its input, and an input it sorts in
	// place, are the files the stage wrote, from the producer's bundle and
	// from a copy of it.
	{name: "written_beside_input", cloud: true, overwrites: true},
	// mrp expands the environment variables of the file it is invoked with.
	{name: "entry_env_vars"},
	{name: "map_file"},
	{name: "map_file_keyed"},
	{name: "map_split_file"},
	// #270: the determinism fixture's fork and chunk gathers match mrp's
	// order, not completion order.
	{name: "jitter_wide"},
	// #217: a split phase creates a custom-filetype file and returns it as a
	// per-chunk arg the JOIN reads.
	{name: "split_chunk_file"},
	// A path into a job's tmp dir, which mrp removes once the job is done.
	{name: "tmp_dir_out", cloud: true},
	// Partner elements and an output whose names no file can have.
	{name: "long_names", cloud: true},
	// A chunk def over a file input of the stage itself: its main reads the
	// split's file, from the split's bundle and from a copy of it.
	{name: "chunk_overrides_input", cloud: true},
	// A file several chunk defs, the stage's args and chunk outs name is one
	// file at one path in every job of the split, from the producer's bundle
	// and from a copy of it.
	{name: "split_shared_files", cloud: true},
	// Coverage matrix: file leaves at the split/join chunk boundary — the
	// region #217 lived in. Nested struct chunk-def, array-of-files chunk-out,
	// and a directory chunk-out.
	{name: "split_struct_chunk"},
	// #245: split-returned chunk args reach main as written (5.0 stays a
	// float for an int chunk input).
	{name: "chunk_float_int"},
	// A chunk's file[] and directory outputs, which the join reads by staging
	// alone where no filesystem is shared.
	{name: "chunk_out_filearr", cloud: true},
	{name: "chunk_out_dir", cloud: true},
	// Matrix completeness: the builtin `file` type (corpus only used custom
	// filetypes), and a file forwarded from a stage input into a split
	// chunk-arg (position 4).
	{name: "file_builtin_min"},
	{name: "split_forward_file"},
	{name: "struct_of_file"},
	{name: "struct_file_array"},
	// #173: a pipeline output typed as a callable's output struct (MAKEB),
	// bound whole, with a file leaf — the type walk needs the callable-derived
	// struct (addCallableStructs) to descend `made` to its `report` file.
	{name: "callable_struct_file"},
	// #240: whole refs to array- and map-forked calls bind one struct per
	// fork (Martian's resolveMerge), file leaves published per fork.
	{name: "map_wholeref"},
	// #172: array<map<Point>>.x projection — a map call over an array source
	// makes MAKEM.m an array<map<Point>>; projecting .x yields array<map<int>>.
	{name: "arr_map_proj"},
	{name: "diamond_min"},
	{name: "cli_typed"},
	{name: "fork_min"},
	{name: "struct_min"},
	// #239: struct narrowing on every bind path.
	{name: "struct_narrow"},
	// #366: every way a struct value is built reaches a stage and the outs
	// JSON in mrp's key order, through plain and forked calls.
	{name: "struct_key_order"},
	{name: "kitchen_sink"},
	{name: "file_tree"},
	{name: "map_null_map"},
	// #99: map-fork key ordering (mixed case/digit + astral + private-use
	// keys) must agree with mrp's key order.
	{name: "map_key_sort"},
	// #99: an upstream map fork with real keys.
	{name: "map_fork_upstream"},
	// #595: B maps over A's outs, and A over a stage's: B's fork i reads
	// A's fork i.
	{name: "map_chain_runtime"},
	// #99 empty-fork fidelity, both sides of the static/runtime split:
	// an invocation-known empty split source merges statically, an upstream
	// empty/null collection at runtime, each to the typed empty.
	{name: "empty_fork_min"},
	{name: "empty_map_fork"},
	{name: "runtime_empty_forks"},
	// #127 value-chain empty-fork classes: mrp's static resolver merges
	// each (sub-pipeline chain to an entry value, in-pipeline cascade
	// through a mapped call, mixed entry+upstream zip).
	{name: "empty_fork_sub"},
	{name: "empty_fork_cascade"},
	{name: "empty_fork_mixed"},
	// #241: SUB at two call sites (invocation-known empty vs runtime empty).
	{name: "empty_fork_two_sites"},
	// #383: splits over disable-gated producers of invocation-known sources,
	// under literal and runtime gates; mrp merges each statically.
	{name: "empty_fork_gated"},
	{name: "empty_fork_gated_sub"},
	// #661: map calls over the return of a sub-pipeline a stage's output
	// gates, enabled and disabled, the sub-pipeline itself mapping over its
	// own stage's output.
	{name: "gated_sub_map"},
	// #435: splits of a mapped call's whole ref over an invocation-known null
	// and empty, into a stage and into a sub-pipeline.
	{name: "empty_fork_wholeref"},
	// #436: splits of a disabled stage, sub-pipeline, map call and per-fork
	// stage, gated by entry values.
	{name: "disabled_split_null"},
	// #434: runtime-gated map calls over a sub-pipeline (array, map, empty and
	// null sources, in a keyed layer, into a split stage) against an
	// entry-gated one and a gated map call over a stage.
	{name: "disabled_map_nullforks"},
	// #433: a typed-map literal bound to a sub-pipeline input and split
	// through a field projection.
	{name: "map_literal_proj"},
	// #433: a map call's fork-independent calls run as often as mrp runs them,
	// across literal, entry, empty, runtime-empty, gated, nested, plain-sub
	// and keyed map calls.
	{name: "fork_indep_call"},
	// The committed expected/outs.json files of these claim mrp provenance,
	// so the live differential machine-checks that claim.
	{name: "fork_ref"},
	{name: "fork_mid"},
	{name: "fork_disabled_sub"},
	{name: "fork_disabled_skip"},
	// #221: `call SUB using (disabled=X)` over a sub-pipeline of one leaf
	// stage: _sub runs (skip=false → scaled=15), _skip nulls (skip=true →
	// scaled=null).
	{name: "disabled_plain_sub"},
	{name: "disabled_plain_skip"},
	// #339: a whole ref to a disabled stage and to a disabled sub-pipeline is
	// null in the consumer's _args.
	{name: "disabled_wholeref"},
	// #253: disable gates that are null at run time leave their calls
	// enabled on every gate path: upstream output and struct field, a
	// sub-pipeline input, and the gates of a map call over a sub-pipeline.
	{name: "null_gate"},
	// #559: a call gated by an unforked stage and a per-fork one, and
	// reading stages of its own fork and of none, each step keying its
	// instances for the next.
	{name: "gate_chain"},
	{name: "fork_fanout"},
	{name: "map_file_array"},
	// #99: a file-bearing leaf scatter.
	{name: "map_file_split"},
	// #90: CellRanger-shaped DAG (preflight, split, disable fan-out, aliasing,
	// map, nested pipelines) — all py stages, so it joins the mrp differential.
	{name: "cellranger_shaped"},
	// #113: stage src arguments (`src exec "code.py 3 hello"`) must reach
	// the stage under both runners. Unlike exec_min's stub, this one writes
	// journal entries (martian_shell.py update_journal), so real mrp
	// completes it.
	{name: "src_args"},
	// #238: float literals >= 1e6 (entry and call-site) reach the stage as
	// floats; the outputs are type+repr strings, since the _outs JSON diff
	// alone would equate 1e+06 with 1000000.
	{name: "literals_big"},
	// #612: float outputs keep mrp's lexemes (1e+21, -0.0, -0).
	{name: "float_lexemes"},
	// A comp stage split/main/join, which both runners run through mrjob.
	{name: "comp_split"},
	// The remaining runnable fixtures: each golden-suite shape faces live mrp,
	// not only its committed golden.
	{name: "alias_min"},
	{name: "api_smoke"},
	{name: "chain"},
	{name: "chain3"},
	{name: "chain_gate"},
	{name: "dead_map_pipe"},
	{name: "default_out"},
	{name: "disabled_callref"},
	{name: "disabled_entry_skip"},
	// #666: a map call over a stage's outs, disabled by a binding over the
	// forks of an enclosing map call.
	{name: "disabled_fed_root"},
	{name: "disabled_map"},
	{name: "disabled_map_ref"},
	{name: "fanin"},
	{name: "file_array"},
	{name: "file_chain"},
	{name: "float_to_int"},
	{name: "fork_upstream"},
	{name: "gpu_stage"},
	{name: "include_test"},
	{name: "join_resources"},
	{name: "literals"},
	{name: "literals_edge"},
	{name: "map_fork"},
	{name: "map_pipe"},
	{name: "map_pipe_disabled"},
	{name: "map_pipe_disabled_nested"},
	{name: "map_pipe_split"},
	{name: "map_split"},
	{name: "map_struct_proj"},
	{name: "modifiers_min"},
	{name: "multidim"},
	{name: "multisplit"},
	{name: "native_file_return"},
	{name: "nested_struct"},
	{name: "null_in"},
	{name: "returnonly"},
	{name: "special_resource"},
	{name: "split_test"},
	{name: "stage_entry"},
	{name: "struct_input"},
	{name: "struct_proj"},
	{name: "typedmap_out"},
	{name: "vmem_stage"},
	{name: "wildcard"},
	// The stage holds 0.75 GB against its 0.5 GB request. Without --monitor
	// neither runner enforces that, so both succeed;
	// TestMonitorMemoryKillFailsLikeMrp covers the monitor kill.
	{name: "flaky_retry"},
	// #324: a split returning no chunks still runs the join.
	{name: "split_no_chunks"},
	// #332: the stage's output is a symlink to a host file, which mrp
	// publishes as a link and mro2nf as a copy (allowlist entry
	// published-symlinks-copied). #485: two outputs reach it, and each gets
	// its own link.
	{name: "symlink_escape"},
	// #431: a file reached from several outputs, through a pass-through stage
	// and a sub-pipeline boundary too, is named by the first path mrp
	// published it at.
	{name: "shared_out_file"},
	// #625: a stage returns a path into its own code, which mrp keeps and
	// publishes as a link (published-symlinks-copied), and a later stage
	// reads the file there.
	{name: "code_path_out"},
	// #432: files below a 2-D array, reached through a struct projection and
	// a whole sub-pipeline ref, stay unpublished, as mrp leaves them. #457:
	// each is named in its producer's work dir, from a scratch dir too.
	{name: "nested_path_unpublished", cloud: true},
	// A file bound to a string or an untyped map output is named where its
	// producer keeps it, as mrp names it, from a scratch dir too.
	{name: "string_outs", cloud: true},
	// #341: a fork key holding a newline publishes its file, from a scratch
	// dir too, which Nextflow unstages a line at a time.
	{name: "map_key_newline", cloud: true},
	// #553: a fork's element of a txt[][] or map<txt[]> is a txt[], whose
	// files reach the forked stage from a scratch dir too.
	{name: "map_file_2d", cloud: true},
	// #314: a mapped and a disabled preflight run in DAG order under mro2nf.
	{name: "preflight_ungated"},
	// #314: a sub-pipeline's preflight, fed by a parent call, waits for its
	// parent's preflight and gates its sibling.
	{name: "preflight_order"},
	// #259: a forked call gathers its share of an inner map call, from a
	// stage's or the entry's source, also an empty one.
	{name: "map_nested_gather"},
	// #342: the modifiers mrp accepts on a top-level call.
	{name: "toplevel_stage_modifiers"},
	// #448: inside a map call over a sub-pipeline, a call reading only an
	// inner map call's fork runs once per inner fork.
	{name: "inner_only_fork"},
	// TestMrpDiffVDR also runs it under mrp's volatile data removal.
	{name: "vdr_volatile"},
	// A disable gate split per fork of a map call over a sub-pipeline: each
	// fork of the gated stage has its own gate value from the one producer.
	{name: "split_gate"},
	// The same gate under map calls the entry forks, an array and a map with
	// unsorted keys: the producer's outs give each fork its gate value.
	{name: "split_gate_entry"},
	// #337: a stage output nested 9,000 levels deep.
	{name: "deep_json"},
	// #472: every bench lane's invocation at its narrower width, so a
	// divergence on a bench shape fails here and not only the bench's
	// task-count gates.
	{name: "bench/chain", mro: "pipeline.mro"},
	{name: "bench/forks", mro: "pipeline_w4.mro"},
	{name: "bench/split", mro: "pipeline_c4.mro"},
	{name: "bench/mapsplit", mro: "pipeline_w4.mro"},
	{name: "bench/mapdisabled", mro: "pipeline_w4.mro"},
	{name: "bench/forkdisabled", mro: "pipeline_w4.mro"},
	{name: "bench/refsplit", mro: "pipeline_w4.mro"},
	{name: "bench/mapnested", mro: "pipeline_w2.mro"},
	{name: "bench/zip", mro: "pipeline_w4.mro"},
	{name: "bench/zipgated", mro: "pipeline_w4.mro"},
	{name: "bench/splitbroadcast", mro: "pipeline_w4.mro"},
	{name: "bench/mapchain", mro: "pipeline_w4.mro"},
	{name: "bench/mapgather", mro: "pipeline_w4.mro"},
	{name: "bench/maprows", mro: "pipeline_w4.mro"},
	{name: "bench/memberreads", mro: "pipeline_w4.mro"},
	{name: "bench/rowmembers", mro: "pipeline_w4.mro", cloud: true},
	// #464: a map call zipping splits forks over its master source, and the
	// other sources read null past their end.
	{name: "zip_runtime"},
	{name: "zip_literal"},
	// #488: a map call zipping maps of different stages forks over its
	// first split's keys, and another map lacking a key reads null there.
	{name: "zip_runtime_map"},
	// A merge Martian expanded per fork of an outer map call gathers the
	// inner forks of its element's own outer fork (core ForkId.constrain),
	// an empty one as [], however the outer forks' widths differ: an inner
	// split over a stage output, or over a literal whose elements differ in
	// length (map_pipe_nested).
	{name: "merge_across_outer"},
	{name: "merge_across_empty"},
	{name: "merge_across_short"},
	{name: "map_pipe_nested"},
	// #387, #595: a split of a runtime-gated output, the forks fixed by the
	// gated call's own forks (rt_gate_split), by the gate alone over a
	// literal (_pass, _sub), and each with the gate on (rt_gate_split_on).
	{name: "rt_gate_split"},
	{name: "rt_gate_split_sub"},
	{name: "rt_gate_split_pass"},
	{name: "rt_gate_split_on"},
	// #595 (gen_54d3a5646ff7): the same inside a mapped sub-pipeline, the
	// split over an outer map call's gated element.
	{name: "rt_gate_split_nested"},
	// A call gated per fork by the flag another map call returns at the same
	// index, or by a literal of several stages' flags, and a map call within
	// a map call over a literal of several stages' collections.
	{name: "gate_mapped"},
	{name: "gate_literal"},
	{name: "fork_feeders"},
	// The same, with stages disabled at some or every fork.
	{name: "gated_feeders"},
	{name: "gate_below_forks", reattachPanics: true},
	{name: "element_reads", cloud: true},
	// Map calls within map calls over the rows of one stage's nested outputs,
	// each fork staging its own element and each gather the count of its forks,
	// from a scratch dir too, where an element or a row a task reads and did
	// not stage is no file.
	{name: "row_reads", cloud: true},
	// A row zipped with a sibling map call's outs over the same row, whose
	// forks the rows' stage fixes; and the rows of a literal's outputs zipped
	// with one stage's, each fork staging its own element alone.
	{name: "row_siblings", cloud: true},
	{name: "row_literal", cloud: true},
	// Rows zipped from two stages' outputs, whose inner forks the second
	// fixes and whose outer forks the first does.
	{name: "row_zips", cloud: true},
	// Calls that take different members of one row, whose files two of the
	// row's elements share.
	{name: "row_members", cloud: true},
	{name: "row_zip_gated", cloud: true},
	{name: "row_gate_nested", cloud: true},
	{name: "gathered_unsplit", cloud: true},
	// A map call one stage disables over another's collection, and map calls
	// over its outs.
	{name: "gated_map_chain", cloud: true},
	// A mapped stage's elements handed on by a sub-pipeline mapped over them,
	// gathered by a stage and by the pipeline outs.
	{name: "gathered_elements", cloud: true},
	// Rows whose files a launch value or two leaves a call none of, own and
	// zipped, transpiled with neither set.
	{name: "fewer_members", cloud: true},
	{name: "fewer_members", mro: "override_no_a.mro", launch: `{"no_a": true}`, cloud: true},
	{name: "fewer_members", mro: "override_neither.mro", launch: `{"no_a": true, "no_b": true}`, cloud: true},
	// Calls one gate disables with the stage whose outs they split; and calls
	// a gate disables over a row one fork of a mapped stage returned.
	{name: "gated_split_source", cloud: true},
	{name: "gated_sibling_rows", cloud: true, unresolved: []string{
		"GATED_SIBLING_ROWS.ROW.USE", "GATED_SIBLING_ROWS.KEYED_ROW.USE", "GATED_SIBLING_ROWS.WHOLE.USE",
	}},
	{name: "gated_row_chain", cloud: true, unresolved: []string{"GATED_ROW_CHAIN.ROW.SUM"}},
	// Readers of a struct output's members beside readers of the whole, each
	// staging the files its members hold; and forks that read one output at
	// their own index and others at every one.
	{name: "member_reads", cloud: true},
	{name: "item_patterns", cloud: true},
	// The entry input's collection of a literal is empty, the stage's not.
	{name: "entry_mixed"},
	// #601: a map call over a mapped sub-pipeline's merged outs, each fork
	// staging only the inner forks of its own outer fork.
	{name: "map_chain_partial"},
	// #601: reads only some forks of the literal read (mixed) and reads
	// through two roots (cross), each instance staging what it reads.
	{name: "map_chain_mixed"},
	{name: "map_chain_cross"},
	// #601: a merge's fork count read from a stage inside the merged
	// pipeline's own fork.
	{name: "map_chain_counted"},
	// A map call over a literal whose second row is a stage output, each
	// row's forks staging only what their element reads.
	{name: "map_literal_row_stage_ref"},
	// #655: a reduce over a mapped sub-pipeline's literal output stages only
	// what counting the map call's forks reads, not the outs of the mapped
	// stage it forks over; map_test is Martian's own test/map_test.
	{name: "merge_mapped_literal"},
	{name: "map_test"},
	// #621: a literal Martian expands from an entry collection, read alike
	// at every width.
	{name: "witness_merged_literal"},
	// #621: reads that look aligned at a root of one fork, which the
	// witness's reads of every fork cover.
	{name: "witness_one_element"},
	{name: "witness_one_fork_read"},
	// #621: a node an entry flag leaves forked on fewer roots than the
	// witness's, which runs once per fork of the roots it keeps, as mrp's
	// job does, and serves the rest.
	{name: "witness_flag_disables"},
	{name: "witness_drops_outer"},
	// Readers of several gated stages, forked on fewer roots only once every
	// stage they read is disabled.
	{name: "witness_flag_sets"},
	// #621: invocations whose roots and reads the witness's variants hold:
	// a null source that leaves a gated map call no fork (null_gated, with
	// the gate off and on), samples of one length whose merge Martian
	// expands (uniform_merge), and one row, whose length makes the entry,
	// not a stage, fix a root's forks (known_inner).
	{name: "witness_null_gated"},
	{name: "witness_null_gated_off"},
	{name: "witness_uniform_merge"},
	{name: "witness_known_inner"},
	// Two partner splits of one projected output inside a mapped
	// sub-pipeline, their references leaving the outer index unresolved
	// (gen-diff seed 862's witness).
	{name: "partner_nested_projection"},
	// #604 (gen-diff seed 2554's witness): a merge of a mapped sub-pipeline
	// Martian gave no fork root, gathering none of its forks, or its
	// compile-time forks.
	{name: "merge_unforked_pipeline"},
	// #613 (gen-diff seed 156120001705268): a merge constrained to a stage
	// with no root on the merged call gathers that stage's one root's
	// forks, which the pipeline outs wait for.
	{name: "merge_sub_root"},
	// #676 (gen-diff seed 135169235121245): a mapped sub-pipeline no stage
	// is rooted on, over a source a stage's out gates.
	{name: "gated_unforked_pipeline"},
	// Mapped sub-pipelines of which the invocation leaves no stage forked on
	// the call, each stage's one job serving every fork.
	{name: "pruned_map_pipe"},
	// #565: a top-level map call's outs are its pipeline's per fork, each
	// fork's files published under outs/<fork key>/.
	// TestMrpDiffSplitEntryOverride launches it with other split values.
	{name: "map_call_entry"},
	// #664: a top-level map call's fork whose outs leave every file null
	// publishes an empty outs/<fork key>/, over a map and an array, for a
	// file inside a struct and for a disabled stage; with no file-kind
	// output, no outs/.
	{name: "map_call_null_file"},
	{name: "map_call_null_file", mro: "array.mro"},
	{name: "map_call_null_file", mro: "struct.mro"},
	{name: "map_call_null_file", mro: "disabled.mro"},
	{name: "map_call_null_file", mro: "nofile.mro"},
	// #301: mrp's --overrides file at launch resizes each job as mrp does, by
	// keys scoped to a stage, a sub-pipeline, the top-level pipeline, an
	// aliased call and a map call, over a split's chunk and join requests.
	{name: "overrides_resources", overrides: "overrides.json"},
	// Martian's own integration tests (testdata/NOTICE.martian), each run as
	// its run_test.sh runs it. disable_test's one-core, 1 GB pool there
	// bounds only how many jobs run at once. retain_test's --vdrmode=strict
	// is TestMrpDiffVDR's.
	{name: "files_test"},
	{name: "struct_test"},
	{name: "fork_test"},
	{name: "disable_test"},
	{name: "retain_test"},
	// Its comp stage is Martian's Go sum_squares (fixtureBinaries).
	{name: "split_test_go", overrides: "overrides.json"},
	{name: "split_test_go", mro: "disable_pipeline.mro"},
}

// mrpOutcomeCases are the fixtures whose run outcome (outcome_test.go), not
// their outputs, is compared with mrp's by TestMrpDiffFailureParity: mrp
// fails each by design, or mro2nf's outcome is a known divergence from mrp's,
// named by its allowlist entry in divergences.json. Fixing the divergence fails
// the case until the entry is deleted.
var mrpOutcomeCases = []mrpOutcomeCase{
	// An ASSERT in each phase: main, split and join.
	{name: "assert_min", mrp: failedIn(failAssert, "BOOM")},
	{name: "assert_split", mrp: failedIn(failAssert, "SPLIT_BOOM")},
	{name: "assert_join", mrp: failedIn(failAssert, "JOIN_BOOM")},
	// An ordinary exception is an error, never an ASSERT, however often
	// mro2nf retries it.
	{name: "stage_raise", mrp: failedIn(failError, "RAISE")},
	// mrp's output validation fails the producer before its consumer binds
	// the bad value: a missing struct key (#274), a float in an `out int`
	// (#338).
	{name: "missing_struct_key", mrp: failedIn(failError, "UP")},
	// #314: a failing preflight runs alone; its siblings would fail too.
	{name: "preflight_fail", mrp: failedIn(failAssert, "CHECK")},
	// A stage the pipeline does not return fails after the one it returns
	// (TestFailedRunPublishesNothing).
	{name: "fail_unreturned", mrp: failedIn(failAssert, "QC")},
	{name: "bad_out_type", mrp: failedIn(failError, "BAD")},
	// A split returning a chunk resource key of the wrong JSON type fails the
	// split (#275): a number __special, a string __mem_gb or __threads.
	{name: "split_bad_special", mrp: failedIn(failError, "BAD_SPECIAL")},
	{name: "split_bad_mem", mrp: failedIn(failError, "BAD_MEM")},
	{name: "split_bad_threads", mrp: failedIn(failError, "BAD_THREADS")},
	// A relative entry path is passed through verbatim, so the stage opens
	// it from its own job dir, where it names nothing.
	{name: "entry_file", mrp: failedIn(failError, "COUNT")},
	{name: "entry_filearr", mrp: failedIn(failError, "COUNTARR")},
	{name: "entry_struct_file", mrp: failedIn(failError, "READCFG")},
	{name: "entry_mapfile", mrp: failedIn(failError, "COUNTMAP")},
	{name: "entry_dir", mrp: failedIn(failError, "COUNTDIR")},
	{name: "entry_file_empty", mrp: failedIn(failError, "SUMMARIZE")},
	{name: "split_from_file", mrp: failedIn(failError, "SQUARELINES")},
	{name: "mounted_paths", mrp: failedIn(failError, "MAKE_SHARD")},
	// #301: an overrides key mrp's reader does not know fails the run before
	// any stage runs.
	{name: "overrides_unknown", mrp: runOutcome{Failed: true}, overrides: "overrides.json"},
	// #496: outs reaching a directory and a file inside it. mrp succeeds and
	// leaves a dangling link; mro2nf fails the delivery.
	{name: "dir_and_inner_file", mrp: runOutcome{}, divergence: "dir-and-inner-file"},
	// #624: outs publishing a directory holding a link its stage wrote that
	// reaches nothing. mrp publishes the link and succeeds; mro2nf fails the
	// delivery.
	{name: "dir_dangling_link_out", mrp: runOutcome{}, divergence: "dir-dangling-link"},
	// Outs publishing a directory holding a named pipe. mrp publishes it and
	// succeeds; mro2nf fails the delivery.
	{name: "dir_pipe_out", mrp: runOutcome{}, divergence: "dir-pipe"},
	// #522, #606: nested map calls whose inner forks are all empty. mrp panics
	// while it makes the pipestance, before any stage runs; mro2nf runs them.
	{name: "nested_empty_forks", mrp: runOutcome{Failed: true}, divergence: "nested-empty-forks", outs: "expected/outs.json"},
	// A map call over what a sub-pipeline a stage's flag disables returns,
	// which only an inner pipeline returns.
	{name: "gated_sub_source", mrp: failedIn(failError, ""), divergence: "gated-sub-source", outs: "expected/outs.json"},
	// #602: a map call's forks vary with an outer map call its source's
	// producer is not forked on, over two elements. mrp fails resolving the
	// consumer's forks; mro2nf fails the producer's post.
	{name: "post_outer_fork", mrp: failedIn(failError, ""), divergence: "post-outer-fork"},
	// #520: a stage opening a companion file beside a file input another
	// stage wrote. mrp passes the path in the producer's job dir and finds
	// it; mro2nf stages only the files the producer's outs name, so the
	// stage fails.
	{name: "output_file_sibling", mrp: runOutcome{}, divergence: "input-file-siblings"},
	// A stage output string that is not Unicode text. mrp hands it on as
	// written; mro2nf fails the stage.
	{name: "unpaired_surrogate", mrp: runOutcome{}, divergence: "unpaired-surrogate"},
	// A path a stage passes on as a string from one that ran in a scratch
	// dir, and an output that names nothing a confined task can see. mrp's
	// pipestance holds the first, and it publishes null for the second.
	{name: "path_carried_as_text", mrp: runOutcome{}, divergence: "path-carried-as-text", scratch: true},
	{name: "unseen_output_path", mrp: runOutcome{}, divergence: "unseen-output-path", params: "params.json", mro: "pipeline.mro"},
	// An int beyond int64 in a JSON params file. mrp refuses the literal
	// before it makes a pipestance; Nextflow wraps the JSON int into int64,
	// and the run succeeds.
	{name: "params_json_int_wrap", mrp: runOutcome{Failed: true}, divergence: "params-json-int-wrap", params: "params.json", mro: "override_overflow.mro"},
	// #585: an entry input named with a Groovy keyword. mrp runs it; mro2nf
	// refuses the transpile (transpileRefused).
	{name: "keyword_input", mrp: runOutcome{}, divergence: "keyword-input"},
	// Martian's exit_test: EXIT asserts.
	{name: "exit_test", mrp: failedIn(failAssert, "EXIT")},
	// Martian's monitor_test: under --monitor, mrjob kills EXCEED_RESERVATION
	// over its 0.01 GB request.
	{name: "monitor_test", mrp: failedIn(failError, "EXCEED_RESERVATION"), monitor: true},
	// Martian's retry_test and retry_map_call_map_test: a stage deletes its
	// input file, then fails transiently. mrp's retry succeeds; mro2nf's
	// fails staging the deleted file. Their scripts' --vdrmode=strict is
	// left out: mrp succeeds under every mode.
	{name: "retry_test", mrp: runOutcome{}, divergence: "stage-deletes-input", autoretry: 3, retries: 1},
	{name: "retry_map_call_map_test", mrp: runOutcome{}, divergence: "stage-deletes-input", autoretry: 3, retries: 1},
}

// TestMrpDiff runs each fixture under real mrp and under transpiled Nextflow
// and requires the published file tree, the _outs JSON and every stage
// invocation's _args, _outs and _jobinfo allocation to match. It asserts the
// golden cases of the fixtures it runs on the same runs (mrpDiffRunsAll).
func TestMrpDiff(t *testing.T) {
	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)

	mrpDiffRunsAll.Store(!selectsSubtests(flag.Lookup("test.run").Value.String(), flag.Lookup("test.skip").Value.String()))
	t.Parallel()

	// mrp runs a fixture's built stage code (fixtureBinaries) before the
	// transpile that would otherwise build it first.
	buildBinaries(t)

	for _, tc := range mrpDiffCases {
		t.Run(tc.label(), func(t *testing.T) {
			t.Parallel()

			// Gate before runMrp so one shard runs the fixture's mrp and its
			// Nextflow run (shardSkip's ancestor claim).
			shardSkip(t)
			runMrpDiffCase(t, bin, tc)
		})
	}
}

// TestMrpDiffSplitEntryOverride (#565): map_call_entry launched with its
// split input x in Martian's invocation form, {"split": v}, forks by v, an
// array of another length than the .mro's and a map, and matches mrp
// running the invocation whose literal is v.
func TestMrpDiffSplitEntryOverride(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)

	for _, tc := range []struct{ name, params, mro string }{
		{name: "array", params: `{"x": {"split": [4, 5]}}`, mro: "override_array.mro"},
		{name: "map", params: `{"x": {"split": {"r": 7, "q": 8}}}`, mro: "override_map.mro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runMrpDiffOverride(t, bin, "map_call_entry", tc.mro, "params.json", tc.params)
		})
	}
}

// TestMrpDiffInt64Override (#567): literals_edge launched with int64's min
// and max from a -params-file reaches the stage and the outs byte-exact, as
// mrp runs the invocation whose literals they are.
func TestMrpDiffInt64Override(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	runMrpDiffOverride(t, martianBin(t), "literals_edge", "override_int64.mro", "params.json",
		`{"neg": -9223372036854775808, "big": 9223372036854775807}`)
}

// TestMrpDiffFloatOverride: a float input's launch value reaches the stage
// and the outs byte-exact, as mrp runs the invocation whose literal it is:
// a whole number beyond 2^53 is Martian's int literal, which a float input
// takes as written, and a float takes Martian's shortest form (1e+06, -0).
// -0.0 comes from a YAML params file: Nextflow reads a JSON one's -0.0 as
// 0.0 before PLAN sees it. A 0 over float_lexemes' -0.0 reaches the stage
// as 0: PLAN gets a value unequal to the input's default, which is the
// Double -0.0, not an int 0.
func TestMrpDiffFloatOverride(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)

	for _, tc := range []struct{ name, fixture, file, params, mro string }{
		{name: "whole", fixture: "cli_typed", file: "params.json", params: `{"f": 9007199254740993, "g": 1e6}`, mro: "override_float_whole.mro"},
		{name: "frac", fixture: "cli_typed", file: "params.yaml", params: "f: 1.5\ng: -0.0\n", mro: "override_float_frac.mro"},
		{name: "zero", fixture: "float_lexemes", file: "params.json", params: `{"pz": 0}`, mro: "override_zero.mro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runMrpDiffOverride(t, bin, tc.fixture, tc.mro, tc.file, tc.params)
		})
	}
}

// TestMrpDiffNullOverride (#625): a null in a -params-file sets the entry
// input to null, as a null literal in mrp's invocation does, where an input
// the launch leaves unset keeps the transpiled value: cli_typed's n and b
// reach the stage as None, f and g as the .mro gives them.
func TestMrpDiffNullOverride(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	runMrpDiffOverride(t, martianBin(t), "cli_typed", "override_null.mro", "params.json", `{"n": null, "b": null}`)
}

// TestMrpDiffStringOverride (#625): a string input takes any launch text,
// as mrp's invocation takes any string literal: literals_edge's esc set to
// mro2nf:transpiled reaches the stage as that text.
func TestMrpDiffStringOverride(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	runMrpDiffOverride(t, martianBin(t), "literals_edge", "override_string.mro", "params.json", `{"esc": "mro2nf:transpiled"}`)
}

// runMrpDiffOverride runs fixture under Nextflow with the launch values
// params in the params file named file, and the invocation mro, whose
// literals are those values, under mrp, and diffs the two.
func runMrpDiffOverride(t *testing.T, bin, fixture, mro, file, params string) {
	t.Helper()
	shardSkip(t)

	dir := filepath.Join(root, "testdata", fixture)
	tmp := t.TempDir()
	runMrpAt(t, bin, dir, mro, tmp)

	proj := transpileMRO(t, dir, "pipeline.mro")
	writeTestFile(t, filepath.Join(proj, file), params)

	if err := runNextflow(t, proj, append(mrpPoolArgs(t, proj), "-params-file", file)...); err != nil {
		t.Fatalf("nextflow: %v", err)
	}

	compareMrpToNextflow(t, fixture, tmp, proj)
	compareStageABI(t, fixture, tmp, proj)
}

// runMrpDiffCase runs one fixture under mrp and under Nextflow and diffs the
// two.
func runMrpDiffCase(t *testing.T, bin string, tc mrpDiffCase) {
	t.Helper()

	tmp := t.TempDir()
	dir, mro := tc.source()
	mrpFlags, nfFlags := tc.flags()
	runMrpAt(t, bin, dir, mro, tmp, mrpFlags...)

	proj := diffNextflow(t, tc, tmp)
	for _, golden := range tc.goldens() {
		golden.assert(t, proj)
	}

	compareStageABI(t, tc.name, tmp, proj)

	// A scratch dir is gone after its task, and with it the stage metadata
	// the ABI comparison reads, so this leg compares the published outputs.
	if tc.cloud {
		t.Run("cloud", func(t *testing.T) {
			t.Parallel()

			proj := tc.project(t)
			writeCloudConfig(t, proj)

			if err := runNextflow(t, proj, append([]string{"-c", "cloud.config"}, nfFlags...)...); err != nil {
				t.Fatalf("nextflow: %v", err)
			}

			compareMrpToNextflow(t, tc.name, tmp, proj)
		})
	}
}

// diffNextflow transpiles a case's fixture, runs the generated project under
// Nextflow, diffs its published tree + _outs JSON against the mrp pipestance
// at <tmp>/mrp, and returns the project dir.
func diffNextflow(t *testing.T, tc mrpDiffCase, tmp string) string {
	t.Helper()

	proj := tc.project(t)
	_, nfFlags := tc.flags()

	if err := runNextflow(t, proj, append(mrpPoolArgs(t, proj), nfFlags...)...); err != nil {
		t.Fatalf("nextflow: %v", err)
	}

	compareMrpToNextflow(t, tc.name, tmp, proj)

	return proj
}

// compareStageABI requires every stage phase's normalized _args, _outs and
// _jobinfo allocation to match between the mrp pipestance and the Nextflow
// work dir of fixture (#348), less what the allowlist excuses, and every
// allowlist entry scoped to the fixture to excuse something.
func compareStageABI(t *testing.T, fixture, tmp, proj string) {
	t.Helper()

	reports, err := diffStageABI(mustAllowlist(t), fixture, filepath.Join(tmp, "mrp"), proj)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range reports {
		t.Errorf("stage ABI differs from mrp: %s", r)
	}
}

// compareMrpToNextflow diffs the published file tree (paths + contents) and
// the outs JSON between fixture's mrp pipestance at <tmp>/mrp and a Nextflow
// project's results/, less what the allowlist excuses, and requires every
// issue-tracked rule entry scoped to fixture to excuse something
// (published_test.go).
func compareMrpToNextflow(t *testing.T, fixture, tmp, proj string) {
	t.Helper()

	reports, err := diffPublished(mustAllowlist(t), fixture, filepath.Join(tmp, "mrp"), filepath.Join(proj, "results"))
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range reports {
		t.Error(r)
	}
}

// TestMrpDiffFailureParity runs each mrpOutcomeCases fixture under real mrp and
// under transpiled Nextflow and requires both runs to end the same way: both
// succeed, or both fail and blame the same stages with the same failure kinds
// (outcome_test.go says what is compared and why).
func TestMrpDiffFailureParity(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)
	allow := mustAllowlist(t)

	for _, tc := range mrpOutcomeCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shardSkip(t)

			d, err := tc.validate(allow)
			if err != nil {
				t.Fatal(err)
			}

			tmp := t.TempDir()
			mrpFlags, nfFlags := tc.flags(t, filepath.Join(root, "testdata", tc.name))
			mrp := mrpRunOutcome(t, bin, tc.name, tc.invocation(), tmp, mrpFlags...)
			nf := nfRunOutcome(t, tc.name, nfFlags...)

			reports := append(tc.check(d, mrp, nf.outcome), outcomeRuleReports(allow, tc.name, nf.attempts, tc.retries)...)
			for _, r := range reports {
				t.Error(r)
			}

			if len(reports) > 0 {
				t.Fatalf("mrp.log:\n%s\nmro2nf:\n%s", tailFile(filepath.Join(tmp, "mrp.log")), nf.log)
			}

			if tc.outs != "" {
				goldenJSON(t, tc.name, filepath.Join(nf.proj, "results", "pipeline_outs.json"), filepath.Join(root, "testdata", tc.name, tc.outs))
			}
		})
	}
}

// invocation is the .mro in the case's fixture dir mrp runs.
func (c mrpOutcomeCase) invocation() string {
	if c.mro == "" {
		return "pipeline.mro"
	}

	return c.mro
}

// flags are the launch flags of mrp's and the Nextflow run of the case's
// fixture in dir.
func (c mrpOutcomeCase) flags(t *testing.T, dir string) ([]string, []string) {
	t.Helper()

	mrpFlags, nfFlags := overridesFlags(dir, c.overrides)
	if c.params != "" {
		nfFlags = append(nfFlags, "-params-file", filepath.Join(dir, c.params))
	}

	if c.monitor {
		mrpFlags = append(mrpFlags, "--monitor")
		nfFlags = append(nfFlags, "--mro2nf_monitor", "true")
	}

	if c.scratch {
		nfFlags = append(nfFlags, "-c", writeTestFile(t, filepath.Join(t.TempDir(), "cloud.config"), cloudConfig))
	}

	if c.autoretry > 0 {
		config := writeTestFile(t, filepath.Join(t.TempDir(), "autoretry.config"), fmt.Sprintf("process.maxRetries = %d\n", c.autoretry))
		mrpFlags = append(mrpFlags, fmt.Sprintf("--autoretry=%d", c.autoretry))
		nfFlags = append(nfFlags, "-c", config)
	}

	return mrpFlags, nfFlags
}

// mrpRunOutcome runs the invocation mro of a fixture under mrp in tmp, with
// extra flags, and classifies the run. Only mrp's non-zero exit counts as a
// failed run; mrp failing to start fails the test.
func mrpRunOutcome(t *testing.T, bin, fixture, mro, tmp string, extra ...string) runOutcome {
	t.Helper()

	o, err := mrpOutcome(t.Context(), bin, filepath.Join(root, "testdata", fixture), mro, tmp, extra...)
	if err != nil {
		t.Fatal(err)
	}

	return o
}

// nfRun is a fixture's run under mro2nf: its outcome, the task name of every
// attempt (nextflowRunOutcome), the log that explains it, and the project's
// dir, unless the transpile is refused.
type nfRun struct {
	outcome  runOutcome
	attempts []string
	log      string
	proj     string
}

// nfRunOutcome is the mro2nf run of a fixture. A transpileRefused fixture
// must fail to transpile, so its outcome is a failure blaming no stage, with
// no attempts. Any other fixture is transpiled and run, with extra launch
// flags.
func nfRunOutcome(t *testing.T, fixture string, extra ...string) nfRun {
	t.Helper()

	refusal, refused := transpileRefused[fixture]
	if !refused {
		proj := transpile(t, fixture)
		o, attempts := nextflowRunOutcome(t, proj, extra...)

		return nfRun{outcome: o, attempts: attempts, log: tailFile(filepath.Join(proj, "run.log")), proj: proj}
	}

	buildBinaries(t)

	err := transpileInto(repoTools(), filepath.Join(root, "testdata", fixture), "pipeline.mro", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("transpile %s: error %v, want the refusal %q", fixture, err, refusal)
	}

	return nfRun{outcome: failedWith(nil), log: err.Error()}
}

// mrpOutcome runs the invocation mro in dir under mrp in tmp, with extra
// flags, and classifies the run.
func mrpOutcome(ctx context.Context, bin, dir, mro, tmp string, extra ...string) (runOutcome, error) {
	_, err := execMrp(ctx, bin, dir, mro, tmp, extra...)

	return mrpRunEnded(err, tmp)
}

// mrpRunEnded classifies the mrp run in tmp that ended with err. Only mrp's
// non-zero exit is a failed run; any other error is returned.
func mrpRunEnded(err error, tmp string) (runOutcome, error) {
	if err == nil {
		return runOutcome{}, nil
	}

	if _, ok := errors.AsType[*exec.ExitError](err); !ok {
		return runOutcome{}, err
	}

	return mrpFailedOutcome(filepath.Join(tmp, "mrp"))
}

// nextflowRunOutcome runs a transpiled project and classifies the run from the
// FAILED attempts in its trace. It also returns the task name of every attempt
// the trace lists. args are the run's launch args.
func nextflowRunOutcome(t *testing.T, proj string, args ...string) (runOutcome, []string) {
	t.Helper()

	o, attempts, err := nextflowOutcome(proj, runNextflowAllowingFailedAttempts(t, proj, append([]string{"-with-trace", "trace.txt"}, args...)...))
	if err != nil {
		t.Fatal(err)
	}

	return o, attempts
}

// nextflowOutcome classifies the Nextflow run of proj that ended with runErr
// from the FAILED attempts in its trace.txt, and returns the task name of
// every attempt the trace lists. A failed run that wrote no trace ran no task,
// so it blames no stage.
func nextflowOutcome(proj string, runErr error) (runOutcome, []string, error) {
	rows, err := parseTrace(filepath.Join(proj, "trace.txt"))

	switch {
	case runErr != nil && errors.Is(err, fs.ErrNotExist):
		return failedWith(nil), nil, nil
	case err != nil:
		return runOutcome{}, nil, err
	}

	attempts := make([]string, len(rows))
	for i, r := range rows {
		attempts[i] = r.Name
	}

	if runErr == nil {
		return runOutcome{}, attempts, nil
	}

	// mrp's retry of a failed job removes its failure files
	// (Metadata.checkedReset), so only a task's last attempt counts.
	last := map[string]int{}
	for i, r := range rows {
		last[r.Name] = i
	}

	var failed []failedAttempt

	for i, r := range rows {
		// PLAN starts the run as mrp starts one, compiling the invocation and
		// reading the overrides file, so its failure is mrp's refusal to make
		// a pipestance, which blames no stage (mrpFailedOutcome).
		if r.Status == "FAILED" && r.Name != "PLAN" && last[r.Name] == i {
			failed = append(failed, failedAttempt{Hash: r.Hash, Exit: r.Exit})
		}
	}

	o, err := nextflowFailedOutcome(filepath.Join(proj, "work"), failed)

	return o, attempts, err
}

// tailFile is tail for a log file, or a note that it could not be read.
func tailFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("    (%v)", err)
	}

	return tail(data, 12)
}
