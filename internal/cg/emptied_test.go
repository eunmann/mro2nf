package cg

import (
	"errors"
	"strings"
	"testing"
)

// emptied maps W over INTS's outs in each fork of P, whose ROW zips W's rows
// with offs. ROW's bindings, P's other call and return, and TOP's call of P
// are the test's.
func emptied(row, read, ret, call string) string {
	return `stage INTS(in int n, out int[] xs, out bool off, src py "stages/ints",)
stage W(in int n, out int[] xs, out int y, src py "stages/w",)
stage W2(in int n, in bool off, out int y, src py "stages/w2",)
stage WORK(in int x, out int y, src py "stages/work",)
stage SUM(in int[] ys, out int s, src py "stages/sum",)
stage USE(in bool[] offs, in int n, src py "stages/use",)
pipeline ROW(in int[] xs, in bool off, out int[] ys,)
{
    map call WORK(x = split self.xs,) using (disabled = self.off,)
    return (ys = WORK.y,)
}
pipeline READ(in int[] ys, out int s,)
{
    call SUM(ys = self.ys,)
    return (s = SUM.s,)
}
pipeline ZIP(in int[][] rows, in bool[] offs, out int[][] ys,)
{
    map call ROW(xs = split self.rows, off = split self.offs,)
    return (ys = ROW.ys,)
}
pipeline P(in int n, in bool[] offs, out int[] ys, out int[][] rows,)
{
    call INTS(n = self.n,)
    map call W(n = split INTS.xs,)
    map call ROW(` + row + `)
    ` + read + `
    return (` + ret + `)
}
pipeline TOP(in bool[] offs, in int n, out P[] ps,)
{
    call USE(offs = self.offs, n = self.n,)
    ` + call + `
    return (ps = P,)
}
call TOP(offs = [true, true], n = 2,)
`
}

// TestEmptiedMapCall: an invocation is refused where an empty list a call
// zips with the outs of a nested map call would leave that one no fork, though
// the stage it maps over may return some, and something reads its outs.
func TestEmptiedMapCall(t *testing.T) {
	const (
		rowsFirst = "xs = split W.xs, off = split self.offs,"
		listFirst = "off = split self.offs, xs = split W.xs,"
		sum       = "call SUM(ys = W.y,)"
		none      = "ys = [1], rows = [],"
		returned  = "ys = W.y, rows = [],"
		mapped    = "map call P(n = split [2, 3], offs = self.offs,)"
		literal   = "map call P(n = split [2, 3], offs = [],)"
	)

	empty := map[string]string{"offs": "[]"}

	for _, tc := range []struct {
		name, row, read, ret, call string
		args                       map[string]string
		refused                    bool
	}{
		{name: "read by a stage", row: rowsFirst, read: sum, ret: none, call: mapped, args: empty, refused: true},
		{name: "returned", row: rowsFirst, ret: returned, call: mapped, args: empty, refused: true},
		{name: "by a literal", row: rowsFirst, read: sum, ret: none, call: literal, refused: true},
		{name: "a list of values", row: rowsFirst, read: sum, ret: none, call: mapped},
		{name: "the list first", row: listFirst, read: sum, ret: none, call: literal},
		{name: "its own list empty too", row: rowsFirst, read: "map call W2(n = split INTS.xs, off = split self.offs,) call SUM(ys = W2.y,)", ret: none, call: mapped, args: empty},
		{name: "read through a map call", row: rowsFirst, read: "map call W as X(n = split W.y,) call SUM(ys = X.y,)", ret: none, call: mapped, args: empty, refused: true},
		{name: "read by a map call read by none", row: rowsFirst, read: "map call W as X(n = split W.y,)", ret: none, call: mapped, args: empty},
		{name: "read in a sub-pipeline", row: rowsFirst, read: "call READ(ys = W.y,)", ret: none, call: mapped, args: empty, refused: true},
		{name: "zipped in a sub-pipeline", row: "xs = split [[1]], off = split [true],", read: "call ZIP(rows = W.xs, offs = self.offs,)", ret: none, call: mapped, args: empty},
		{name: "over a gated map call of no fork", row: "xs = split [[1]], off = split [true],", read: "map call W2(n = 1, off = split self.offs,) using (disabled = INTS.off,) map call W as X(n = split W2.y,) call SUM(ys = X.y,)", ret: none, call: literal},
		{name: "read by none", row: rowsFirst, ret: none, call: mapped, args: empty},
		{name: "the zipping call's outs returned", row: rowsFirst, ret: "ys = [1], rows = ROW.ys,", call: mapped, args: empty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := plannedCall(t, emptied(tc.row, tc.read, tc.ret, tc.call), tc.args)

			if !tc.refused && err != nil {
				t.Errorf("plan: %v", err)
			}

			if tc.refused && (!errors.Is(err, ErrShapeUnsupported) || !strings.Contains(err.Error(), " gives TOP.P.")) {
				t.Errorf("plan: %v, want %v", err, ErrShapeUnsupported)
			}
		})
	}
}

// TestEmptiedUnnested: mrp gives an unnested map call no fork there either,
// and its readers none of its outs.
func TestEmptiedUnnested(t *testing.T) {
	mro := emptied("xs = split W.xs, off = split self.offs,", "call SUM(ys = W.y,)", "ys = W.y, rows = [],", "call P(n = self.n, offs = self.offs,)")
	mro = strings.Replace(mro, "out P[] ps", "out P ps", 1)

	if _, err := plannedCall(t, mro, map[string]string{"offs": "[]"}); err != nil {
		t.Errorf("plan: %v", err)
	}
}
