package cgnf

import (
	"slices"
	"strconv"
	"strings"
)

// The JVM compiles each workflow's statements into one method, of at most
// 64 KiB of bytecode, and a call into one of at most 255 arguments.
// maxWeight bounds a workflow's weight: its statements by lineWeight, and
// portCost per take and emit; one weight unit compiles to at most about 10
// bytes, so a workflow of maxWeight is under half the limit. maxTakes
// bounds a workflow's takes, the arguments of its call.
const (
	maxWeight = 3000
	maxTakes  = 200
	portCost  = 3
)

// lineWeight is a statement's weight: a call, a list, a map entry and an
// argument each compile to a few instructions; a comment to none.
func lineWeight(line string) int {
	if strings.HasPrefix(line, "//") {
		return 0
	}

	w := 1
	for _, c := range ",([:" {
		w += strings.Count(line, string(c))
	}

	return w
}

func linesWeight(lines []string) int {
	w := 0
	for _, l := range lines {
		w += lineWeight(l)
	}

	return w
}

// scope is one workflow: the entry workflow, or a run of nodes' wirings or
// of runs. It takes the channels its nodes read and do not define, and
// emits those it defines that a node outside it reads. Its mixes each mix
// what its units have for OUTS into one channel, which it emits too, so no
// workflow mixes more sources than its units have.
type scope struct {
	name         string
	units        []*unit
	nodes        []int
	takes, emits []string
	mixes        []mix
}

// mix is the statement that mixes the sources a workflow's units have for
// one of OUTS's channels.
type mix struct {
	channel, line string
}

// The channels of a workflow's mixes: publishedChannel holds the outs items
// its units publish, and runsChannel each instance its nodes' first tasks
// take and each their posting tasks post (HELD). The first is not
// "published": Nextflow 26.10 binds that name in every workflow as a Map,
// and assigning a channel to it fails the run.
const (
	publishedChannel = "outs_pub"
	runsChannel      = "node_runs"
)

// unit is the call of sub-workflow sub or, when sub is nil, node's wiring.
type unit struct {
	node int
	sub  *scope
}

// call is the statements that call s and name what it emits.
func (s *scope) call() []string {
	lines := make([]string, 0, 1+len(s.emits))
	lines = append(lines, s.name+"("+strings.Join(s.takes, ", ")+")")

	for _, e := range s.emits {
		lines = append(lines, e+" = "+s.name+".out."+e)
	}

	return lines
}

// layout places the nodes' wirings in workflows: the nodes reading each
// channel, the order each is defined in, and the sources each node has for
// OUTS's channels, by channel.
type layout struct {
	nodes   []*wiring
	users   map[string][]int
	order   map[string]int
	sources map[string]map[int][]string
	names   int
}

// scopes lays the nodes' wirings out in the entry workflow, beside its plan
// and outs, in the order of the nodes, which is their dependency order;
// while they weigh more than it holds, runs of them are workflows of their
// own.
func (p *project) scopes(nodes []*wiring, plan, outs *wiring) *scope {
	runs := make(map[int][]string, len(nodes))

	for i, w := range nodes {
		if len(w.runs) > 0 {
			runs[i] = w.runs
		}
	}

	l := &layout{
		nodes: nodes, users: map[string][]int{}, order: map[string]int{},
		sources: map[string]map[int][]string{publishedChannel: p.publications(), runsChannel: runs},
	}

	for _, d := range plan.defs {
		l.order[d] = len(l.order)
	}

	units := make([]*unit, len(nodes))

	for i, w := range nodes {
		for _, d := range w.defs {
			l.order[d] = len(l.order)
		}

		for _, u := range w.uses {
			l.users[u] = append(l.users[u], i)
		}

		units[i] = &unit{node: i}
	}

	root := &scope{units: l.bound(units, maxWeight-linesWeight(plan.lines)-linesWeight(outs.lines))}
	l.name(root)
	l.mix(root)

	return root
}

func unitNodes(u *unit) []int {
	if u.sub != nil {
		return u.sub.nodes
	}

	return []int{u.node}
}

// statements is what u's statements weigh in the workflow that calls it: a
// node's wiring, or a sub-workflow's call.
func (l *layout) statements(u *unit) int {
	if u.sub != nil {
		return linesWeight(u.sub.call())
	}

	return linesWeight(l.nodes[u.node].lines)
}

// measure is the weight of a workflow of units, their statements, its mixes
// and its takes and emits, and how many channels it takes.
func (l *layout) measure(units []*unit) (int, int) {
	mixes := l.mixes(units)

	w := 0
	for _, m := range mixes {
		w += lineWeight(m.line)
	}

	for _, u := range units {
		w += l.statements(u)
	}

	takes, emits := l.ports(runNodes(units))
	ports := len(takes) + len(emits) + len(mixes)

	return w + portCost*ports, len(takes)
}

// mixes are the mixes of a workflow of units, one per channel of OUTS's
// that a node below it has a source for.
func (l *layout) mixes(units []*unit) []mix {
	var out []mix

	for _, channel := range []string{publishedChannel, runsChannel} {
		if srcs := l.mixed(units, channel); len(srcs) > 0 {
			out = append(out, mix{channel, mixLine(channel, srcs)})
		}
	}

	return out
}

// mixed are the sources units have for channel: a node's own, and a
// sub-workflow's mix, if it has one. A sub-workflow's name, which it is
// given only once every scope is laid out, changes no weight.
func (l *layout) mixed(units []*unit, channel string) []string {
	var srcs []string

	for _, u := range units {
		if u.sub == nil {
			srcs = append(srcs, l.sources[channel][u.node]...)
		} else if slices.ContainsFunc(u.sub.nodes, func(i int) bool { return len(l.sources[channel][i]) > 0 }) {
			srcs = append(srcs, u.sub.name+".out."+channel)
		}
	}

	return srcs
}

// mixLine is the statement that mixes srcs into channel, maxTakes at a
// time.
func mixLine(channel string, srcs []string) string {
	var mixes strings.Builder
	for group := range slices.Chunk(srcs, maxTakes) {
		mixes.WriteString(".mix(" + strings.Join(group, ", ") + ")")
	}

	return channel + " = channel.empty()" + mixes.String()
}

// mix sets the mixes of s and every scope below it.
func (l *layout) mix(s *scope) {
	s.mixes = l.mixes(s.units)

	for _, u := range s.units {
		if u.sub != nil {
			l.mix(u.sub)
		}
	}
}

// bound groups units, while they weigh more than budget, into runs, each
// a workflow that weighs at most maxWeight and takes at most maxTakes
// channels. Each round leaves fewer units, until no two fit one run.
func (l *layout) bound(units []*unit, budget int) []*unit {
	for {
		if w, _ := l.measure(units); w <= budget {
			return units
		}

		runs := l.runs(units)
		if len(runs) == len(units) {
			return units
		}

		units = runs
	}
}

// runs groups units, in order, into runs: a unit joins the run before it
// while the run fits one workflow.
func (l *layout) runs(units []*unit) []*unit {
	out := make([]*unit, 0, len(units))

	for start := 0; start < len(units); {
		end := start + 1
		for end < len(units) && l.fits(units[start:end+1]) {
			end++
		}

		if end-start == 1 {
			out = append(out, units[start])
		} else {
			out = append(out, &unit{sub: l.run(units[start:end])})
		}

		start = end
	}

	return out
}

// fits reports whether units fit one workflow.
func (l *layout) fits(units []*unit) bool {
	w, takes := l.measure(units)

	return w <= maxWeight && takes <= maxTakes
}

func runNodes(units []*unit) []int {
	nodes := make([]int, 0, len(units))
	for _, u := range units {
		nodes = append(nodes, unitNodes(u)...)
	}

	return nodes
}

// run is the scope of a run of units.
func (l *layout) run(units []*unit) *scope {
	r := &scope{units: slices.Clone(units), nodes: runNodes(units)}
	r.takes, r.emits = l.ports(r.nodes)

	return r
}

// ports are what a workflow of nodes takes and emits, in the order their
// channels are defined.
func (l *layout) ports(nodes []int) ([]string, []string) {
	in := map[int]bool{}
	for _, i := range nodes {
		in[i] = true
	}

	defs, uses := map[string]bool{}, map[string]bool{}

	for _, i := range nodes {
		for _, d := range l.nodes[i].defs {
			defs[d] = true
		}

		for _, u := range l.nodes[i].uses {
			uses[u] = true
		}
	}

	var takes, emits []string

	for c := range uses {
		if !defs[c] {
			takes = append(takes, c)
		}
	}

	for c := range defs {
		if slices.ContainsFunc(l.users[c], func(i int) bool { return !in[i] }) {
			emits = append(emits, c)
		}
	}

	byOrder := func(a, b string) int { return l.order[a] - l.order[b] }
	slices.SortFunc(takes, byOrder)
	slices.SortFunc(emits, byOrder)

	return takes, emits
}

// name names every scope below s W<j>, in the order main.nf calls them.
func (l *layout) name(s *scope) {
	for _, u := range s.units {
		if u.sub == nil {
			continue
		}

		u.sub.name = "W" + strconv.Itoa(l.names)
		l.names++

		l.name(u.sub)
	}
}
