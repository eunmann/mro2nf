//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// suiteJobs are each workflow's jobs that run the Nextflow suites, each with
// the make target it runs.
var suiteJobs = map[string]map[string]string{
	gateWorkflow:    {"e2e-shard": "make test-e2e", "e2e-docker": "make test-e2e-docker"},
	nightlyWorkflow: {"e2e": "make test-e2e-full", "docker": "make test-e2e-docker"},
}

// makeSkip is the -skip pattern of the go test command make target runs.
func makeSkip(t *testing.T, target string) *regexp.Regexp {
	t.Helper()

	cmd := exec.Command("make", "-n", target)
	cmd.Dir = root

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s: %v\n%s", target, err, out)
	}

	m := regexp.MustCompile(`(?m)^go test .* -skip '([^']+)'$`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("make -n %s runs no go test -skip:\n%s", target, out)
	}

	return regexp.MustCompile(string(m[1]))
}

// nightlyOnlyTests are the tests of the nightly's e2e suite a PR does not run:
// generated and corpus programs beyond the fixtures, and tests that measure
// scaling.
var nightlyOnlyTests = []string{
	"TestCorpusStubDiff", "TestGenDiff", "TestGroupingScalesLinearly", "TestLaunchEdges", "TestMrpDiffBenchJobs",
}

// TestE2ETargetsPartitionTheSuite: make test-e2e, which a PR runs, holds every
// test of make test-e2e-full, which the nightly runs, but nightlyOnlyTests.
func TestE2ETargetsPartitionTheSuite(t *testing.T) {
	requireTools(t, "make")

	pr, full := makeSkip(t, "test-e2e"), makeSkip(t, "test-e2e-full")

	files, err := filepath.Glob(filepath.Join(root, "test", "e2e", "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}

	var nightly []string

	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		for _, m := range testFunc.FindAllSubmatch(src, -1) {
			switch name := string(m[1]); {
			case full.MatchString(name) && !pr.MatchString(name):
				t.Errorf("a PR runs %s and the nightly's make test-e2e-full does not", name)
			case pr.MatchString(name) && !full.MatchString(name):
				nightly = append(nightly, name)
			}
		}
	}

	slices.Sort(nightly)

	if diff := cmp.Diff(nightlyOnlyTests, nightly); diff != "" {
		t.Errorf("tests the nightly alone runs (-want +got):\n%s", diff)
	}
}

// TestPRPublishesOnTheFloor: a PR runs the tests of what Nextflow before 26.10
// publishes otherwise on the floor the generated nextflow.config declares,
// once, in the suite's job after the suite, and unsharded, so neither test
// skips itself there.
func TestPRPublishesOnTheFloor(t *testing.T) {
	steps := readWorkflow(t, gateWorkflow).get("jobs").get("e2e-shard").get("steps").items
	suite := slices.IndexFunc(steps, func(s *yamlNode) bool { return scalarOf(s.get("run")) == "make test-e2e" })
	at := slices.IndexFunc(steps, func(s *yamlNode) bool { return s.get("env").get("NXF_VER") != nil })

	if suite < 0 || at < suite {
		t.Fatalf("%s e2e-shard: make test-e2e at step %d and one setting NXF_VER at %d; want that after the suite", gateWorkflow, suite, at)
	}

	step := steps[at]
	got := []string{scalarOf(step.get("if")), scalarOf(step.get("env").get("NXF_VER")), scalarOf(step.get("env").get("E2E_SHARD_TOTAL"))}

	if d := cmp.Diff([]string{"${{ matrix.shard == 0 }}", nextflowFloor(t), "1"}, got); d != "" {
		t.Errorf("the floor step's if, NXF_VER and E2E_SHARD_TOTAL (-want +got):\n%s", d)
	}

	if run := scalarOf(step.get("run")); !strings.Contains(run, "nextflow -version\n") || !strings.Contains(run, " -run '^TestBlankNamesPublish$|^TestUnpublishedRunFails$' ") {
		t.Errorf("the floor step runs %q, want it to download Nextflow and run TestBlankNamesPublish and TestUnpublishedRunFails", run)
	}
}

const uploadArtifact = "actions/upload-artifact@"

// TestSuitesUploadRunLogsOnFailure requires each suite job to upload, after
// its suite and only when it failed, the dir the harness keeps a failed
// test's run logs in, under a name unique to the job and matrix entry, with
// the upload-artifact commit nightly.yml pins.
func TestSuitesUploadRunLogsOnFailure(t *testing.T) {
	pinned := uploadArtifactRefs(t, nightlyWorkflow)
	if len(pinned) != 1 {
		t.Fatalf("%s uses upload-artifact at %q, want one pinned commit", nightlyWorkflow, pinned)
	}

	for workflow, suites := range suiteJobs {
		checkSuiteUploads(t, workflow, suites, pinned[0])
	}
}

func checkSuiteUploads(t *testing.T, workflow string, suites map[string]string, pinned string) {
	t.Helper()

	jobs := readWorkflow(t, workflow).get("jobs")
	names := map[string]string{}

	for id, target := range suites {
		job := jobs.get(id)
		steps := job.get("steps").items

		suite := slices.IndexFunc(steps, func(s *yamlNode) bool { return scalarOf(s.get("run")) == target })
		upload := slices.IndexFunc(steps, func(s *yamlNode) bool { return strings.HasPrefix(scalarOf(s.get("uses")), uploadArtifact) })

		if suite < 0 || upload < suite {
			t.Errorf("%s job %q: %q at step %d, upload-artifact at step %d; want the upload after the suite", workflow, id, target, suite, upload)

			continue
		}

		step := steps[upload]
		if got := scalarOf(step.get("uses")); got != pinned {
			t.Errorf("%s job %q uses %q, want %q as %s pins it", workflow, id, got, pinned, nightlyWorkflow)
		}

		if got := scalarOf(step.get("if")); got != "${{ failure() }}" {
			t.Errorf("%s job %q upload runs if %q, want only on failure", workflow, id, got)
		}

		if got := scalarOf(step.get("with").get("path")); got != e2eArtifactsDefault+"/" {
			t.Errorf("%s job %q uploads %q, want the harness's %s/", workflow, id, got, e2eArtifactsDefault)
		}

		name := scalarOf(step.get("with").get("name"))
		if matrix := job.get("strategy").get("matrix"); matrix != nil {
			for _, k := range matrix.keys {
				if !strings.Contains(name, "${{ matrix."+k+" }}") {
					t.Errorf("%s job %q artifact %q does not name its %s, so the matrix's uploads collide", workflow, id, name, k)
				}
			}
		}

		if other, dup := names[name]; dup || name == "" {
			t.Errorf("%s jobs %q and %q upload the same artifact name %q", workflow, other, id, name)
		}

		names[name] = id
	}
}

// uploadArtifactRefs is every distinct upload-artifact `uses:` in file.
func uploadArtifactRefs(t *testing.T, file string) []string {
	t.Helper()

	var refs []string

	jobs := readWorkflow(t, file).get("jobs")
	for _, id := range jobs.keys {
		for _, s := range jobs.get(id).get("steps").items {
			if uses := scalarOf(s.get("uses")); strings.HasPrefix(uses, uploadArtifact) && !slices.Contains(refs, uses) {
				refs = append(refs, uses)
			}
		}
	}

	return refs
}
