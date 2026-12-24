//go:build e2e

package e2e

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// comparisons counts the cases of a differential that skips those mrp, or a
// documented refusal of mro2nf's, leaves no test, so that a broken oracle,
// which skips them all, does not pass.
type comparisons struct{ started, compared atomic.Int64 }

// run runs compare, which skips or fails t at once when the case is no test
// or cannot run, and counts the case as compared when it returns.
func (c *comparisons) run(compare func()) {
	c.started.Add(1)
	compare()
	c.compared.Add(1)
}

// check fails tb when fewer than half of the started cases were compared (a
// nightly skips under one in twenty), or when none started, as only a shard
// may.
func (c *comparisons) check(tb testing.TB) {
	tb.Helper()

	started, compared := c.started.Load(), c.compared.Load()
	if started == 0 && os.Getenv("E2E_SHARD_TOTAL") == "" || 2*compared < started {
		tb.Fatalf("compared only %d of %d started cases with mrp", compared, started)
	}
}

// TestComparisonsCheck pins the floor on a differential's comparisons.
func TestComparisonsCheck(t *testing.T) {
	for _, tc := range []struct {
		name, shards      string
		started, compared int64
		fail              bool
	}{
		{name: "all", started: 4, compared: 4},
		{name: "half", started: 4, compared: 2},
		{name: "under_half", started: 4, compared: 1, fail: true},
		{name: "none_compared", started: 1, fail: true},
		{name: "none_started", fail: true},
		{name: "none_started_on_a_shard", shards: "4"},
		{name: "none_compared_on_a_shard", shards: "4", started: 1, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("E2E_SHARD_TOTAL", tc.shards)

			var c comparisons

			c.started.Store(tc.started)
			c.compared.Store(tc.compared)

			fake := &fakeTB{}
			c.check(fake)

			if failed := strings.Contains(fake.fatal, "compared only"); failed != tc.fail {
				t.Errorf("failed = %v (%q), want %v", failed, fake.fatal, tc.fail)
			}
		})
	}
}
