//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// failPublishFixture fails in a stage the pipeline does not return, after the
// one it returns has finished, unless QC_PASS is set.
const failPublishFixture = "fail_unreturned"

// TestFailedRunPublishesNothing: a run a stage fails publishes nothing,
// though every stage the pipeline returns finished, as mrp writes no outs/,
// whatever errorStrategy the launch sets: 'ignore' runs what it can and then
// fails the run. Once the stage is repaired, -resume runs only what failed
// and the outs, publishes what mrp's restarted pipestance does, and leaves
// every task cached.
func TestFailedRunPublishesNothing(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	bin := martianBin(t)

	for _, tc := range []struct{ name, config, log string }{
		{name: "default"},
		{name: "cloud", config: cloudConfig},
		{name: "finish", config: "process.errorStrategy = 'finish'\n"},
		{name: "ignore", config: "process.errorStrategy = 'ignore'\n", log: "1 stage instances failed and their failures were ignored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shardSkip(t)

			tmp, proj := t.TempDir(), transpile(t, failPublishFixture)
			failThenRepairMrp(t, bin, tmp)

			args := []string{"-c", writeTestFile(t, filepath.Join(proj, "fail.config"), tc.config)}

			if err := runNextflowAllowingFailedAttempts(t, proj, append(args, "-with-trace", "trace.txt")...); err == nil {
				t.Error("the run QC failed exited 0")
			}

			rows := readTrace(t, filepath.Join(proj, "trace.txt"))
			if made := attempts(rows, "MAKE"); len(made) != 1 || made[0].Status != "COMPLETED" {
				t.Errorf("MAKE attempts %+v, want one that completed", made)
			}

			if !slices.ContainsFunc(attempts(rows, "QC"), func(r traceRow) bool { return r.Status == "FAILED" && r.Exit == 42 }) {
				t.Errorf("no QC attempt failed its assertion: %+v", rows)
			}

			if got := filesBelow(t, filepath.Join(proj, "results")); len(got) != 0 {
				t.Errorf("the failed run published %v, want nothing", got)
			}

			log, err := os.ReadFile(filepath.Join(proj, "run.log"))
			if err != nil {
				t.Fatal(err)
			}

			if ignored := "their failures were ignored"; !strings.Contains(string(log), tc.log) || strings.Contains(string(log), ignored) != (tc.log != "") {
				t.Errorf("the run's log says %q: want %t:\n%s", ignored, tc.log != "", tail(log, 40))
			}

			args = append(args, "-c", writeTestFile(t, filepath.Join(proj, "repair.config"), "env.QC_PASS = '1'\n"))
			if err := runNextflow(t, proj, append(args, "-resume", "-with-trace", "repaired.txt")...); err != nil {
				t.Fatalf("the repaired run: %v", err)
			}

			assertRanOnlyRepaired(t, readTrace(t, filepath.Join(proj, "repaired.txt")))
			compareMrpToNextflow(t, failPublishFixture, tmp, proj)
			assertResumeCachesAll(t, proj, args...)
		})
	}
}

// TestUnpublishedRunFails: a run that does not publish an output fails and
// says why, and a launch's own completion handler sees it failed, whether the
// output dir cannot be made or Nextflow refuses the index a launch asks for,
// an exception that before 26.10 it only logs, and exits 0.
func TestUnpublishedRunFails(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java")
	shardSkip(t)

	// The dir would lie below a file, which fails for root too.
	below := filepath.Join(writeTestFile(t, filepath.Join(t.TempDir(), "file"), ""), "results")

	for _, tc := range []struct {
		name, config, log string
		args              []string
	}{
		{name: "output_dir", args: []string{"-output-dir", below}, log: below},
		{name: "index", config: "workflow.output.index.path = 'index.txt'\n", log: "Invalid extension 'txt' for index file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			proj := transpile(t, "cli_typed")
			config := writeTestFile(t, filepath.Join(proj, "launch.config"), tc.config+"workflow.onComplete = { println \"completed: ${workflow.success}\" }\n")

			if err := runNextflowAllowingFailedAttempts(t, proj, append(tc.args, "-c", config, "-with-trace", "trace.txt")...); err == nil {
				t.Error("the run that did not publish its outputs exited 0")
			}

			log, err := os.ReadFile(filepath.Join(proj, "run.log"))
			if err != nil {
				t.Fatal(err)
			}

			for _, want := range []string{tc.log, "completed: false"} {
				if !strings.Contains(string(log), want) {
					t.Errorf("the run's log lacks %q:\n%s", want, tail(log, 40))
				}
			}

			for _, r := range readTrace(t, filepath.Join(proj, "trace.txt")) {
				if r.Status != "COMPLETED" {
					t.Errorf("%s %s, want every task completed", r.Name, r.Status)
				}
			}
		})
	}
}

// failThenRepairMrp runs the fixture under mrp in tmp, which must fail and
// write no outs/, and restarts its pipestance with QC repaired.
func failThenRepairMrp(t *testing.T, bin, tmp string) {
	t.Helper()

	dir := filepath.Join(root, "testdata", failPublishFixture)

	_, err := execMrpVDR(t.Context(), bin, dir, "pipeline.mro", tmp, "disable", nil)

	o, err := mrpRunEnded(err, tmp)
	if err != nil {
		t.Fatal(err)
	}

	if want := failedIn(failAssert, "QC"); !o.equal(want) {
		t.Fatalf("mrp's run: %s, want %s\n%s", o, want, tailFile(filepath.Join(tmp, "mrp.log")))
	}

	if got := filesBelow(t, filepath.Join(tmp, "mrp", "outs")); len(got) != 0 {
		t.Fatalf("mrp's failed run wrote outs %v, want none", got)
	}

	if _, err := execMrpVDR(t.Context(), bin, dir, "pipeline.mro", tmp, "disable", []string{"QC_PASS=1"}); err != nil {
		t.Fatalf("mrp's restart: %v\n%s", err, tailFile(filepath.Join(tmp, "mrp.log")))
	}
}

// assertRanOnlyRepaired requires the resumed run rows traces to have run QC
// and OUTS and reused the rest. QC's other fork may run again, if the
// failure stopped it.
func assertRanOnlyRepaired(t *testing.T, rows []traceRow) {
	t.Helper()

	ran := map[string]bool{}

	for _, r := range rows {
		stage := "OUTS"
		if strings.HasPrefix(r.Name, "QC_MAIN ") {
			stage = "QC"
		} else if !strings.HasPrefix(r.Name, "OUTS") {
			stage = r.Name
		}

		if r.Status != "CACHED" {
			ran[stage] = true
		}
	}

	if len(ran) != 2 || !ran["OUTS"] || !ran["QC"] {
		t.Errorf("the repaired run ran %v, want QC and OUTS alone", ran)
	}
}

// TestIgnoredPlanFailureFailsTheRun: PLAN's failure ends no stage, so under
// errorStrategy 'ignore' only Nextflow's failOnIgnore tells it from a run
// that published nothing because it had nothing to.
func TestIgnoredPlanFailureFailsTheRun(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java")

	proj := transpile(t, failPublishFixture)
	config := writeTestFile(t, filepath.Join(proj, "fail.config"),
		"process.errorStrategy = 'ignore'\nprocess { withName: 'PLAN' { beforeScript = 'exit 3' } }\n")

	if err := runNextflowAllowingFailedAttempts(t, proj, "-c", config, "-with-trace", "trace.txt"); err == nil {
		t.Error("the run whose PLAN failed exited 0")
	}

	if rows := readTrace(t, filepath.Join(proj, "trace.txt")); len(rows) != 1 || rows[0].Name != "PLAN" || rows[0].Status != "FAILED" {
		t.Errorf("the run's attempts are %+v, want PLAN's failure alone", rows)
	}
}
