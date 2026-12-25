package shard

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestPlanPartitions checks each test runs on exactly one shard, whether or
// not it is weighed, whatever stale weights the file holds, and that every
// shard, building its own plan, agrees which.
func TestPlanPartitions(t *testing.T) {
	recorded, err := Recorded()
	if err != nil {
		t.Fatal(err)
	}

	stale := maps.Clone(recorded)
	stale["TestGone/deleted"] = 5000

	names := slices.Collect(maps.Keys(recorded))
	for i := range 200 {
		names = append(names, fmt.Sprintf("TestNew/case_%d", i))
	}

	for _, weights := range []map[string]int{nil, recorded, stale} {
		for total := 1; total <= 7; total++ {
			ran := map[string]int{}

			for index := range total {
				plan := NewPlan(weights, total)

				for _, name := range names {
					if plan.Of(name) == index {
						ran[name]++
					}
				}
			}

			for _, name := range names {
				if ran[name] != 1 {
					t.Errorf("%d weights, %d shards: %s runs on %d shards, want 1", len(weights), total, name, ran[name])
				}
			}
		}
	}
}

// TestPlanBalances checks the heaviest shard of the committed weights holds
// at most the mean and one test more, as any greedy assignment does, and
// that every weighed test has a weight of its own.
func TestPlanBalances(t *testing.T) {
	weights, err := Recorded()
	if err != nil {
		t.Fatal(err)
	}

	if len(weights) == 0 {
		t.Fatal("weights.json holds no weights")
	}

	const total = 4

	plan, loads, sum := NewPlan(weights, total), make([]int, total), 0
	for name, w := range weights {
		loads[plan.Of(name)] += w
		sum += w
	}

	if limit := sum/total + slices.Max(slices.Collect(maps.Values(weights))); slices.Max(loads) > limit {
		t.Errorf("shard loads %v, want at most %d", loads, limit)
	}

	if got := NewPlan(map[string]int{"a": 5, "b": 3, "c": 2}, 2); got.Of("a") == got.Of("b") || got.Of("b") != got.Of("c") {
		t.Errorf("weights 5, 3 and 2 on two shards: %v, want 5 alone", got.of)
	}
}

// TestWithout checks a plan of a run that skips tests weighs none of them nor
// their subtests, and leaves the given weights as they are.
func TestWithout(t *testing.T) {
	weights := map[string]int{"TestA": 1, "TestAB": 2, "TestB/TestA": 3, "TestA/x": 4}

	got := Without(weights, regexp.MustCompile(`^TestA$|^TestC`))
	if diff := cmp.Diff(map[string]int{"TestAB": 2, "TestB/TestA": 3}, got); diff != "" {
		t.Errorf("weights (-want +got):\n%s", diff)
	}

	if len(weights) != 4 {
		t.Errorf("Without changed the weights it was given to %v", weights)
	}
}

// TestMerge checks a run's weights replace all those of the tests it ran, a
// subtest gone since included, and keep those of the tests it left out.
func TestMerge(t *testing.T) {
	got := Merge(map[string]int{"TestA/x": 1, "TestA/gone": 2, "TestNightly/x": 3}, map[string]int{"TestA/x": 5, "TestNew": 6})

	if diff := cmp.Diff(map[string]int{"TestA/x": 5, "TestNew": 6, "TestNightly/x": 3}, got); diff != "" {
		t.Errorf("weights (-want +got):\n%s", diff)
	}
}

// ciLogs are the logs of a run of two shards: TestA and TestB/x run on one
// each, with their subtests, TestB/x beside others and TestA alone.
const ciLogs = `E2E shard 0	Run make	2026-01-01T00:00:00Z go test -tags e2e -count=1 -parallel 10 -v ./test/e2e/
E2E shard 0	Run make	2026-01-01T00:00:00Z     a_test.go:1: shard 0/2: TestB/x runs in another shard
E2E shard 0	Run make	2026-01-01T00:00:00Z --- PASS: TestA (1.50s)
E2E shard 0	Run make	2026-01-01T00:00:00Z     --- PASS: TestA/sub (0.50s)
E2E shard 0	Run make	2026-01-01T00:00:00Z --- PASS: TestB (0.00s)
E2E shard 0	Run make	2026-01-01T00:00:00Z     --- SKIP: TestB/x (0.00s)
E2E shard 1	Run make	2026-01-01T00:00:00Z     a_test.go:1: shard 1/2: TestA runs in another shard
E2E shard 1	Run make	2026-01-01T00:00:00Z === PAUSE TestB/x
E2E shard 1	Run make	2026-01-01T00:00:00Z --- PASS: TestB (9.00s)
E2E shard 1	Run make	2026-01-01T00:00:00Z     --- PASS: TestB/x (2.00s)
E2E shard 1	Run make	2026-01-01T00:00:00Z         --- PASS: TestB/x/leg (3.10s)
`

// TestRecord checks a weight is the test's and its subtests' seconds, times
// the parallel slots for a test nothing runs beside, and that logs that
// are no measure of a whole sharded run are refused.
func TestRecord(t *testing.T) {
	got, err := Record(strings.NewReader(ciLogs))
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff(map[string]int{"TestA": 20, "TestB/x": 6}, got); diff != "" {
		t.Errorf("weights (-want +got):\n%s", diff)
	}

	for _, tc := range []struct {
		name, log string
		want      error
	}{
		{"failed", ciLogs + "--- FAIL: TestB/x (2.00s)\n", errFailedRun},
		{"skipped by both", ciLogs + SkipMessage(0, 2, "TestA") + "\n", errNotOnce},
		{"nested", ciLogs + SkipMessage(0, 2, "TestB/x/leg") + "\n", errNested},
		{"unsharded", "--- PASS: TestA (1.50s)\n", errNoShards},
	} {
		if _, err := Record(strings.NewReader(tc.log)); !errors.Is(err, tc.want) {
			t.Errorf("%s: error %v, want %v", tc.name, err, tc.want)
		}
	}
}
