//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// reportLane is the subset of a bench_metrics.py line the report gates read.
type reportLane struct {
	Name          string `json:"name"`
	Tasks         int    `json:"tasks"`
	PlumbingTasks int    `json:"plumbing_tasks"`
	StageTasks    int    `json:"stage_tasks"`
	MrpJobs       int    `json:"mrp_jobs"`
	Processes     int    `json:"processes"`
	Refs          int    `json:"refs"`
	Multiplier    int    `json:"multiplier"`
	WcharBytes    int    `json:"wchar_bytes"`
	// Gathers are the stage calls that read one input per unit of width.
	Gathers []string `json:"gathers,omitempty"`
	// ValueGathers are those whose inputs per unit of width are values.
	ValueGathers []string `json:"value_gathers,omitempty"`
	// StagedMax and CarriedMax are the most bytes one task of each stage
	// process staged, and carried as value records.
	StagedMax  map[string]int `json:"stage_staged_bytes_max,omitempty"`
	CarriedMax map[string]int `json:"stage_carried_bytes_max,omitempty"`
	Producers  int            `json:"producers"`
	Staged     int            `json:"staged_bytes"`
	Restaged   int            `json:"restaged_bytes"`
	ProbeRefs  int            `json:"plumbing_probe_refs,omitempty"`
	Outputs    int            `json:"output_bytes"`
	Jobs       int            `json:"job_bytes"`
}

// outputsPair is widthPair(2, 2) with its stage tasks declaring o4 and o8
// output bytes over the j4 and j8 bytes their jobs wrote.
func outputsPair(o4, j4, o8, j8 int) []reportLane {
	lanes := widthPair(2, 2)
	lanes[0].Outputs, lanes[0].Jobs = o4, j4
	lanes[1].Outputs, lanes[1].Jobs = o8, j8

	return lanes
}

// restagedPair is widthPair(2, 2) with producers p4 and p8 restaging r4 and
// r8 bytes.
func restagedPair(p4, r4, p8, r8 int) []reportLane {
	lanes := widthPair(2, 2)
	lanes[0].Producers, lanes[0].Restaged = p4, r4
	lanes[1].Producers, lanes[1].Restaged = p8, r8

	return lanes
}

// stagingPair is widthPair(2, 2) whose USE tasks stage s4 and s8 bytes at
// most, beside a BIG that stages more than either, with gathers as its
// lanes' gathers.
func stagingPair(s4, s8 int, gathers ...string) []reportLane {
	lanes := widthPair(2, 2)
	for i, s := range []int{s4, s8} {
		lanes[i].Gathers = gathers
		lanes[i].StagedMax = map[string]int{"BIG_MAIN": 1 << 20, "USE_MAIN": s}
		lanes[i].CarriedMax = map[string]int{"BIG_MAIN": 0, "USE_MAIN": 0}
	}

	return lanes
}

// carryingPair is stagingPair(s4, s8) whose USE tasks carry c4 and c8 bytes
// of value records at most, USE the lanes' value gather.
func carryingPair(s4, s8, c4, c8 int) []reportLane {
	lanes := stagingPair(s4, s8)
	for i, c := range []int{c4, c8} {
		lanes[i].ValueGathers = []string{"USE"}
		lanes[i].CarriedMax["USE_MAIN"] = c
	}

	return lanes
}

// editWide is lanes with edit applied to the wide one.
func editWide(lanes []reportLane, edit func(*reportLane)) []reportLane {
	edit(&lanes[1])

	return lanes
}

// widthPair is one fixture's lanes at widths 4 and 8, with the given plumbing
// counts; stage tasks equal mrp jobs, each lane staged its inputs, the same
// into each task, and its stage tasks declare as outputs the bytes their jobs
// wrote.
func widthPair(p4, p8 int) []reportLane {
	lane := func(width, plumbing int) reportLane {
		return reportLane{
			Name: fmt.Sprintf("x_w%d", width), Tasks: width + plumbing, PlumbingTasks: plumbing,
			StageTasks: width, MrpJobs: width, Producers: 1,
			Staged: width * 100, Outputs: width * 100, Jobs: width * 100,
			StagedMax: map[string]int{"USE_MAIN": 100}, CarriedMax: map[string]int{"USE_MAIN": 0},
		}
	}

	return []reportLane{lane(4, p4), lane(8, p8)}
}

// TestBenchReportGates drives bench_report.py on synthetic metrics: each
// gate fails on a run that breaks it, gating and, but for the baseline
// gate, under BENCH_UPDATE=1.
func TestBenchReportGates(t *testing.T) {
	requireTools(t, "python3")

	offMrp := widthPair(2, 2)
	offMrp[1].StageTasks = 9

	unstaged := widthPair(2, 2)
	unstaged[1].Staged = 0

	unmeasured := widthPair(2, 2)
	unmeasured[0].StagedMax, unmeasured[1].StagedMax = nil, nil

	published := widthPair(2, 2)
	published[1].ProbeRefs = 1

	cases := []struct {
		name     string
		cur      []reportLane
		base     []reportLane // cur when nil
		wantFail string       // "" = the report must pass
	}{
		{"flat passes", widthPair(2, 2), nil, ""},
		{"scaling plumbing fails", widthPair(2, 3), nil, "must be identical"},
		{"plumbing over baseline fails", widthPair(3, 3), widthPair(2, 2), "REGRESSION[x_w8]: plumbing_tasks"},
		{"stage tasks off mrp fails", offMrp, nil, "MRP-JOBS[x_w8]"},
		{"flat staging passes", stagingPair(65600, 65610), nil, ""},
		{"staging grown under another process's peak fails", stagingPair(4*1000, 8*1000), nil, "STAGING[x]: stage_staged_bytes_max of USE_MAIN grows"},
		{"carried values grown with width fails", editWide(stagingPair(100, 100), func(l *reportLane) { l.CarriedMax["USE_MAIN"] = 900 }), nil, "STAGING[x]: stage_carried_bytes_max of USE_MAIN grows"},
		{"process at one width fails", editWide(stagingPair(100, 100), func(l *reportLane) { delete(l.StagedMax, "USE_MAIN") }), nil, "measured at one width only"},
		{"no process measured fails", unmeasured, nil, "no stage process was measured"},
		{"gather grown with width passes", stagingPair(4*1000, 8*1000, "USE"), nil, ""},
		{"gather grown faster than width fails", stagingPair(4*1000, 16*1000, "USE"), nil, "STAGING[x]: stage_staged_bytes_max of USE_MAIN grows"},
		{"gather now flat fails", stagingPair(4*1000, 4*1000, "USE"), nil, "drop it from the lane's gathers"},
		{"gather naming no process fails", stagingPair(100, 100, "GONE"), nil, "no stage process gathers as GONE"},
		{"value gather carrying more with width passes", carryingPair(100, 100, 4*100, 8*100), nil, ""},
		{"value gather carrying more faster than width fails", carryingPair(100, 100, 4*100, 16*100), nil, "STAGING[x]: stage_carried_bytes_max of USE_MAIN grows"},
		{"value gather staging more with width fails", carryingPair(4*1000, 8*1000, 4*100, 8*100), nil, "STAGING[x]: stage_staged_bytes_max of USE_MAIN grows"},
		{"nothing staged fails", unstaged, nil, "STAGED[x_w8]: no task staged anything"},
		{"plumbing moving the probe fails", published, nil, "PUBLISH[x_w8]"},
		{"restaged per producer flat passes", restagedPair(4, 4*100, 8, 8*100), nil, ""},
		{"no restaged bytes passes", restagedPair(1, 0, 1, 0), nil, ""},
		{"broadcast copied per fork fails", restagedPair(1, 4*65600, 1, 8*65600), nil, "RESTAGED[x]"},
		{"restaged where none were fails", restagedPair(1, 0, 1, 100), nil, "RESTAGED[x]"},
		{"outputs per job byte flat passes", outputsPair(4*1010, 4*1000, 8*1012, 8*1000), nil, ""},
		{"outputs per job byte falling passes", outputsPair(4*1000+500, 4*1000, 8*1000+500, 8*1000), nil, ""},
		{"output written once more per fork fails", outputsPair(4*1000, 4*1000, 8*2000, 8*1000), nil, "OUTPUTS[x]"},
		{"no output bytes fails", outputsPair(400, 400, 0, 800), nil, "OUTPUTS[x]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := tc.base
			if base == nil {
				base = tc.cur
			}

			checkReport(t, tc.cur, base, tc.wantFail, false)

			if tc.base == nil {
				checkReport(t, tc.cur, base, tc.wantFail, true)
			}
		})
	}
}

// checkReport fails t unless the report on cur passes, or fails naming
// wantFail.
func checkReport(t *testing.T, cur, base []reportLane, wantFail string, update bool) {
	t.Helper()

	out, failed := runReportOn(t, cur, base, update)

	switch {
	case wantFail == "" && failed:
		t.Errorf("update %v: report failed, want pass:\n%s", update, out)
	case wantFail != "" && !failed:
		t.Errorf("update %v: report passed, want a failure naming %q:\n%s", update, wantFail, out)
	case wantFail != "" && !strings.Contains(out, wantFail):
		t.Errorf("update %v: report output does not name %q:\n%s", update, wantFail, out)
	}
}

// runReportOn writes cur as metrics and base as the baseline, runs
// bench_report.py, and returns its output and whether it exited non-zero. An
// update run that passes must have recorded cur's gated metrics.
func runReportOn(t *testing.T, cur, base []reportLane, update bool) (string, bool) {
	t.Helper()

	dir := t.TempDir()
	metrics, baseline := filepath.Join(dir, "metrics.jsonl"), filepath.Join(dir, "baseline.json")

	lines := make([]string, 0, len(cur))

	for _, l := range cur {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}

		lines = append(lines, string(b))
	}

	baseMap := map[string]reportLane{}
	for _, l := range base {
		baseMap[l.Name] = l
	}

	b, err := json.Marshal(baseMap)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(metrics, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if update {
		b = []byte("{}")
	}

	if err := os.WriteFile(baseline, b, 0o644); err != nil {
		t.Fatal(err)
	}

	env := "BENCH_UPDATE=0"
	if update {
		env = "BENCH_UPDATE=1"
	}

	cmd := exec.Command("python3", filepath.Join(root, "test", "e2e", "bench_report.py"), metrics, baseline)
	cmd.Env = append(os.Environ(), env)
	out, err := cmd.CombinedOutput()

	if update && err == nil {
		var got map[string]reportLane

		readJSON(t, baseline, &got)

		for _, l := range cur {
			if g := got[l.Name]; g.Refs != l.Refs || g.PlumbingTasks != l.PlumbingTasks || g.Tasks != l.Tasks {
				t.Errorf("recorded %s as %+v, want the gated metrics of %+v", l.Name, g, l)
			}
		}
	}

	return string(out), err != nil
}
