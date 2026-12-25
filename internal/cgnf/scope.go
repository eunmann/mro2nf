package cgnf

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The JVM compiles each workflow's statements into one method, of at most
// 64 KiB of bytecode, and a call into one of at most 255 arguments.
// maxWeight bounds a workflow's weight: its statements by lineWeight, and
// portCost per take and emit. A weight unit of each statement the emitter
// writes compiles to 5 to 11 bytes, by the most of it Nextflow 26.04.4
// compiles, so a workflow of maxWeight is under the limit. maxTakes
// bounds a call's arguments: a workflow of more takes lists of them
// (packed).
const (
	maxWeight = 4500
	maxTakes  = 200
	portCost  = 3
)

// assignWeight is the weight of naming a value, beside the value's.
const assignWeight = 2

// lineWeight is a statement's weight: a call, a list, a map entry, an
// argument and a member each compile to a few instructions, naming a value
// to more, and a comment to none.
func lineWeight(line string) int {
	if strings.HasPrefix(line, "//") {
		return 0
	}

	w := 1
	for _, c := range ",([:." {
		w += strings.Count(line, string(c))
	}

	if strings.Contains(line, " = ") {
		w += assignWeight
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

// scope is one workflow: the entry workflow, whose units are the entry
// pipeline's calls, that of a sub-pipeline call, or a part of a pipeline
// too large for one (split). It takes the channels its nodes read and do
// not define, and emits those it defines that a node outside it reads. Its
// published statement mixes the outs items its units publish for OUTS into
// one channel, which it emits too, so no workflow mixes more sources than
// it has units. path is the names of the workflows that lead to it, its own
// last; none for the entry workflow. body is its statements, and wirings
// the workflows its units' wiring is in where it is too large for one
// (unwire).
type scope struct {
	path         []string
	units        []*unit
	nodes        []int
	takes, emits []string
	published    []string
	body         []string
	wirings      []*wiringScope
}

func (s *scope) name() string { return s.path[len(s.path)-1] }

// publishedChannel is the channel of a workflow's published statement. It
// is not "published": Nextflow 26.10 binds that name in every workflow as a
// Map, and assigning a channel to it fails the run.
const publishedChannel = "outs_pub"

// unit is the call of sub-workflow sub or, when sub is nil, node's wiring.
type unit struct {
	node int
	sub  *scope
}

// call is the statements that call s and name what it emits.
func (s *scope) call() []string {
	return callLines(s.name(), s.takes, s.emits)
}

// callLines are the statements that call workflow name with the channels
// args and name what it emits.
func callLines(name string, args, emits []string) []string {
	lines := make([]string, 0, 1+len(emits))
	lines = append(lines, name+"("+strings.Join(packed(args), ", ")+")")

	for _, e := range emits {
		lines = append(lines, e+" = "+name+".out."+e)
	}

	return lines
}

// packed are the arguments that pass channels to a workflow: each its own,
// or, for more than maxTakes, lists of them.
func packed(channels []string) []string {
	if len(channels) <= maxTakes {
		return channels
	}

	var lists []string
	for group := range slices.Chunk(channels, maxTakes) {
		lists = append(lists, "["+strings.Join(group, ", ")+"]")
	}

	return lists
}

// unpacked are the takes of a workflow called with packed(channels), and
// the statements that name the channels of the lists they are.
func unpacked(channels []string) ([]string, []string) {
	if len(channels) <= maxTakes {
		return channels, nil
	}

	var takes, lines []string

	for group := range slices.Chunk(channels, maxTakes) {
		list := "takes" + strconv.Itoa(len(takes))
		takes = append(takes, list)

		for i, c := range group {
			lines = append(lines, fmt.Sprintf("%s = %s[%d]", c, list, i))
		}
	}

	return takes, lines
}

// layout places the nodes' wirings in workflows: the nodes reading each
// channel, the order each is defined in, and the source of the outs items
// each node the pipeline outs read publishes.
type layout struct {
	nodes []*wiring
	users map[string][]int
	order map[string]int
	pubs  map[int]string
}

// scopes lays the nodes' wirings out in the workflows of the pipelines that
// call them, the entry pipeline's beside its plan and outs, whatever the
// size of each: a pipeline too large for one workflow keeps its processes
// there (split).
func (p *project) scopes(nodes []*wiring, plan, outs *wiring) (*scope, error) {
	l := &layout{nodes: nodes, users: map[string][]int{}, order: map[string]int{}, pubs: p.publications()}

	for _, d := range plan.defs {
		l.order[d] = len(l.order)
	}

	for i, w := range nodes {
		for _, d := range w.defs {
			l.order[d] = len(l.order)
		}

		for _, u := range w.uses {
			l.users[u] = append(l.users[u], i)
		}
	}

	root := p.pipelines()
	if err := l.place(root, maxWeight-linesWeight(plan.lines())-linesWeight(outs.lines())); err != nil {
		return nil, err
	}

	return root, nil
}

// pipelines is the entry workflow, with a workflow in it for each
// sub-pipeline call that runs a stage, as the .mro nests them.
func (p *project) pipelines() *scope {
	root := &scope{}
	subs := map[string]*scope{"": root}

	for i, n := range p.topo.Nodes {
		pipelines, _ := callPath(n.Fqid)
		s := root
		s.nodes = append(s.nodes, i)

		for x, call := range pipelines {
			id := strings.Join(pipelines[:x+1], ".")
			if subs[id] == nil {
				subs[id] = &scope{path: append(slices.Clone(s.path), scopeName(call))}
				s.units = append(s.units, &unit{sub: subs[id]})
			}

			s = subs[id]
			s.nodes = append(s.nodes, i)
		}

		s.units = append(s.units, &unit{node: i})
	}

	return root
}

// place orders s's units and writes its statements, its sub-workflows'
// first, within budget.
func (l *layout) place(s *scope, budget int) error {
	for _, u := range s.units {
		if u.sub == nil {
			continue
		}

		if err := l.place(u.sub, maxWeight); err != nil {
			return err
		}
	}

	var err error
	if s.units, err = l.ordered(s.units); err != nil {
		return err
	}

	s.takes, s.emits = l.ports(s.nodes)
	if s.path == nil {
		s.takes, s.emits = nil, nil
	}

	if l.split(s, budget); l.weight(s) > budget {
		return fmt.Errorf("emit: %w: %s", errPipelinePorts, strings.Join(s.path, "."))
	}

	return nil
}

var (
	errPipelineCycle = errors.New("two sub-pipeline calls read each other's stages")
	errPipelinePorts = errors.New("more stage outputs pass into or out of the calls of one pipeline than a Nextflow workflow can wire")
)

// ordered are units in dependency order, each after those that define a
// channel it reads, and otherwise in the order of their first nodes.
func (l *layout) ordered(units []*unit) ([]*unit, error) {
	by := map[string]*unit{}

	for _, u := range units {
		for _, i := range unitNodes(u) {
			for _, d := range l.nodes[i].defs {
				by[d] = u
			}
		}
	}

	out := make([]*unit, 0, len(units))
	done := map[*unit]bool{} // false while the unit's own reads are visited

	var visit func(*unit) error

	visit = func(u *unit) error {
		if placed, seen := done[u]; seen {
			if !placed {
				return fmt.Errorf("emit: %w", errPipelineCycle)
			}

			return nil
		}

		done[u] = false

		for _, i := range unitNodes(u) {
			for _, c := range l.nodes[i].uses {
				if d := by[c]; d != nil && d != u {
					if err := visit(d); err != nil {
						return err
					}
				}
			}
		}

		done[u] = true
		out = append(out, u)

		return nil
	}

	for _, u := range units {
		if err := visit(u); err != nil {
			return nil, err
		}
	}

	return out, nil
}

func unitNodes(u *unit) []int {
	if u.sub != nil {
		return u.sub.nodes
	}

	return []int{u.node}
}

// split writes s's statements within budget. Those of a pipeline too large
// for one workflow leave their wiring to workflows that call no process
// (unwire), so every process keeps its fully qualified name, and so its
// cached tasks, however the pipeline grows. Only a pipeline whose calls
// alone outgrow one workflow, one of hundreds of direct calls, is cut into
// parts, whose names its processes then carry.
func (l *layout) split(s *scope, budget int) {
	s.published = l.published(s.units)
	s.body = s.inline(l)

	if l.weight(s) <= budget {
		return
	}

	if l.unwire(s); l.weight(s) <= budget {
		return
	}

	s.wirings = nil
	s.units = l.parts(s, budget)
	s.published = l.published(s.units)
	s.body = s.inline(l)
}

// weight is s's weight: its statements, its published statement and its
// takes and emits.
func (l *layout) weight(s *scope) int {
	return linesWeight(s.body) + linesWeight(s.published) + portCost*(len(s.takes)+len(s.emits)+len(s.published))
}

// inline is the statements of s's units, a node's wiring or a
// sub-workflow's call, after those naming the takes s takes as lists.
func (s *scope) inline(l *layout) []string {
	_, lines := unpacked(s.takes)
	for _, u := range s.units {
		if u.sub != nil {
			lines = append(lines, u.sub.call()...)
		} else {
			lines = append(lines, l.nodes[u.node].lines()...)
		}
	}

	return lines
}

// published is the statement that mixes the outs items units publish,
// maxTakes sources at a time: a node's, if the pipeline outs read it, and
// a sub-workflow's published channel, if it has one. A lone source needs no
// mix, whose edge Nextflow's DAG would pay for in every pipeline around it.
func (l *layout) published(units []*unit) []string {
	var srcs []string

	for _, u := range units {
		if u.sub == nil {
			if src, ok := l.pubs[u.node]; ok {
				srcs = append(srcs, src)
			}
		} else if len(u.sub.published) > 0 {
			srcs = append(srcs, u.sub.name()+".out."+publishedChannel)
		}
	}

	if len(srcs) == 0 {
		return nil
	}

	var mixes strings.Builder
	for group := range slices.Chunk(srcs[1:], maxTakes) {
		mixes.WriteString(".mix(" + strings.Join(group, ", ") + ")")
	}

	return []string{publishedChannel + " = " + srcs[0] + mixes.String()}
}

// parts groups s's units, while they weigh more than budget, into parts of
// s, each a workflow that weighs at most maxWeight. Each round leaves fewer
// units, until no two fit one part.
func (l *layout) parts(s *scope, budget int) []*unit {
	units, count := s.units, 0

	for {
		whole := &scope{units: units, takes: s.takes, emits: s.emits, published: l.published(units)}
		whole.body = whole.inline(l)

		if l.weight(whole) <= budget {
			break
		}

		runs := l.runs(units, func() string {
			count++

			return "W" + strconv.Itoa(count-1)
		})
		if len(runs) == len(units) {
			break
		}

		units = runs
	}

	for _, u := range units {
		if u.sub != nil {
			u.sub.nest(s.path)
		}
	}

	return units
}

// nest puts s, a workflow laid out before what calls it was, below path.
func (s *scope) nest(path []string) {
	s.path = append(slices.Clone(path), s.name())

	for _, u := range s.units {
		if u.sub != nil {
			u.sub.nest(s.path)
		}
	}
}

// runs groups units, in order, into parts named by name: a unit joins the
// part before it while that fits one workflow.
func (l *layout) runs(units []*unit, name func() string) []*unit {
	out := make([]*unit, 0, len(units))

	for start := 0; start < len(units); {
		part := l.part(units[start : start+1])
		end := start + 1

		for ; end < len(units); end++ {
			next := l.part(units[start : end+1])
			if l.weight(next) > maxWeight {
				break
			}

			part = next
		}

		if end-start == 1 {
			out = append(out, units[start])
		} else {
			part.path = []string{name()}
			out = append(out, &unit{sub: part})
		}

		start = end
	}

	return out
}

// part is the workflow of a run of units.
func (l *layout) part(units []*unit) *scope {
	s := &scope{units: slices.Clone(units), published: l.published(units)}
	for _, u := range units {
		s.nodes = append(s.nodes, unitNodes(u)...)
	}

	s.takes, s.emits = l.ports(s.nodes)
	s.body = s.inline(l)

	return s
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
