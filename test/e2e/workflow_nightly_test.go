//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	nightlyWorkflow = "nightly.yml"

	// nightlyJobPrefix starts every nightly job name. No required context
	// starts with it, so no matrix expansion of a nightly name can post one.
	nightlyJobPrefix = "Nightly"

	// nightlyFailureGate keeps a dispatch from another branch, which may be
	// trying out its own broken nightly, from filing the main-branch issue.
	nightlyFailureGate = "${{ failure() && github.ref == 'refs/heads/main' }}"
)

// TestNightlyRunsOnSchedule pins the nightly triggers: a cron schedule plus a
// manual dispatch, and no push or PR trigger, whose failures would open the
// nightly failure issue for a branch's own breakage.
func TestNightlyRunsOnSchedule(t *testing.T) {
	on := readWorkflow(t, nightlyWorkflow).get("on")

	sched := on.get("schedule")
	if sched == nil || len(sched.items) == 0 {
		t.Fatalf("%s has no schedule trigger", nightlyWorkflow)
	}

	for _, s := range sched.items {
		if c := s.get("cron"); c == nil || c.scalar == "" {
			t.Errorf("%s schedule entry has no cron", nightlyWorkflow)
		}
	}

	if on.get("workflow_dispatch") == nil {
		t.Errorf("%s has no workflow_dispatch trigger", nightlyWorkflow)
	}

	for _, ev := range []string{"push", "pull_request", "pull_request_target"} {
		if on.get(ev) != nil {
			t.Errorf("%s triggers on %s", nightlyWorkflow, ev)
		}
	}
}

// TestNightlyNoRequiredContexts holds every nightly job name to the
// "Nightly" prefix. TestRequiredContextsOnlyFromPRValidation compares names
// as written, so a `${{ matrix.* }}` name could still expand to a required
// context and satisfy branch protection; a prefixed name cannot.
func TestNightlyNoRequiredContexts(t *testing.T) {
	for _, c := range requiredContexts {
		if strings.HasPrefix(c, nightlyJobPrefix) {
			t.Fatalf("required context %q starts with %q; the prefix no longer separates the tiers", c, nightlyJobPrefix)
		}
	}

	for _, j := range workflowJobs(t, nightlyWorkflow) {
		if !strings.HasPrefix(j.name, nightlyJobPrefix+" ") {
			t.Errorf("%s job %q is named %q, want a %q prefix", nightlyWorkflow, j.id, j.name, nightlyJobPrefix+" ")
		}
	}
}

// TestNightlyFailureReport pins the job that opens or updates the nightly
// failure issue: it runs only on a main-branch failure, after every other
// job, and holds the issues permission its gh calls need.
func TestNightlyFailureReport(t *testing.T) {
	jobs := workflowJobs(t, nightlyWorkflow)

	var (
		reporters []workflowJob
		others    []string
	)

	for _, j := range jobs {
		if j.cond == nightlyFailureGate {
			reporters = append(reporters, j)
		} else {
			others = append(others, j.id)
		}
	}

	if len(reporters) != 1 {
		t.Fatalf("%s has %d jobs with if %q, want 1", nightlyWorkflow, len(reporters), nightlyFailureGate)
	}

	r := reporters[0]

	needs := slices.Sorted(slices.Values(r.needs))
	slices.Sort(others)

	if diff := cmp.Diff(others, needs); diff != "" {
		t.Errorf("report job %q must need every other job (-want +got):\n%s", r.id, diff)
	}

	job := readWorkflow(t, nightlyWorkflow).get("jobs").get(r.id)
	if got := job.get("permissions").get("issues"); got == nil || got.scalar != "write" {
		t.Errorf("report job %q lacks permissions issues: write", r.id)
	}

	requireTools(t, "bash", "jq")

	step := job.get("steps").items[0]
	if got := scalarOf(step.get("env").get("NEEDS")); got != "${{ toJSON(needs) }}" {
		t.Errorf("report job %q env NEEDS = %q, want every job's result", r.id, got)
	}

	const results = `{"gate":{"result":"success"},"e2e":{"result":"failure"},"scale":{"result":"skipped"},"vulncheck":{"result":"failure"}}`

	for issue, want := range map[string]string{"": "issue\ncreate\n", "17": "issue\ncomment\n17\n"} {
		log := runIssueStep(t, scalarOf(step.get("run")), "", issue, "NEEDS="+results)
		if !strings.HasPrefix(log, want) || !strings.Contains(log, "https://run/1") || !strings.Contains(log, "Failed jobs: e2e, vulncheck.") {
			t.Errorf("open issue %q: gh got\n%s\nwant it to start %q and name the run and the failed jobs", issue, log, want)
		}
	}
}

var manifestFloor = regexp.MustCompile(`(?m)^manifest\.nextflowVersion = '!>=([0-9.]+)'$`)

// nextflowFloor is the oldest Nextflow the generated nextflow.config declares.
func nextflowFloor(t *testing.T) string {
	t.Helper()

	proj := transpile(t, "file_min")

	cfg, err := os.ReadFile(filepath.Join(proj, "nextflow.config"))
	if err != nil {
		t.Fatalf("read nextflow.config: %v", err)
	}

	m := manifestFloor.FindSubmatch(cfg)
	if m == nil {
		t.Fatalf("generated nextflow.config declares no manifest.nextflowVersion floor:\n%s", cfg)
	}

	return string(m[1])
}

// nightlySuiteJobs are the nightly jobs that run an e2e suite on the Nextflow
// matrix.
var nightlySuiteJobs = []string{"e2e", "docker"}

// TestNightlyNextflowFloor requires every nightly suite matrix to run the
// Nextflow floor the generated nextflow.config declares, and latest stable,
// so a floor bump in the emitter moves the CI floor with it.
func TestNightlyNextflowFloor(t *testing.T) {
	floor := nextflowFloor(t)
	jobs := readWorkflow(t, nightlyWorkflow).get("jobs")

	for _, id := range nightlySuiteJobs {
		got := jobs.get(id).get("strategy").get("matrix").get("nextflow").list()

		for _, want := range []string{floor, "latest-stable"} {
			if !slices.Contains(got, want) {
				t.Errorf("%s %s matrix nextflow %q lacks %q", nightlyWorkflow, id, got, want)
			}
		}
	}
}

// TestNightlyShardsPartitionSuite holds the nightly e2e shards to harness
// shardSkip's contract: E2E_SHARD_TOTAL is the shard count and the shards are
// 0..N-1, so their union runs every test exactly once.
func TestNightlyShardsPartitionSuite(t *testing.T) {
	job := readWorkflow(t, nightlyWorkflow).get("jobs").get("e2e")

	shards := job.get("strategy").get("matrix").get("shard").list()
	if len(shards) < 2 {
		t.Fatalf("%s e2e matrix shard %q: want at least 2 shards", nightlyWorkflow, shards)
	}

	for i, s := range shards {
		if s != strconv.Itoa(i) {
			t.Errorf("%s e2e matrix shard %q is not the contiguous range 0..%d", nightlyWorkflow, shards, len(shards)-1)

			break
		}
	}

	env := job.get("env")
	if got, want := env.get("E2E_SHARD_TOTAL").scalar, strconv.Itoa(len(shards)); got != want {
		t.Errorf("%s e2e E2E_SHARD_TOTAL = %q, want %q (the shard count)", nightlyWorkflow, got, want)
	}

	if got := env.get("E2E_SHARD_INDEX").scalar; got != "${{ matrix.shard }}" {
		t.Errorf("%s e2e E2E_SHARD_INDEX = %q, want the matrix shard", nightlyWorkflow, got)
	}
}

// The `if:` of the nightly suite jobs: each runs in one tier, and a scheduled
// run skips the suites once their commit, Nextflow release and tier passed.
const (
	nightlyDailyGate  = "${{ needs.gate.outputs.run == 'true' && needs.gate.outputs.tier == 'daily' }}"
	nightlyWeeklyGate = "${{ needs.gate.outputs.run == 'true' && needs.gate.outputs.tier == 'weekly' }}"
)

// nightlyHeavyJobs are the suite jobs of the weekly tier; every other suite
// job is daily.
var nightlyHeavyJobs = []string{"scale", "gendiff"}

// nightlyMarkGate lets the pass record run beside the other tier's skipped
// jobs, which the implicit success() would treat as a reason to skip it.
const nightlyMarkGate = "${{ !failure() && !cancelled() && needs.gate.outputs.run == 'true' }}"

// nightlyScanGate runs a scan job every day, whatever the change gate's
// verdict.
const nightlyScanGate = "${{ needs.gate.outputs.tier == 'daily' }}"

// nightlyScanJobs check the commit against data that changes without it,
// vulnerability databases and Debian's packages, so a pass on the commit
// cannot skip them.
var nightlyScanJobs = []string{"vulncheck", "imagescan"}

// TestNightlySuitesWaitOnChangeGate requires every suite job to need the
// change gate and run only on its verdict, in its tier, and the pass record
// to need every suite job and run only when none failed, so a pass is
// recorded only when all of its tier's suites ran green.
func TestNightlySuitesWaitOnChangeGate(t *testing.T) {
	var suites []string

	var mark workflowJob

	for _, j := range workflowJobs(t, nightlyWorkflow) {
		switch {
		case j.id == "gate" || j.id == "report" || slices.Contains(nightlyScanJobs, j.id):
		case j.id == "mark":
			mark = j
		default:
			suites = append(suites, j.id)

			want := nightlyDailyGate
			if slices.Contains(nightlyHeavyJobs, j.id) {
				want = nightlyWeeklyGate
			}

			if !slices.Contains(j.needs, "gate") || j.cond != want {
				t.Errorf("job %q: needs %q, if %q; want needs gate, if %q", j.id, j.needs, j.cond, want)
			}
		}
	}

	if mark.id == "" {
		t.Fatalf("%s has no mark job", nightlyWorkflow)
	}

	for _, s := range suites {
		if !slices.Contains(mark.needs, s) {
			t.Errorf("mark job does not need suite job %q, so a pass could be recorded without it", s)
		}
	}

	if mark.cond != nightlyMarkGate {
		t.Errorf("mark job has if %q, want %q", mark.cond, nightlyMarkGate)
	}
}

// TestNightlyScansRunDaily requires every scan job to run each day on the
// gate's tier alone, and the pass record not to need it: a new advisory
// must not withhold the suites' record, and the record cannot skip a scan.
func TestNightlyScansRunDaily(t *testing.T) {
	jobs := workflowJobs(t, nightlyWorkflow)

	for _, id := range nightlyScanJobs {
		i := slices.IndexFunc(jobs, func(j workflowJob) bool { return j.id == id })
		if i < 0 {
			t.Errorf("%s has no scan job %q", nightlyWorkflow, id)

			continue
		}

		if j := jobs[i]; !slices.Contains(j.needs, "gate") || j.cond != nightlyScanGate {
			t.Errorf("scan job %q: needs %q, if %q; want needs gate, if %q", j.id, j.needs, j.cond, nightlyScanGate)
		}
	}

	mark := slices.IndexFunc(jobs, func(j workflowJob) bool { return j.id == "mark" })
	if mark < 0 {
		t.Fatalf("%s has no mark job", nightlyWorkflow)
	}

	for _, s := range nightlyScanJobs {
		if slices.Contains(jobs[mark].needs, s) {
			t.Errorf("mark job needs scan job %q", s)
		}
	}
}

// nightlyJobRuns are the commands of nightly jobs that run checks a PR runs
// not at all, or only when it changes what they check.
var nightlyJobRuns = map[string][]string{
	"unit":      {"go test -race ./...", "make test-timing"},
	"bench":     {"make bench"},
	"lint":      {"make lint-check"},
	"vulncheck": {"make vulncheck"},
}

var makeVulncheck = regexp.MustCompile(`(?m)^vulncheck: build .*\n((?:\t.*\n)+)`)

// TestNightlyChecksCodeAndAdvisories pins the daily unit tests, those that
// measure time included, bench, lint, and govulncheck on the source and on
// every binary make build builds, mrjob included, which PR Validation's Lint
// job runs too.
func TestNightlyChecksCodeAndAdvisories(t *testing.T) {
	jobs := readWorkflow(t, nightlyWorkflow).get("jobs")

	for id, runs := range nightlyJobRuns {
		for _, run := range runs {
			if !slices.ContainsFunc(jobs.get(id).get("steps").items, func(s *yamlNode) bool { return scalarOf(s.get("run")) == run }) {
				t.Errorf("%s job %q never runs %q", nightlyWorkflow, id, run)
			}
		}
	}

	lint := readWorkflow(t, gateWorkflow).get("jobs").get("lint").get("steps").items
	if !slices.ContainsFunc(lint, func(s *yamlNode) bool { return scalarOf(s.get("run")) == "make vulncheck" }) {
		t.Errorf("%s lint job never runs make vulncheck", gateWorkflow)
	}

	raw, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}

	m := makeVulncheck.FindSubmatch(raw)
	if m == nil {
		t.Fatal("Makefile has no vulncheck target that builds first")
	}

	for _, want := range []string{"$(GOVULNCHECK) ./...", "for b in $(BINS) mrjob;", "$(GOVULNCHECK) -mode=binary $$b"} {
		if !strings.Contains(string(m[1]), want) {
			t.Errorf("Makefile vulncheck recipe lacks %q:\n%s", want, m[1])
		}
	}
}

// nightlyWeeklyCron is the schedule of the weekly tier.
const nightlyWeeklyCron = "17 6 * * 0"

// TestNightlyHeavyJobsRunWeekly runs the gate's tier step for every schedule
// and for a dispatch with and without `heavy`: only the weekly cron and the
// `heavy` input pick the weekly tier, which alone runs nightlyHeavyJobs, and
// the tier is part of the pass key, so one tier's pass never skips the other.
func TestNightlyHeavyJobsRunWeekly(t *testing.T) {
	requireTools(t, "bash")

	wf := readWorkflow(t, nightlyWorkflow)

	heavy := wf.get("on").get("workflow_dispatch").get("inputs").get("heavy")
	if scalarOf(heavy.get("type")) != "boolean" || scalarOf(heavy.get("default")) != "false" {
		t.Errorf("%s workflow_dispatch input heavy: want type boolean, default false", nightlyWorkflow)
	}

	type trigger struct{ event, schedule, heavy, want string }

	schedules := wf.get("on").get("schedule").items

	triggers := make([]trigger, 0, len(schedules)+2)
	triggers = append(triggers, trigger{"workflow_dispatch", "", "false", "daily"}, trigger{"workflow_dispatch", "", "true", "weekly"})

	crons := make([]string, 0, len(schedules))

	for _, s := range schedules {
		cron := scalarOf(s.get("cron"))
		crons = append(crons, cron)

		want := "daily"
		if cron == nightlyWeeklyCron {
			want = "weekly"
		}

		triggers = append(triggers, trigger{"schedule", cron, "", want})
	}

	if !slices.Contains(crons, nightlyWeeklyCron) || len(crons) < 2 {
		t.Errorf("%s schedules %q: want a daily cron and the weekly %q", nightlyWorkflow, crons, nightlyWeeklyCron)
	}

	steps := wf.get("jobs").get("gate").get("steps").items
	tierStep := steps[slices.IndexFunc(steps, func(s *yamlNode) bool { return scalarOf(s.get("id")) == "tier" })]

	for _, tr := range triggers {
		if got := runTierStep(t, scalarOf(tierStep.get("run")), tr.event, tr.schedule, tr.heavy); got != tr.want {
			t.Errorf("%s (schedule %q, heavy %q): tier %q, want %q", tr.event, tr.schedule, tr.heavy, got, tr.want)
		}
	}

	key := steps[slices.IndexFunc(steps, func(s *yamlNode) bool { return scalarOf(s.get("id")) == "key" })]
	if !strings.Contains(scalarOf(key.get("run")), "-$TIER\"") {
		t.Errorf("%s gate key does not end in the tier", nightlyWorkflow)
	}
}

// runTierStep runs the gate's tier script as Actions would for the trigger
// and returns the tier it outputs.
func runTierStep(t *testing.T, script, event, schedule, heavy string) string {
	t.Helper()

	out := filepath.Join(t.TempDir(), "output")

	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "EVENT="+event, "SCHEDULE="+schedule, "HEAVY="+heavy, "GITHUB_OUTPUT="+out)

	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tier step: %v\n%s", err, b)
	}

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	return strings.TrimPrefix(strings.TrimSpace(string(data)), "tier=")
}

var scaleTestFunc = regexp.MustCompile(`(?m)^func (TestScale\w+)\(`)

// TestNightlyScaleMatrixRunsEveryShape requires the scale job's matrix to
// run every TestScale function in test/e2e/scale_test.go, one per job, so a
// new shape cannot go unrun, and each job's -run pattern to end at its
// shape, as some shapes' names are prefixes of others (Split,
// SplitBroadcast).
func TestNightlyScaleMatrixRunsEveryShape(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(root, "test", "e2e", "scale_test.go"))
	if err != nil {
		t.Fatal(err)
	}

	funcs := scaleTestFunc.FindAllSubmatch(src, -1)

	want := make([]string, 0, len(funcs))
	for _, m := range funcs {
		want = append(want, string(m[1]))
	}

	job := readWorkflow(t, nightlyWorkflow).get("jobs").get("scale")
	shapes := job.get("strategy").get("matrix").get("shape").list()

	got := make([]string, 0, len(shapes))
	for _, s := range shapes {
		got = append(got, "TestScale"+s)
	}

	slices.Sort(want)
	slices.Sort(got)

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s scale matrix shapes != TestScale functions (-want +got):\n%s", nightlyWorkflow, diff)
	}

	run := fmt.Sprintf("make test-scale SCALE_RUN='^TestScale${{ matrix.shape }}$' SCALE_TIMEOUT=%.0fm", scaleShapeTimeout.Minutes())
	if !slices.ContainsFunc(job.get("steps").items, func(s *yamlNode) bool { return scalarOf(s.get("run")) == run }) {
		t.Errorf("%s scale job never runs %q", nightlyWorkflow, run)
	}
}

// nightlyArtifacts are the nightly jobs whose results are an artifact, with
// the dir each uploads.
var nightlyArtifacts = map[string]string{"scale": "artifacts/scale/", "gendiff": "artifacts/gen-diff/"}

// TestNightlyUploadsArtifacts requires each artifact job to upload its dir
// in a step that runs whatever the suite's outcome, so a failed night keeps
// the results that explain it.
func TestNightlyUploadsArtifacts(t *testing.T) {
	jobs := readWorkflow(t, nightlyWorkflow).get("jobs")

	for id, dir := range nightlyArtifacts {
		uploads := slices.ContainsFunc(jobs.get(id).get("steps").items, func(s *yamlNode) bool {
			return strings.HasPrefix(scalarOf(s.get("uses")), "actions/upload-artifact@") &&
				scalarOf(s.get("with").get("path")) == dir && scalarOf(s.get("if")) == "${{ always() }}"
		})
		if !uploads {
			t.Errorf("%s job %q has no `if: ${{ always() }}` upload-artifact step for %s", nightlyWorkflow, id, dir)
		}
	}
}

// TestNightlyGenDiffRunsRandomSeeds requires the gen-diff job to run make
// gen-diff on its default random seeds, under a time budget, with the mrp
// the differential needs.
func TestNightlyGenDiffRunsRandomSeeds(t *testing.T) {
	job := readWorkflow(t, nightlyWorkflow).get("jobs").get("gendiff")

	if scalarOf(job.get("env").get("GEN_BUDGET")) == "" {
		t.Errorf("%s gendiff job sets no GEN_BUDGET", nightlyWorkflow)
	}

	if job.get("env").get("GEN_SEEDS") != nil {
		t.Errorf("%s gendiff job sets GEN_SEEDS; the nightly runs the random default", nightlyWorkflow)
	}

	var runs, martian bool

	for _, s := range job.get("steps").items {
		run := scalarOf(s.get("run"))
		runs = runs || strings.HasPrefix(run, "make gen-diff ") && !strings.Contains(run, "GEN_SEEDS")
		martian = martian || scalarOf(s.get("uses")) == "./.github/actions/setup-martian"
	}

	if !runs || !martian {
		t.Errorf("%s gendiff job: runs make gen-diff without GEN_SEEDS %v, sets up mrp %v; want both", nightlyWorkflow, runs, martian)
	}
}

// nightlyDivergenceTitle is the exact title, and so the dedupe key, of the
// issue the gen-diff job files its divergences on.
const nightlyDivergenceTitle = "Generative differential: new divergences"

// fakeGh stands in for gh: `issue list` prints $FAKE_ISSUE, and every other
// call appends its arguments, one per line, to $FAKE_GH_LOG.
const fakeGh = `#!/bin/bash
if [ "$1 $2" = "issue list" ]; then echo "$FAKE_ISSUE"; exit 0; fi
printf '%s\n' "$@" >> "$FAKE_GH_LOG"
`

// TestNightlyGenDiffFilesDivergences runs the gen-diff job's issue step
// against a fake gh: with no open tracking issue it opens one, with one it
// comments, and the body names the run, each seed with its finding keys and
// the artifact. Only that job and the report job may write issues.
func TestNightlyGenDiffFilesDivergences(t *testing.T) {
	requireTools(t, "bash", "jq")

	wf := readWorkflow(t, nightlyWorkflow)
	job := wf.get("jobs").get("gendiff")

	if wf.get("permissions").get("issues") != nil {
		t.Errorf("%s grants issues at the workflow level", nightlyWorkflow)
	}

	for _, id := range wf.get("jobs").keys {
		writes := scalarOf(wf.get("jobs").get(id).get("permissions").get("issues")) == "write"
		if writes != (id == "gendiff" || id == "report") {
			t.Errorf("%s job %q issues: write = %v, want it only on gendiff and report", nightlyWorkflow, id, writes)
		}
	}

	steps := job.get("steps").items

	i := slices.IndexFunc(steps, func(s *yamlNode) bool { return strings.Contains(scalarOf(s.get("run")), "gh issue") })
	if i < 0 {
		t.Fatalf("%s gendiff job has no issue step", nightlyWorkflow)
	}

	if cond := scalarOf(steps[i].get("if")); !strings.Contains(cond, "!cancelled()") || !strings.Contains(cond, "refs/heads/main") {
		t.Errorf("gendiff issue step if %q: want it after a failed run too, and only on main", cond)
	}

	findings := filepath.Join(t.TempDir(), "divergences.jsonl")
	lines := `{"seed":42,"findings":["default outs:r0","default abi:ST0 main"],"fixture":"gen_0123456789ab"}` + "\n"

	if err := os.WriteFile(findings, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, issue := range []string{"", "17"} {
		log := runIssueStep(t, scalarOf(steps[i].get("run")), findings, issue)

		want := []string{"issue", "create", "--title", nightlyDivergenceTitle, "--body"}
		if issue != "" {
			want = []string{"issue", "comment", issue, "--body"}
		}

		if !strings.HasPrefix(log, strings.Join(want, "\n")+"\n") {
			t.Errorf("open issue %q: gh got\n%s\nwant it to start %q", issue, log, want)
		}

		for _, part := range []string{"https://run/1", "https://artifact/2", "seed 42", "`gen_0123456789ab`", "`default outs:r0`, `default abi:ST0 main`"} {
			if !strings.Contains(log, part) {
				t.Errorf("open issue %q: body lacks %q:\n%s", issue, part, log)
			}
		}
	}
}

// runIssueStep runs an issue step with a fake gh on PATH, the findings file,
// the open issue number (or "") gh reports and env added, and returns the
// arguments of gh's create or comment call.
func runIssueStep(t *testing.T, script, findings, issue string, env ...string) string {
	t.Helper()

	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "gh.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGh), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "FAKE_GH_LOG="+log, "FAKE_ISSUE="+issue,
		"GEN_FINDINGS="+findings, "RUN_URL=https://run/1", "ARTIFACT_URL=https://artifact/2", "GITHUB_SHA=abc123")
	cmd.Env = append(cmd.Env, env...)

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("issue step: %v\n%s", err, out)
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// nightlyCorpus are the repos the corpus job fetches, by their pinned
// commit: the AGPL pipeline repos (#653). CI fetches no 10x-licensed or
// unlicensed repo; the repo commits none.
func nightlyCorpus() map[string]string {
	return map[string]string{
		"10XGenomics/supernova":                         "b82c3d8efa68bda2d95f30621cd6d91308ce11a2",
		"10XGenomics/supernova-chili-pepper":            "a8defc71fa9a29d6d20a184155ddb9c86362c2a8",
		"10XGenomics/single-cell-3prime-snp-clustering": "0d03f4131ecb41af8bcf2ba1265bb0af7847c9f7",
		"MGI-tech-bioinformatics/SuperPlus":             "066f214bcb141e958ee4a062ce30e181d6e85821",
	}
}

// fakeTool stands in for git and make: each call appends its name and
// arguments, as one line, to $FAKE_LOG.
const fakeTool = `#!/bin/bash
echo "$(basename "$0") $*" >> "$FAKE_LOG"
`

// TestNightlyCorpusFetchesPinnedAGPL runs the corpus job's fetch and sweep
// steps against a fake git and make for each matrix entry: the job fetches
// exactly the nightlyCorpus repos, each by its pinned commit alone, and
// runs make test-corpus on the repo's MROPATH below the checkout.
func TestNightlyCorpusFetchesPinnedAGPL(t *testing.T) {
	requireTools(t, "bash")

	job := readWorkflow(t, nightlyWorkflow).get("jobs").get("corpus")
	steps := job.get("steps").items

	fetch := slices.IndexFunc(steps, func(s *yamlNode) bool { return strings.Contains(scalarOf(s.get("run")), "git -C") })
	sweep := slices.IndexFunc(steps, func(s *yamlNode) bool { return strings.HasPrefix(scalarOf(s.get("run")), "make test-corpus ") })

	if fetch < 0 || sweep < 0 {
		t.Fatalf("%s corpus job: fetch step %d, make test-corpus step %d; want both", nightlyWorkflow, fetch, sweep)
	}

	got := map[string]string{}

	for _, inc := range job.get("strategy").get("matrix").get("include").items {
		repo, commit, mropath := scalarOf(inc.get("repo")), scalarOf(inc.get("commit")), scalarOf(inc.get("mropath"))
		got[repo] = commit

		tmp := t.TempDir()
		log := runCorpusSteps(t, []string{scalarOf(steps[fetch].get("run")), scalarOf(steps[sweep].get("run"))},
			[]string{"REPO=" + repo, "COMMIT=" + commit, "MROPATH_IN_REPO=" + mropath, "RUNNER_TEMP=" + tmp})

		roots := strings.Split(mropath, ":")
		for i, r := range roots {
			roots[i] = tmp + "/corpus/" + r
		}

		for _, want := range []string{
			"git -C " + tmp + "/corpus fetch -q --depth 1 https://github.com/" + repo + " " + commit,
			"make test-corpus CORPUS=" + strings.Join(roots, ":"),
		} {
			if !slices.Contains(log, want) {
				t.Errorf("%s: the corpus job runs\n%s\nwant %q among them", repo, strings.Join(log, "\n"), want)
			}
		}
	}

	if d := cmp.Diff(nightlyCorpus(), got); d != "" {
		t.Errorf("%s corpus job repos (-nightlyCorpus +matrix):\n%s", nightlyWorkflow, d)
	}

	for step, env := range map[int]map[string]string{
		fetch: {"REPO": "${{ matrix.repo }}", "COMMIT": "${{ matrix.commit }}"},
		sweep: {"MROPATH_IN_REPO": "${{ matrix.mropath }}"},
	} {
		for k, v := range env {
			if got := scalarOf(steps[step].get("env").get(k)); got != v {
				t.Errorf("%s corpus job step %d env %s = %q, want %q", nightlyWorkflow, step, k, got, v)
			}
		}
	}
}

// TestNightlyCorpusRunsStubDifferential requires the corpus job to set up
// the mrp its make test-corpus runs the stub differential (#654) under, and
// to upload, only when it failed, the harness's run logs and divergence
// fixtures under a name unique to the matrix entry.
func TestNightlyCorpusRunsStubDifferential(t *testing.T) {
	job := readWorkflow(t, nightlyWorkflow).get("jobs").get("corpus")
	steps := job.get("steps").items

	martian := slices.IndexFunc(steps, func(s *yamlNode) bool { return scalarOf(s.get("uses")) == "./.github/actions/setup-martian" })
	sweep := slices.IndexFunc(steps, func(s *yamlNode) bool { return strings.HasPrefix(scalarOf(s.get("run")), "make test-corpus ") })
	upload := slices.IndexFunc(steps, func(s *yamlNode) bool { return strings.HasPrefix(scalarOf(s.get("uses")), uploadArtifact) })

	if martian < 0 || sweep < martian || upload < sweep {
		t.Fatalf("%s corpus job: setup-martian at step %d, make test-corpus at %d, upload-artifact at %d; want them in that order",
			nightlyWorkflow, martian, sweep, upload)
	}

	step := steps[upload]
	if got := scalarOf(step.get("if")); got != "${{ failure() }}" {
		t.Errorf("%s corpus job upload runs if %q, want only on failure", nightlyWorkflow, got)
	}

	if got := scalarOf(step.get("with").get("path")); got != e2eArtifactsDefault+"/" {
		t.Errorf("%s corpus job uploads %q, want the harness's %s/", nightlyWorkflow, got, e2eArtifactsDefault)
	}

	if name := scalarOf(step.get("with").get("name")); !strings.Contains(name, "${{ strategy.job-index }}") {
		t.Errorf("%s corpus job artifact %q does not name its matrix entry, so the entries' uploads collide", nightlyWorkflow, name)
	}
}

// runCorpusSteps runs scripts in order under env with a fake git and make
// on PATH, and returns the calls they made.
func runCorpusSteps(t *testing.T, scripts, env []string) []string {
	t.Helper()

	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "calls.log")
	for _, tool := range []string{"git", "make"} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte(fakeTool), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, script := range scripts {
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = slices.Concat(os.Environ(), env, []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "FAKE_LOG=" + log})

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("corpus step: %v\n%s", err, out)
		}
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}

	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// scalarOf is n's scalar, or "" for an absent node.
func scalarOf(n *yamlNode) string {
	if n == nil {
		return ""
	}

	return n.scalar
}
