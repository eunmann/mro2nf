//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// editsMRO is a pipeline of each kind of stage call: M1 and N1, plain, EACH,
// a map call, and SUB's MID and SQ, which splits, and
// OFF, which is disabled, in a sub-pipeline. The
// comments mark where resumeEdits adds calls.
const editsMRO = `stage ADD(
    in  int  x,
    out int  y,
    src py   "stages/add",
)

stage SQUARES(
    in  int  x,
    out int  y,
    src py   "stages/squares",
) split (
    in  int  part,
    out int  z,
)

pipeline INNER(
    in  int  x,
    in  bool off,
    out int  y,
)
{
    # first in INNER
    call ADD as MID(
        x = self.x,
    )

    call SQUARES as SQ(
        x = MID.y,
    )

    call ADD as OFF(
        x = self.x,
    ) using (
        disabled = self.off,
    )

    return (
        y = SQ.y,
    )
}

pipeline EDITS(
    in  int   x,
    in  int[] xs,
    in  bool  off,
    out int   y,
    out int[] ys,
)
{
    # first
    call ADD as M1(
        x = self.x,
    )

    call INNER as SUB(
        x   = M1.y,
        off = self.off,
    )

    map call ADD as EACH(
        x = split self.xs,
    )

    call ADD as N1(
        x = SUB.y,
    )

    # last
    return (
        y  = N1.y,
        ys = EACH.y,
    )
}

call EDITS(
    x   = 1,
    xs  = [10, 20],
    off = true,
)
`

const editsSquares = `def split(args):
    return {'chunks': [{'part': i} for i in range(2)]}

def main(args, outs):
    outs.z = args.x * args.x + args.part

def join(args, outs, chunk_defs, chunk_outs):
    outs.y = sum(c.z for c in chunk_outs)
`

// addCall is a call of ADD that nothing reads.
func addCall(as, mods string) string {
	return "    call ADD as " + as + "(\n        x = 7,\n    )" + mods + "\n\n"
}

// disabledCalls are n calls of ADD that run no task, whose names sort
// before and after every other.
func disabledCalls(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(addCall(fmt.Sprintf("%c%d", "AZ"[i%2], i), " using (\n        disabled = self.off,\n    )"))
	}

	return b.String()
}

// resumeEdit is an edit of the pipeline, old text to new, that no task the
// project ran is affected by, and the jobs mrp would run of the calls it
// adds.
type resumeEdit struct {
	name     string
	old, new string
	ran      []string
}

// resumeEdits are the edits, each of the pipeline the ones before it left.
func resumeEdits() []resumeEdit {
	const eachCall, lastCall = "    map call ADD as EACH(\n        x = split self.xs,\n    )\n\n", "    call ADD as N1(\n        x = SUB.y,\n    )\n\n"

	first := addCall("AAA", "")

	return []resumeEdit{
		{"add_first", "    # first\n", "    # first\n" + first, []string{"AAA.fork0.chnk0"}},
		{"add_last", "    # last\n", addCall("ZZZ", "") + "    # last\n", []string{"ZZZ.fork0.chnk0"}},
		{"reorder", eachCall + lastCall, lastCall + eachCall, nil},
		{"remove", first, "", nil},
		{"add_in_sub_pipeline", "    # first in INNER\n", "    # first in INNER\n" + addCall("ABC", ""), []string{"SUB.ABC.fork0.chnk0"}},
		{"add_sub_pipeline", "    # first\n", "    # first\n    call INNER as ANOTHER(\n        x   = 3,\n        off = self.off,\n    )\n\n", []string{
			"ANOTHER.ABC.fork0.chnk0", "ANOTHER.MID.fork0.chnk0",
			"ANOTHER.SQ.fork0", "ANOTHER.SQ.fork0", "ANOTHER.SQ.fork0.chnk0", "ANOTHER.SQ.fork0.chnk1", // split, join and chunks
		}},
		{"grow_past_one_workflow", "    # first\n", "    # first\n" + disabledCalls(120), nil},
		{"grow_sub_pipeline_past_one_workflow", "    # first in INNER\n", "    # first in INNER\n" + disabledCalls(120), nil},
	}
}

// TestResumeKeepsWhatAnEditLeaves: after a call that no other reads is
// added, before or after every other by name or place, to the pipeline or to
// one it calls, or removed, or calls are reordered, or the pipeline grows
// past one workflow, a -resume of the re-transpiled project runs the stage
// jobs of the calls added and no other, and publishes the same outputs.
// PLAN and OUTS stage the .mro files, so each edit re-runs them. A process
// named by its node's place re-ran every node after the added one, and on
// Nextflow 26.04 an eval output, numbered by the modules loaded before it,
// every node of the sub-pipelines after an added one.
func TestResumeKeepsWhatAnEditLeaves(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	fixture := editsFixture(t)

	proj := transpileDir(t, fixture)
	if err := runNextflow(t, proj); err != nil {
		t.Fatalf("first run: %v", err)
	}

	outs := publishedOutputs(t, proj)

	for _, e := range resumeEdits() {
		editMRO(t, filepath.Join(fixture, "pipeline.mro"), e.old, e.new)

		if err := transpileInto(repoTools(), fixture, "pipeline.mro", proj); err != nil {
			t.Fatalf("%s: re-transpile: %v", e.name, err)
		}

		if err := runNextflow(t, proj, "-resume", "-with-trace", e.name+".txt"); err != nil {
			t.Fatalf("%s: -resume: %v", e.name, err)
		}

		ran, cached := stageJobs(t, filepath.Join(proj, e.name+".txt"))
		if d := cmp.Diff(e.ran, ran); d != "" {
			t.Errorf("%s: stage jobs run (-want +got), %d cached:\n%s", e.name, cached, d)
		}

		if d := cmp.Diff(outs, publishedOutputs(t, proj)); d != "" {
			t.Errorf("%s: published outputs (-first run +resumed):\n%s", e.name, d)
		}
	}

	for module, call := range map[string]string{"main.nf": "SUB(", "subworkflows/SUB/main.nf": "SQ_SPLIT("} {
		raw, err := os.ReadFile(filepath.Join(proj, module))
		if err != nil || !strings.Contains(string(raw), "    wiring0(") || !strings.Contains(string(raw), "\n    "+call) {
			t.Errorf("%s does not hold %s and its wiring apart (%v): grow the pipeline", module, call, err)
		}
	}
}

// editsFixture writes editsMRO and its stage code into a temp dir.
func editsFixture(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "pipeline.mro"), editsMRO)
	writeTestFile(t, filepath.Join(dir, "stages", "add", "__init__.py"), "def main(args, outs):\n    outs.y = args.x + 1\n")
	writeTestFile(t, filepath.Join(dir, "stages", "squares", "__init__.py"), editsSquares)

	return dir
}

// TestSelectorsNameStageCalls runs the selectors docs/usage.md gives: one
// of a call's name sizes it in the pipeline that holds it, one of its path
// outranks that, and one of the stage module's processes, whatever its
// place in the config, yields to both. The names are the tasks' in the
// trace.
func TestSelectorsNameStageCalls(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	proj := transpileDir(t, editsFixture(t))
	writeTestFile(t, filepath.Join(proj, "sel.config"), `process {
    withName: 'SUB:SQ_JOIN' { memory = '3 GB' }
    withName: 'SQ_(SPLIT|MAIN|JOIN)' { memory = '2 GB' }
    withName: 'SUB:.*' { cpus = 2 }
    withName: 'STAGE.*' { memory = '1200 MB' }
}
trace.fields = 'hash,name,status,exit,cpus,memory'
`)

	if err := runNextflow(t, proj, "-c", "sel.config", "-with-trace", "sel.txt"); err != nil {
		t.Fatalf("nextflow run: %v", err)
	}

	got := map[string]string{}
	for _, row := range readTraceColumns(t, filepath.Join(proj, "sel.txt"), "name", "cpus", "memory") {
		got[row[0]] = row[1] + " " + row[2]
	}

	want := map[string]string{
		"PLAN": "1 -", "OUTS": "1 -",
		"M1_MAIN (fork0)": "1 1.2 GB", "N1_MAIN (fork0)": "1 1.2 GB",
		"EACH_MAIN (fork0)": "1 1.2 GB", "EACH_MAIN (fork1)": "1 1.2 GB",
		"SUB:MID_MAIN (fork0)": "2 1.2 GB", "SUB:SQ_SPLIT (fork0)": "2 2 GB", "SUB:SQ_JOIN (fork0)": "2 3 GB",
		"SUB:SQ_MAIN (fork0 chnk0)": "2 2 GB", "SUB:SQ_MAIN (fork0 chnk1)": "2 2 GB",
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("each task's cpus and memory (-want +got):\n%s", d)
	}
}

// oddNames are names of pipeline calls that Nextflow, Groovy or the
// generated code uses too, or that scopeName's underscore could make equal.
var oddNames = []string{
	"READ", "JOIN", "PLAN", "OUTS", "HELD", "ROWS", "STAGE", "SPLIT", "MID_MAIN", "W0", "wiring0", "nodes", "node_runs", "entry", "shq", "A", "A_",
	"new", "params", "workflow", "channel", "Channel", "String", "URL", "UUID", "_UNDER", "_lower",
}

// TestOddNamesCompile: a project whose pipeline calls have oddNames
// compiles and wires every call.
func TestOddNamesCompile(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java")

	fixture := editsFixture(t)

	var calls strings.Builder
	for _, name := range oddNames {
		calls.WriteString("    call INNER as " + name + "(\n        x   = self.x,\n        off = self.off,\n    )\n\n")
	}

	editMRO(t, filepath.Join(fixture, "pipeline.mro"), "    # first\n", calls.String())

	if err := execNextflow(t, transpileDir(t, fixture), []string{"-preview"}); err != nil {
		t.Errorf("nextflow run -preview: %v", err)
	}
}

// jobName matches a job name of _jobinfo, ID.<psid>.<pipeline>.<job>.
var jobName = regexp.MustCompile(`^ID\.[^.]+\.[^.]+\.(.+)$`)

// stageJobs are the Martian jobs of the stage tasks the trace has run, as
// their _jobinfo names them below the pipeline, sorted, and the count of
// those cached. It reads no process name, so it tells a renamed one.
func stageJobs(t *testing.T, trace string) ([]string, int) {
	t.Helper()

	var ran []string

	cached := 0

	for _, row := range readTraceColumns(t, trace, "name", "status", "workdir") {
		if row[0] == "PLAN" || row[0] == "OUTS" {
			continue
		}

		infos, err := filepath.Glob(filepath.Join(row[2], "*", "_jobinfo"))
		if err != nil || len(infos) != 1 {
			t.Fatalf("task %s: %d _jobinfo in %s (%v), want one", row[0], len(infos), row[2], err)
		}

		raw, err := os.ReadFile(infos[0])
		if err != nil {
			t.Fatal(err)
		}

		var info struct {
			Name string `json:"name"`
		}

		if err := json.Unmarshal(raw, &info); err != nil {
			t.Fatal(err)
		}

		m := jobName.FindStringSubmatch(info.Name)
		if m == nil {
			t.Fatalf("task %s: job name %q", row[0], info.Name)
		}

		if row[1] == "CACHED" {
			cached++
		} else {
			ran = append(ran, m[1])
		}
	}

	slices.Sort(ran)

	return ran, cached
}
