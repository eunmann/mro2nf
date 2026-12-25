//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// changesStep is the script of pr-validation.yml's change filter.
func changesStep(t *testing.T) string {
	t.Helper()

	job := readWorkflow(t, gateWorkflow).get("jobs").get("changes")

	outputs := job.get("outputs")
	for _, k := range outputs.keys {
		if got, want := scalarOf(outputs.get(k)), "${{ steps.diff.outputs."+k+" }}"; got != want {
			t.Errorf("%s changes output %s = %q, want %q", gateWorkflow, k, got, want)
		}
	}

	steps := job.get("steps").items

	return scalarOf(steps[slices.IndexFunc(steps, stepID("diff"))].get("run"))
}

// prMerge returns a checkout of the merge commit GitHub makes for a PR that
// writes the changed files and removes the removed ones.
func prMerge(t *testing.T, changed, removed []string) string {
	t.Helper()

	dir := t.TempDir()
	write := func(files []string, body string) {
		for _, f := range files {
			p := filepath.Join(dir, f)
			if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(body), 0o644)); err != nil {
				t.Fatal(err)
			}
		}
	}

	releaseGit(t, dir, "init", "-q", "-b", "main")
	write(append(removed, "seed"), "base\n")
	releaseGit(t, dir, "add", "-A")
	releaseGit(t, dir, "commit", "-q", "-m", "base")
	releaseGit(t, dir, "checkout", "-q", "-b", "pr")
	write(changed, "changed\n")

	for _, f := range removed {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}

	releaseGit(t, dir, "add", "-A")
	releaseGit(t, dir, "commit", "-q", "--allow-empty", "-m", "pr")
	releaseGit(t, dir, "checkout", "-q", "main")
	releaseGit(t, dir, "merge", "-q", "--no-ff", "-m", "merge", "pr")

	return dir
}

// TestChangesFilter runs the change filter on PRs: only a path listed as
// read by no code job skips them, the CDK app's own job runs exactly on its
// paths, the bench on what it measures, and an unknown path, a deletion and a
// rename out of the code run every other job.
func TestChangesFilter(t *testing.T) {
	requireTools(t, "bash", "git")

	script := changesStep(t)

	cases := []struct {
		name             string
		changed, removed []string
		code, cdk        string
		bench            bool
	}{
		{name: "docs", changed: []string{"README.md", "docs/usage.md", ".claude/hooks/x.sh", "LICENSE", "deploy/awsbatch-cdk/README.md"}, code: "false", cdk: "false"},
		{name: "cdk", changed: []string{"deploy/awsbatch-cdk/lib/stack.ts", "deploy/awsbatch-cdk/package-lock.json"}, code: "false", cdk: "true"},
		{name: "cdk_removed", removed: []string{"deploy/awsbatch-cdk/lib/old.ts"}, code: "false", cdk: "true"},
		{name: "cdk_go_module", changed: []string{"deploy/awsbatch-cdk/go.mod"}, code: "true", cdk: "true"},
		{name: "unread", changed: []string{".github/dependabot.yml", ".gitignore"}, code: "false", cdk: "false"},
		{name: "normcmp", changed: []string{"scripts/aws/normcmp.py"}, code: "true", cdk: "false"},
		{name: "go", changed: []string{"internal/cg/plan.go"}, code: "true", cdk: "false", bench: true},
		{name: "stage_module", changed: []string{"internal/cgnf/assets/stage.nf"}, code: "true", cdk: "false", bench: true},
		{name: "bundles", changed: []string{"internal/shim/bundle.go"}, code: "true", cdk: "false", bench: true},
		{name: "bench_shape", changed: []string{"bench/zip/pipeline.mro"}, code: "true", cdk: "false", bench: true},
		{name: "bench_harness", changed: []string{"test/e2e/bench_metrics.py"}, code: "true", cdk: "false", bench: true},
		{name: "wiring_tests", changed: []string{"internal/cg/plan_test.go", "internal/cgnf/node_test.go", "internal/shim/x_test.go"}, code: "true", cdk: "false"},
		{name: "unmeasured_code", changed: []string{"internal/cgx/x.go", "cmd/mro2nf/main.go", "test/e2e/golden_test.go"}, code: "true", cdk: "false"},
		{name: "mixed", changed: []string{"docs/usage.md", "deploy/awsbatch-cdk/lib/stack.ts", "go.sum"}, code: "true", cdk: "true"},
		{name: "this_workflow", changed: []string{".github/workflows/pr-validation.yml"}, code: "true", cdk: "true", bench: true},
		{name: "other_workflow", changed: []string{".github/workflows/nightly.yml"}, code: "true", cdk: "false"},
		{name: "shard_weights", changed: []string{"test/shard/weights.json"}, code: "true", cdk: "false"},
		{name: "runtime_image", changed: []string{"deploy/runtime/Dockerfile"}, code: "true", cdk: "false"},
		{name: "nested_gitignore", changed: []string{"testdata/x/.gitignore"}, code: "true", cdk: "false"},
		{name: "unknown", changed: []string{"brand-new-dir/file"}, code: "true", cdk: "false"},
		{name: "lookalike", changed: []string{"deploy/awsbatch-cdk-v2/app.ts"}, code: "true", cdk: "false"},
		{name: "newline", changed: []string{"docs/a\nb.go", "x\n.md"}, code: "false", cdk: "false"},
		{name: "code_moved_to_docs", changed: []string{"docs/plan.go"}, removed: []string{"internal/cg/plan.go"}, code: "true", cdk: "false", bench: true},
		{name: "empty", code: "false", cdk: "false"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := append(slices.Clone(releaseGitEnv), "RUNNER_TEMP="+t.TempDir())
			got := runReleaseStep(t, script, prMerge(t, c.changed, c.removed), env...)

			if diff := cmp.Diff(fmt.Sprintf("code=%s\ncdk=%s\nbench=%t\n", c.code, c.cdk, c.bench), got); diff != "" {
				t.Errorf("verdict (-want +got):\n%s", diff)
			}
		})
	}
}

// TestChangesFilterNeedsMergeCommit: off a merge commit the filter fails,
// which runs every job, rather than report nothing changed.
func TestChangesFilterNeedsMergeCommit(t *testing.T) {
	requireTools(t, "bash", "git")

	dir := prMerge(t, []string{"docs/x"}, nil)
	releaseGit(t, dir, "checkout", "-q", "pr")

	log, out, err := execReleaseStep(t, changesStep(t), dir, append(slices.Clone(releaseGitEnv), "RUNNER_TEMP="+t.TempDir())...)
	if err == nil || out != "" {
		t.Errorf("filter on a plain commit: err %v, output %q; want a failure and no verdict\n%s", err, out, log)
	}
}

const cdkGoTests = "go test -tags e2e -count=1 -run '^TestCDK' ./test/e2e/"

// TestCDKJobCoversSkippedTests: a CDK-only PR skips the e2e lanes, so the CDK
// job itself runs, beside the app's own checks, the Go tests that read the
// app. TestRequiredContextsGatedOnChanges pins when the job skips.
func TestCDKJobCoversSkippedTests(t *testing.T) {
	steps := readWorkflow(t, gateWorkflow).get("jobs").get(cdkJob).get("steps").items

	runs := make([]string, 0, len(steps))
	for _, s := range steps {
		runs = append(runs, scalarOf(s.get("run")))
	}

	for _, want := range []string{"npm ci", "npx tsc --noEmit", "npx cdk synth --quiet", "npm test", cdkGoTests} {
		if !slices.Contains(runs, want) {
			t.Errorf("%s job never runs %q", cdkJob, want)
		}
	}
}

var (
	// skippedPathReader matches a Go string naming a path the filter lets
	// skip the code jobs.
	skippedPathReader = regexp.MustCompile(`"[^"\n]*(?:awsbatch-cdk|dependabot\.yml)[^"\n]*"`)
	testFunc          = regexp.MustCompile(`(?m)^func (Test\w+)\(`)
)

// TestSkippedPathsHaveNoOtherReader keeps the filter's skip list true: the
// only Go file that names a skipped path, beside this one, holds TestCDK*
// tests alone, which the CDK job runs.
func TestSkippedPathsHaveNoOtherReader(t *testing.T) {
	readers := 0

	for _, top := range []string{"cmd", "internal", "test", "vendor-martian"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || d.Name() == "workflow_changes_test.go" {
				return err
			}

			src, err := os.ReadFile(path)
			if err != nil || !skippedPathReader.Match(src) {
				return err
			}

			readers++

			for _, m := range testFunc.FindAllSubmatch(src, -1) {
				if !strings.HasPrefix(string(m[1]), "TestCDK") {
					t.Errorf("%s names a path the change filter skips, but %s runs in no job of such a PR: %s",
						path, m[1], skippedPathReader.Find(src))
				}
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	if readers != 1 {
		t.Errorf("found %d Go files naming a skipped path, want cdk_lifecycle_test.go alone", readers)
	}
}
