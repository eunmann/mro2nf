//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// fakeSubmit stands in for a scheduler's sbatch or qsub: it runs the job
// before it reports the job's id, so the queue is empty whenever Nextflow
// asks for it. The first job whose name holds $GRID_LOSE begins and
// vanishes, as on a node that dies: it leaves no exit code.
const fakeSubmit = `#!/bin/bash
job="${!#}"
if [ -n "$GRID_LOSE" ] && [ ! -e "$GRID_LOST" ] && grep -q -- "nf-$GRID_LOSE" "$job"; then
    touch "$GRID_LOST" .command.begin
else
    bash "$job" > /dev/null 2>&1 < /dev/null
fi
echo $$
`

// fakeBsub is fakeSubmit's stand-in for LSF's bsub, which reads the job from
// its standard input.
const fakeBsub = `#!/bin/bash
cat > .bsub.job
bash .bsub.job > /dev/null 2>&1 < /dev/null
echo "Job <$$> is submitted to default queue <normal>."
`

// gridConfig polls the fake scheduler often, and gives up on a job with no
// exit code soon.
const gridConfig = `executor.pollInterval = '200 ms'
executor.queueStatInterval = '1 sec'
executor.exitReadTimeout = '1 sec'
`

// runGrid runs proj under a grid profile against the fake scheduler, with
// config beside gridConfig, and returns the name, status and work dir of
// each job. The first job whose name starts with lose, if any, vanishes.
func runGrid(t *testing.T, proj, profile, config, lose string) [][]string {
	t.Helper()
	shardSkip(t)

	bin := t.TempDir()
	for name, body := range map[string]string{"sbatch": fakeSubmit, "qsub": fakeSubmit, "bsub": fakeBsub, "squeue": "#!/bin/bash\n", "qstat": "#!/bin/bash\n", "bjobs": "#!/bin/bash\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	overlay := writeOverlay(t, proj, gridConfig+config)
	trace := filepath.Join(proj, "grid-trace.txt")

	cmd := exec.Command("nextflow", "run", "main.nf", "-profile", profile, "-c", overlay, "-with-trace", trace)
	cmd.Dir = proj
	cmd.Env = append(driverEnv(""),
		"PATH="+strings.Join([]string{bin, root, os.Getenv("PATH")}, string(os.PathListSeparator)),
		"GRID_LOSE="+lose, "GRID_LOST="+filepath.Join(bin, "lost"),
		driverAOT.launchJVMArgs())

	keepRunLogsOnFailure(t, proj)

	out, err := cmd.CombinedOutput()
	if err := nextflowRunError(err, out); err != nil {
		t.Fatal(err)
	}

	return readTraceColumns(t, trace, "name", "status", "workdir")
}

// directives are the scheduler directives, the lines token starts, that
// start with one of prefixes in the job submitted from workdir.
func directives(t *testing.T, workdir, token string, prefixes ...string) []string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(workdir, ".command.run"))
	if err != nil {
		t.Fatal(err)
	}

	got := []string{}

	for l := range strings.Lines(string(raw)) {
		d, ok := strings.CutPrefix(strings.TrimSpace(l), token+" ")
		if ok && slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(d, p) }) {
			got = append(got, strings.TrimSpace(d))
		}
	}

	return got
}

// TestGridSubmitsWhatTheConfigAsks: every job a grid profile submits
// carries the scheduler options of a -c config's process.clusterOptions,
// whatever its form, with those params.job_resources maps its special value
// to after them, and the threads and memory of its request as that
// scheduler takes them. PLAN and OUTS have no special value.
func TestGridSubmitsWhatTheConfigAsks(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	const special = "params.job_resources = [highmem: '--partition=highmem']\n"

	for name, tc := range map[string]struct {
		profile, config, token string
		prefixes               []string
		// plain, stage and chunk are the directives of PLAN and OUTS, of the
		// split and join, and of a chunk, whose split asks for less.
		plain, stage, chunk []string
	}{
		"slurm": {
			"slurm", special + "process.clusterOptions = '--account=lab'\n", "#SBATCH",
			[]string{"--account", "--partition", "-c", "--mem"},
			[]string{"--account=lab"},
			[]string{"-c 2", "--mem 2048M", "--account=lab --partition=highmem"},
			[]string{"--mem 1024M", "--account=lab --partition=highmem"},
		},
		"slurm closure": {
			"slurm", special + `process.clusterOptions = { "--comment=${task.process}-${task.cpus}" }` + "\n", "#SBATCH",
			[]string{"--comment", "--partition"},
			[]string{"--comment=PROCESS-1"},
			[]string{"--comment=PROCESS-2 --partition=highmem"},
			[]string{"--comment=PROCESS-1 --partition=highmem"},
		},
		"sge": {
			"sge", special + "process.penv = 'threads'\nprocess.clusterOptions = ['-P lab', '-R y']\n", "#$",
			[]string{"-pe", "-l", "-P", "-R", "--partition"},
			[]string{"-pe threads 1", "-P lab", "-R y"},
			// mrp's sge, pbspro and torque job managers request vmem_gb as the
			// memory (mem_is_vmem), 3 GB more where the stage sets none.
			[]string{"-pe threads 2", "-l h_rss=5120M,mem_free=5120M", "-P lab", "-R y", "--partition=highmem"},
			[]string{"-pe threads 1", "-l h_rss=4096M,mem_free=4096M", "-P lab", "-R y", "--partition=highmem"},
		},
		"pbspro": {
			// The -c equivalent docs/usage.md gives of mrp's --mempercore.
			"pbspro", `process {
    withName: 'STAGE.*' {
        cpus = { Math.max(meta.cpus, Math.ceil(meta.mem_gb / 0.5) as int) }
    }
}
`, "#PBS",
			[]string{"-l"},
			[]string{},
			[]string{"-l select=1:ncpus=4:mem=5120mb"},
			[]string{"-l select=1:ncpus=2:mem=4096mb"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			proj := transpile(t, "special_resource")
			rows := runGrid(t, proj, tc.profile, tc.config, "")

			if len(rows) != 7 {
				t.Errorf("the run submitted %d jobs, want 7: PLAN, a split, 3 chunks, a join and OUTS", len(rows))
			}

			for _, row := range rows {
				process, _, _ := strings.Cut(row[0], " ")

				if row[1] != "COMPLETED" {
					t.Errorf("%s %s", row[0], row[1])
				}

				kind := tc.stage
				if process == "PLAN" || process == "OUTS" {
					kind = tc.plain
				} else if strings.HasSuffix(process, "_MAIN") {
					kind = tc.chunk
				}

				want := make([]string, len(kind))
				for i, w := range kind {
					want[i] = strings.ReplaceAll(w, "PROCESS", process)
				}

				if d := cmp.Diff(want, directives(t, row[2], tc.token, tc.prefixes...)); d != "" {
					t.Errorf("%s directives (-want +got):\n%s", row[0], d)
				}
			}
		})
	}
}

// TestGridRoundsMemoryAsMrp: a fraction of a GB reaches the scheduler as the
// template of mrp's jobmode for it writes it: whole GB rounded up
// (__MRO_MEM_GB__), or on LSF whole MB (__MRO_MEM_MB__), of vmem_gb where
// the job manager sets mem_is_vmem and it is the larger
// (core/jobmanager_remote.go:197, :237). The job itself still sees mem_gb
// as requested.
func TestGridRoundsMemoryAsMrp(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	for profile, tc := range map[string]struct{ token, prefix, stage, chunk string }{
		"slurm":  {"#SBATCH", "--mem", "--mem 3072M", "--mem 2048M"},
		"sge":    {"#$", "-l h_rss", "-l h_rss=6144M,mem_free=6144M", "-l h_rss=9216M,mem_free=9216M"},
		"pbs":    {"#PBS", "-l mem", "-l mem=6gb", "-l mem=9gb"},
		"pbspro": {"#PBS", "-l select", "-l select=1:ncpus=2:mem=6144mb", "-l select=1:ncpus=1:mem=9216mb"},
		"lsf":    {"#BSUB", `-R "select[mem`, `-R "select[mem>=2356MB] rusage[mem=2356MB]"`, `-R "select[mem>=1229MB] rusage[mem=1229MB]"`},
	} {
		t.Run(profile, func(t *testing.T) {
			t.Parallel()

			proj := transpile(t, "special_resource")
			over := writeTestFile(t, filepath.Join(proj, "overrides.json"),
				`{"SUM_SQUARE_PIPELINE.SUM_SQUARES": {"split.mem_gb": 2.3, "chunk.mem_gb": 1.2, "chunk.vmem_gb": 8.5, "join.mem_gb": 2.3}}`)

			for _, row := range runGrid(t, proj, profile, "params.mro2nf_overrides = '"+over+"'\n", "") {
				process, _, _ := strings.Cut(row[0], " ")
				if process == "PLAN" || process == "OUTS" {
					continue
				}

				want, info := tc.stage, `"memGB":2.3,`
				if strings.HasSuffix(process, "_MAIN") {
					want, info = tc.chunk, `"memGB":1.2,`
				}

				if d := cmp.Diff([]string{want}, directives(t, row[2], tc.token, tc.prefix)); d != "" {
					t.Errorf("%s memory (-want +got):\n%s", row[0], d)
				}

				infos, err := filepath.Glob(filepath.Join(row[2], "*", "_jobinfo"))
				if err != nil || len(infos) != 1 {
					t.Fatalf("%s holds _jobinfo files %v (%v), want one", row[2], infos, err)
				}

				raw, err := os.ReadFile(infos[0])
				if err != nil {
					t.Fatal(err)
				}

				if got := strings.Join(strings.Fields(string(raw)), ""); !strings.Contains(got, info) {
					t.Errorf("%s: _jobinfo lacks %s:\n%s", row[0], info, got)
				}
			}
		})
	}
}

// TestGridRetriesALostJob: a job that begins and leaves no exit code, as on
// a node that dies, is submitted again, as mrp retries one its queue no
// longer knows (jobmanagers/retry.json, "has not been queued or running").
func TestGridRetriesALostJob(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	proj := transpile(t, "diamond_min")

	rows := runGrid(t, proj, "slurm", "", "GEN_MAIN")
	got := make([]string, len(rows))

	for i, row := range rows {
		got[i] = row[0] + " " + row[1]
	}

	want := []string{"PLAN COMPLETED", "GEN_MAIN (fork0) FAILED", "GEN_MAIN (fork0) COMPLETED", "ADD_MAIN (fork0) COMPLETED", "OUTS COMPLETED"}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("attempts (-want +got):\n%s", d)
	}
}
