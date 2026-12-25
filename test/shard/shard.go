// Package shard assigns the e2e suite's tests to the CI shards that run
// them, by the weights recorded from an earlier CI run (weights.json).
package shard

import (
	"bufio"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed weights.json
var recorded []byte

// Recorded is the committed weights: per test that shards itself, by its
// full name, the seconds it held a slot of go test's -parallel.
func Recorded() (map[string]int, error) {
	var weights map[string]int
	if err := json.Unmarshal(recorded, &weights); err != nil {
		return nil, fmt.Errorf("parse shard weights: %w", err)
	}

	return weights, nil
}

// Without is weights less those of the tests skip, a go test -skip pattern
// of top-level tests, leaves out: a plan balances only what the run holds.
func Without(weights map[string]int, skip *regexp.Regexp) map[string]int {
	out := maps.Clone(weights)
	maps.DeleteFunc(out, func(name string, _ int) bool { return skip.MatchString(topLevel(name)) })

	return out
}

// Merge is weights with those of recorded, a later run's, in place of every
// weight of the top-level tests it ran.
func Merge(weights, recorded map[string]int) map[string]int {
	ran := make(map[string]bool, len(recorded))
	for name := range recorded {
		ran[topLevel(name)] = true
	}

	out := maps.Clone(weights)
	maps.DeleteFunc(out, func(name string, _ int) bool { return ran[topLevel(name)] })
	maps.Copy(out, recorded)

	return out
}

func topLevel(name string) string {
	top, _, _ := strings.Cut(name, "/")

	return top
}

// Plan is one assignment of tests to total shards. Every shard computes the
// same Plan and asks it for each test's shard by name alone, so each test,
// weighed or not, runs on exactly one.
type Plan struct {
	total int
	of    map[string]int
}

// NewPlan assigns each weighed test, heaviest first, to the shard with the
// least weight so far. A weight whose test is gone costs balance only.
func NewPlan(weights map[string]int, total int) Plan {
	names := slices.SortedFunc(maps.Keys(weights), func(a, b string) int {
		return cmp.Or(cmp.Compare(weights[b], weights[a]), cmp.Compare(a, b))
	})

	p := Plan{total: total, of: make(map[string]int, len(names))}
	loads := make([]int, total)

	for _, name := range names {
		least := slices.Index(loads, slices.Min(loads))
		p.of[name] = least
		loads[least] += weights[name]
	}

	return p
}

// Of is the shard that runs the test name: a stable hash's for a test with
// no weight.
func (p Plan) Of(name string) int {
	if i, ok := p.of[name]; ok {
		return i
	}

	h := fnv.New32a()
	_, _ = h.Write([]byte(name))

	return int(h.Sum32() % uint32(p.total))
}

// SkipMessage is what a shard logs for a test another shard runs. Record
// reads the sharded tests' names from it.
func SkipMessage(index, total int, name string) string {
	return fmt.Sprintf("shard %d/%d: %s runs in another shard", index, total, name)
}

var (
	skipLine     = regexp.MustCompile(`shard \d+/(\d+): (\S+) runs in another shard`)
	resultLine   = regexp.MustCompile(`--- (PASS|FAIL): (\S+) \(([0-9.]+)s\)`)
	pauseLine    = regexp.MustCompile(`=== PAUSE\s+(\S+)`)
	parallelFlag = regexp.MustCompile(`go test .*-parallel (\d+)`)
)

// ciLog is what Record reads from the shards' logs.
type ciLog struct {
	total    int                // shards
	slots    int                // go test's -parallel
	skips    map[string]int     // shards that skipped each sharded test
	seconds  map[string]float64 // each test's own time, in the shards that ran it
	parallel map[string]bool    // tests that called t.Parallel
}

var (
	errFailedRun = errors.New("the run has a failed test, so its times are no measure")
	errNotOnce   = errors.New("not run by exactly one shard")
	errNested    = errors.New("nested under another sharded test, whose shard would run it too")
	errNoShards  = errors.New("the log holds no sharded go test -v -parallel run")
)

// Record reads weights from the -v logs of every shard of one CI run, in
// any order. It requires each sharded test to have run on exactly one shard.
func Record(logs io.Reader) (map[string]int, error) {
	l, err := readLog(logs)
	if err != nil {
		return nil, err
	}

	weights := make(map[string]int, len(l.skips))
	seconds := make(map[string]float64, len(l.skips))

	for name, s := range l.seconds {
		// A test's own time leaves out its parallel subtests', which run on
		// its shard.
		if test := l.sharded(name); test != "" {
			seconds[test] += s
		}
	}

	for name, skips := range l.skips {
		if skips != l.total-1 {
			return nil, fmt.Errorf("%w: %d of %d shards skipped %s", errNotOnce, skips, l.total, name)
		}

		if i := strings.LastIndex(name, "/"); i >= 0 && l.sharded(name[:i]) != "" {
			return nil, fmt.Errorf("%w: %s", errNested, name)
		}

		s := seconds[name]
		if !l.runsParallel(name) {
			s *= float64(l.slots) // nothing runs beside it
		}

		weights[name] = int(math.Ceil(s))
	}

	return weights, nil
}

// maxLine bounds a log line, which may hold a tool's whole output.
const maxLine = 1 << 24

func readLog(logs io.Reader) (*ciLog, error) {
	l := &ciLog{skips: map[string]int{}, seconds: map[string]float64{}, parallel: map[string]bool{}}

	lines := bufio.NewScanner(logs)
	lines.Buffer(nil, maxLine)

	for lines.Scan() {
		if err := l.add(lines.Text()); err != nil {
			return nil, err
		}
	}

	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read logs: %w", err)
	}

	if len(l.skips) == 0 || l.slots == 0 {
		return nil, errNoShards
	}

	return l, nil
}

func (l *ciLog) add(line string) error {
	var err error

	if m := skipLine.FindStringSubmatch(line); m != nil {
		l.skips[m[2]]++
		l.total, err = strconv.Atoi(m[1])
	} else if m := pauseLine.FindStringSubmatch(line); m != nil {
		l.parallel[m[1]] = true
	} else if m := parallelFlag.FindStringSubmatch(line); m != nil {
		l.slots, err = strconv.Atoi(m[1])
	} else if m := resultLine.FindStringSubmatch(line); m != nil {
		if m[1] == "FAIL" {
			return fmt.Errorf("%w: %s", errFailedRun, m[2])
		}

		var s float64

		s, err = strconv.ParseFloat(m[3], 64)
		l.seconds[m[2]] += s
	}

	if err != nil {
		return fmt.Errorf("parse %q: %w", line, err)
	}

	return nil
}

// sharded is the sharded test name is or is nested under, or "".
func (l *ciLog) sharded(name string) string {
	for test := range ancestry(name) {
		if l.skips[test] > 0 {
			return test
		}
	}

	return ""
}

func (l *ciLog) runsParallel(name string) bool {
	for test := range ancestry(name) {
		if l.parallel[test] {
			return true
		}
	}

	return false
}

// ancestry yields the test name and every test it is nested under, inmost
// first.
func ancestry(name string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for yield(name) {
			i := strings.LastIndex(name, "/")
			if i < 0 {
				return
			}

			name = name[:i]
		}
	}
}
