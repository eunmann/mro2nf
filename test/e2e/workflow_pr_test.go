//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// suiteJobs are each workflow's jobs that run the Nextflow suites, each with
// the make target it runs.
var suiteJobs = map[string]map[string]string{
	gateWorkflow:    {"e2e-shard": "make test-e2e", "e2e-docker": "make test-e2e-docker"},
	nightlyWorkflow: {"e2e": "make test-e2e", "docker": "make test-e2e-docker"},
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
