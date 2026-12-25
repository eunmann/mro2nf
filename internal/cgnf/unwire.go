package cgnf

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// wiringScope is a workflow of statements that call no process, so it is
// in no process's name: it takes the channels its statements read of args,
// which its caller names them by, and emits those a statement outside it
// reads.
type wiringScope struct {
	name                     string
	args, takes, body, emits []string
}

// reference matches, outside quoted strings, each name a statement reads
// or assigns, with the output or the branch it takes of it. A quoted string
// matches whole, so no name within one does.
var reference = regexp.MustCompile(`'(?:[^'\\]|\\.)*'|\b[A-Za-z_]\w*(?:\.out\.\w+|\.skip\b)?`)

// ref is a channel a statement reads: the variable, process or workflow
// that holds it (base), the expression that reads it there, and its name in
// a workflow that takes it.
type ref struct{ base, expr, name string }

func refOf(token string) ref {
	base, member, ok := strings.Cut(token, ".")
	if !ok {
		return ref{base: token, expr: token, name: token}
	}

	return ref{base: base, expr: token, name: base + "_" + strings.TrimPrefix(member, "out.")}
}

// refsOf are the references of lines, quoted strings and comments left out,
// each once, in the order they come.
func refsOf(lines []string) []ref {
	var out []ref

	seen := map[string]bool{}

	for _, l := range lines {
		if strings.HasPrefix(l, "//") {
			continue
		}

		for _, token := range reference.FindAllString(l, -1) {
			if !strings.HasPrefix(token, "'") && !seen[token] {
				seen[token] = true

				out = append(out, refOf(token))
			}
		}
	}

	return out
}

// assigned are the variables lines assign.
func assigned(lines []string) []string {
	var out []string

	for _, l := range lines {
		if name, _, ok := strings.Cut(l, " = "); ok && !strings.HasPrefix(l, "//") {
			out = append(out, name)
		}
	}

	return out
}

// unwiring moves a pipeline's wiring out of its workflow s, whose
// statements steps are: at is the step that defines each name, none, -1, a
// channel its nodes read of others, and placed those s's body has or calls so far.
type unwiring struct {
	l      *layout
	s      *scope
	steps  []step
	at     map[string]int
	placed []bool
}

// unwire writes s's body as its process and sub-workflow calls alone, and
// the wiring between them as workflows, s.wirings, each of every step ready
// once the calls before it are made. Those hold no process, so no process's
// fully qualified name, its task's cache key, tells how its pipeline was
// cut.
func (l *layout) unwire(s *scope) {
	u := &unwiring{l: l, s: s, at: map[string]int{}}

	// The entry workflow takes none of what its nodes read: PLAN's wiring,
	// before them, defines it.
	read, _ := l.ports(s.nodes)
	for _, c := range read {
		u.at[c] = -1
	}

	for _, unit := range s.units {
		if unit.sub != nil {
			u.steps = append(u.steps, step{lines: unit.sub.call(), calls: unit.sub.name()})
		} else {
			u.steps = append(u.steps, l.nodes[unit.node].steps...)
		}
	}

	for i, st := range u.steps {
		for _, name := range assigned(st.lines) {
			u.at[name] = i
		}

		if st.calls != "" {
			u.at[st.calls] = i
		}
	}

	u.placed = make([]bool, len(u.steps))
	_, s.body = unpacked(s.takes)

	for slices.Contains(u.placed, false) {
		for _, run := range u.ready(false) {
			u.wire(run)
		}

		for _, run := range u.ready(true) {
			for _, i := range run {
				s.body = append(s.body, u.steps[i].lines...)
			}
		}
	}
}

// ready places the steps, calls or wiring, that read nothing of a step not
// placed yet, in runs that weigh at most maxWeight each. The units are in
// dependency order, so the first step left is always ready.
func (u *unwiring) ready(calls bool) [][]int {
	var (
		runs   [][]int
		weight int
	)

	for i, st := range u.steps {
		if u.placed[i] || (st.calls != "") != calls || slices.ContainsFunc(refsOf(st.lines), func(r ref) bool {
			at, known := u.at[r.base]

			return known && at >= 0 && at != i && !u.placed[at]
		}) {
			continue
		}

		w := linesWeight(st.lines)
		if len(runs) == 0 || weight+w > maxWeight/2 {
			runs, weight = append(runs, nil), 0
		}

		u.placed[i] = true
		weight += w
		runs[len(runs)-1] = append(runs[len(runs)-1], i)
	}

	return runs
}

// wire writes the wiring steps run as a workflow and calls it from s's
// body.
func (u *unwiring) wire(run []int) {
	in := func(r ref) bool {
		at, known := u.at[r.base]

		return known && slices.Contains(run, at)
	}
	w := &wiringScope{name: "wiring" + strconv.Itoa(len(u.s.wirings))}

	for _, i := range run {
		for _, r := range refsOf(u.steps[i].lines) {
			if _, known := u.at[r.base]; known && !in(r) && !slices.Contains(w.takes, r.name) {
				w.takes = append(w.takes, r.name)
				w.args = append(w.args, u.arg(r))
			}
		}
	}

	for _, i := range run {
		for _, l := range u.steps[i].lines {
			w.body = append(w.body, reference.ReplaceAllStringFunc(l, func(token string) string {
				if r := refOf(token); !strings.HasPrefix(token, "'") && !strings.HasPrefix(l, "//") && slices.Contains(w.takes, r.name) {
					return r.name
				}

				return token
			}))
		}
	}

	for _, r := range u.readBeyond(run) {
		if in(r) {
			w.emits = append(w.emits, r.name)

			if r.expr != r.name {
				w.body = append(w.body, r.name+" = "+r.expr)
			}
		}
	}

	u.s.wirings = append(u.s.wirings, w)
	u.s.body = append(u.s.body, callLines(w.name, w.args, w.emits)...)
}

// arg is r as s's body names it: what a wiring step defines, the workflow
// it went to emits by the name of the ref.
func (u *unwiring) arg(r ref) string {
	if at := u.at[r.base]; at >= 0 && u.steps[at].calls == "" {
		return r.name
	}

	return r.expr
}

// readBeyond are the references of the steps outside run, of s's published
// statement and of its emits.
func (u *unwiring) readBeyond(run []int) []ref {
	var lines []string

	for i, st := range u.steps {
		if !slices.Contains(run, i) {
			lines = append(lines, st.lines...)
		}
	}

	return refsOf(slices.Concat(lines, u.s.published, u.s.emits))
}
