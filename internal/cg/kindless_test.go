package cg

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
)

// kindless maps SUB's W over what SRC returns, which F's flag disables, and
// so over a collection Martian gives no kind. SUB's call and TOP's return
// are the test's.
func kindless(call, ret string) string {
	return `stage FLAG(in bool v, out bool off, src py "stages/flag",)
stage LIST(in int[] xs, out int[] xs, src py "stages/list",)
stage WORK(in int x, out int y, src py "stages/work",)
stage KEYS(out map<int> xs, src py "stages/keys",)
stage PAIR(in int x, in int z, out int y, src py "stages/pair",)
pipeline SRC(in int[] xs, out int[] xs,)
{
    call LIST(xs = self.xs,)
    return (xs = LIST.xs,)
}
pipeline SUB(in int[] xs, in bool off, out int[] ys, out int[] zs,)
{
    map call WORK as W(x = split self.xs,) using (disabled = self.off,)
    call LIST(xs = [1],)
    return (ys = W.y, zs = LIST.xs,)
}
pipeline TOP(in int[] xs, in bool f, in bool g, in bool[] gs, out int[][] zs, out bool[] offs,)
{
    call FLAG as F(v = self.f,)
    call FLAG as G(v = self.g,)
    map call FLAG as GS(v = split self.gs,)
    call SRC(xs = self.xs,) using (disabled = F.off,)
    ` + call + `
    return (zs = ` + ret + `, offs = GS.off,)
}
call TOP(xs = [1, 2], f = false, g = true, gs = [true, true],)
`
}

// TestKindlessSource: PLAN refuses a call over what a sub-pipeline or a stage
// that a stage's flag disables returns only where no run finishes: the call
// runs, and the pipeline returns what it gathers. A run of any other is right where
// the flag is on. Where it is off, the post that holds the collection fails,
// naming the call, but for a call the launch disables, of which it writes no
// fork.
func TestKindlessSource(t *testing.T) {
	const (
		entry  = "call SUB(xs = SRC.xs, off = self.g,)"
		stage  = "call SUB(xs = SRC.xs, off = G.off,)"
		gated  = "call SUB(xs = SRC.xs, off = false,) using (disabled = G.off,)"
		rows   = "map call SUB(xs = SRC.xs, off = split self.gs,)"
		direct = "map call WORK as W(x = split SRC.xs,)"
		keyed  = "call KEYS() using (disabled = F.off,) map call WORK as W(x = split KEYS.xs,)"
	)

	enabled := map[string]string{"g": "false"}

	for _, tc := range []struct {
		name, call, ret, root string
		args                  map[string]string
		refused, keyed, runs  bool
	}{
		{name: "disabled by the entry", call: entry, ret: "[SUB.ys]", root: "TOP.SUB.W", runs: true},
		{name: "enabled by the entry", call: entry, ret: "[SUB.zs]", root: "TOP.SUB.W", args: enabled},
		{name: "enabled by the entry, returned", call: entry, ret: "[SUB.ys]", root: "TOP.SUB.W", args: enabled, refused: true},
		{name: "disabled by a stage, returned", call: stage, ret: "[SUB.ys]", root: "TOP.SUB.W"},
		{name: "disabled by a stage's gate about it, returned", call: gated, ret: "[SUB.ys]", root: "TOP.SUB.W"},
		{name: "disabled at each row, returned", call: rows, ret: "SUB.ys", root: "TOP.SUB.W", runs: true},
		{name: "enabled at a row", call: rows, ret: "SUB.zs", root: "TOP.SUB.W", args: map[string]string{"gs": "[true, false]"}},
		{name: "enabled at a row, returned", call: rows, ret: "SUB.ys", root: "TOP.SUB.W", args: map[string]string{"gs": "[true, false]"}, refused: true},
		{name: "at no row, returned", call: rows, ret: "SUB.ys", root: "TOP.SUB.W", args: map[string]string{"gs": "[]"}, runs: true},
		{name: "not gated", call: direct, ret: "[[1]]", root: "TOP.W"},
		{name: "not gated, returned", call: direct, ret: "[W.y]", root: "TOP.W", refused: true},
		{name: "a stage's map, not gated", call: keyed, ret: "[[1]]", root: "TOP.W", keyed: true},
		{name: "a stage's map, disabled by the entry", call: keyed + " using (disabled = self.g,)", ret: "[[1]]", root: "TOP.W", keyed: true, runs: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, err := plannedCall(t, kindless(tc.call, tc.ret), tc.args)
			wantKindless(t, "plan", err, !tc.refused, tc.root)

			if tc.refused {
				return
			}

			f := &fixture{t: t, g: g, dir: t.TempDir()}

			collection := f.outs("TOP.SRC.LIST", nil, `{"xs":[1,2]}`)
			if tc.keyed {
				collection = f.outs("TOP.KEYS", nil, `{"xs":{"a":1}}`)
			}

			for _, post := range []struct {
				name, outs string
				runs       bool
			}{
				{"the post of the flag, on", f.outs("TOP.F", nil, `{"off":true}`), true},
				{"the post of the collection", collection, tc.runs},
			} {
				forks := f.next("forks")
				err := g.Post(postedSpec(t, g, post.outs, forks))

				if got := elementItems(t, forks, tc.root); len(got) != 0 {
					t.Errorf("%s: %d forks of %s, want none", post.name, len(got), tc.root)
				}

				wantKindless(t, post.name, err, post.runs, tc.root)
			}
		})
	}
}

// TestKindlessZip: the post of a collection zipped with one of no kind writes
// no element and does not fail, as the call has no fork where the flag is on.
// Where it is off, the post of the collection of no kind fails.
func TestKindlessZip(t *testing.T) {
	g, err := plannedCall(t, kindless("call LIST(xs = [3, 4],) map call PAIR(x = split SRC.xs, z = split LIST.xs,)", "[[1]]"), nil)
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{t: t, g: g, dir: t.TempDir()}

	for _, post := range []struct {
		name, outs string
		runs       bool
	}{
		{"the post of the partner", f.outs("TOP.LIST", nil, `{"xs":[3,4]}`), true},
		{"the post of the collection of no kind", f.outs("TOP.SRC.LIST", nil, `{"xs":[1,2]}`), false},
	} {
		wantKindless(t, post.name, g.Post(postedSpec(t, g, post.outs, f.next("forks"))), post.runs, "TOP.PAIR")
	}
}

// plannedCall is the graph of the call of mro with args in place of its own,
// and the error PLAN refuses it with.
func plannedCall(t *testing.T, mro string, args map[string]string) (*Graph, error) {
	t.Helper()

	src, err := readSource(mro, "pipeline.mro", nil)
	if err != nil {
		t.Fatal(err)
	}

	inv := *src.Invocation
	inv.Args = maps.Clone(inv.Args)

	for k, v := range args {
		inv.Args[k] = json.RawMessage(v)
	}

	call, err := src.RebuildCall(&inv, nil)
	if err != nil {
		t.Fatal(err)
	}

	g, err := Compile([]byte(src.with(call)), "pipeline.mro", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = MakePlan(src, &inv, nil, t.TempDir(), ReadInPlace{Host: true})

	return g, err
}

// wantKindless fails where err is not that root maps over a collection of no
// kind, or, where ok, is an error.
func wantKindless(t *testing.T, step string, err error, ok bool, root string) {
	t.Helper()

	switch {
	case ok && err != nil:
		t.Errorf("%s: %v", step, err)
	case !ok && (!errors.Is(err, ErrShapeUnsupported) || !strings.Contains(err.Error(), root+" maps over ")):
		t.Errorf("%s: %v, want %v of %s", step, err, ErrShapeUnsupported, root)
	}
}
