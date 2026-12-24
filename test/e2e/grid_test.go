//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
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
	for name, body := range map[string]string{"sbatch": fakeSubmit, "qsub": fakeSubmit, "squeue": "#!/bin/bash\n", "qstat": "#!/bin/bash\n"} {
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

// TestGridRetriesALostJob: a job that begins and leaves no exit code, as on
// a node that dies, is submitted again, as mrp retries one its queue no
// longer knows (jobmanagers/retry.json, "has not been queued or running").
func TestGridRetriesALostJob(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	proj := transpile(t, "diamond_min")

	got := []string{}
	for _, row := range runGrid(t, proj, "slurm", "", "N0_GEN") {
		got = append(got, row[0]+" "+row[1])
	}

	want := []string{"PLAN COMPLETED", "N0_GEN (D.GEN) FAILED", "N0_GEN (D.GEN) COMPLETED", "N1_ADD (D.ADD) COMPLETED", "OUTS COMPLETED"}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("attempts (-want +got):\n%s", d)
	}
}
