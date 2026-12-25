package cg

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

// The nodes that read the elements of one output over one root can take
// different members of them: one a row's struct whole, another its id beside
// a file of the row at each of the row's own forks, which would stage every
// file of the row at each were they to share an element. A post writes each
// element once per set of members a node takes of it, into a dir named by
// those members, so what a node stages depends on its own bindings alone.

const (
	// someMembers names, after a root or partner, its elements less every
	// member but those named after it. No node or call has a '-' in its name,
	// and a partner's output is after a '.'.
	someMembers = "@of-"

	// asFile marks a member a node takes as a file and its type does not
	// declare one.
	asFile = "=f"
)

// Elements are the elements a post writes of one output over a fork root, for
// the nodes that take the members Members names of them, "" for every one,
// as declared (Graph.members). Of names the root whose fork elements they
// are, or a partner (partnerName).
type Elements struct {
	Of      string `json:"of"`
	Members string `json:"members,omitempty"`
}

// Dir names the dir of e in the post's forks.
func (e Elements) Dir() string {
	if e.Members == "" {
		return PathName(e.Of)
	}

	return PathName(e.Of + someMembers + e.Members)
}

// ElementDirs are the dirs of those of es that are root's fork elements.
func ElementDirs(es []Elements, root string) []string {
	return dirsOf(slices.DeleteFunc(slices.Clone(es), func(e Elements) bool { return e.Of != root }))
}

// hold reports whether e holds what a node reads of those of want, of the
// same elements: they are of the same members, or more.
func (e Elements) hold(want Elements) bool {
	if e.Members == want.Members {
		return true
	}

	if e.Members == "" {
		return !strings.Contains(want.Members, asFile)
	}

	return want.Members != "" && subset(strings.Split(e.Members, "+"), strings.Split(want.Members, "+"))
}

// elementRead is one set of members nodes take of the elements of an output:
// the dir its elements are written in, the types those nodes take them as,
// and the paths of the members (types.Leaf), nil for every one.
type elementRead struct {
	dir   string
	types []syntax.Type
	paths []string
}

// elementReads are the elementReads of the elements of, a root or a partner,
// of a type among declared, that nodes take as the types taken gives each,
// in dir order, and those each node reads.
func (g *Graph) elementReads(of string, declared []syntax.Type, taken map[string][]syntax.Type) ([]elementRead, map[string]Elements) {
	nodes := make(map[string]Elements, len(taken))
	byDir := map[string]elementRead{}

	for node, ts := range taken {
		names, paths := g.members(declared, ts)
		nodes[node] = Elements{Of: of, Members: names}
		dir := nodes[node].Dir()

		r := elementRead{dir: dir, types: slices.Clip(byDir[dir].types), paths: paths}
		for _, t := range ts {
			r.types = addType(r.types, t)
		}

		byDir[r.dir] = r
	}

	out := make([]elementRead, 0, len(byDir))
	for _, r := range byDir {
		out = append(out, r)
	}

	slices.SortFunc(out, func(a, b elementRead) int { return strings.Compare(a.dir, b.dir) })

	return out, nodes
}

// members names the members of an element of a type among declared that a
// node that takes it as each of ts reads, and gives their paths: neither
// where those are every one, as declared.
func (g *Graph) members(declared, ts []syntax.Type) (string, []string) {
	var paths, names []string

	whole := true

	for _, d := range declared {
		all := g.Table().Leaves(d, nil)

		read := make([][]types.Leaf, len(ts))
		for i, t := range ts {
			read[i] = g.Table().Leaves(d, t)
		}

		leaves := slices.Concat(read...)

		for _, l := range all {
			whole = whole && slices.Contains(leaves, l)
		}

		for _, l := range leaves {
			name := l.Path
			if !slices.Contains(all, l) {
				whole, name = false, name+asFile
			}

			paths, names = union(paths, []string{l.Path}), union(names, []string{name})
		}
	}

	if whole || len(names) == 0 {
		return "", nil
	}

	slices.Sort(names)

	return strings.Join(names, "+"), paths
}

// elementAs is how a post writes the elements of one elementRead.
type elementAs struct {
	dir string
	typ elementType
}

// elementsAs is how the elements of ref's output, or of the rows depth calls
// choose of it, are written for reads.
func (g *Graph) elementsAs(ref *syntax.RefExp, depth int, reads []elementRead) ([]elementAs, error) {
	t, err := g.elementOfRef(ref, depth)
	if err != nil {
		return nil, err
	}

	out := make([]elementAs, len(reads))
	for i, r := range reads {
		out[i] = elementAs{dir: r.dir, typ: elementTypeOf(t, r)}
	}

	return out, nil
}

// items writes el, which rec names, into each of as, under name: a file two
// of them hold the later names in the earlier.
func (w forkWriter) items(as []elementAs, name string, el json.Marshaler, rec valueJSON) error {
	raw, err := marshal(el)
	if err != nil {
		return err
	}

	for i, a := range as {
		bundled, err := w.item(a.dir, name, raw, a.typ, rec)
		if err != nil {
			return err
		}

		if !bundled || i == len(as)-1 {
			continue
		}

		if w.staged, err = w.staged.Own(filepath.Join(w.dir, a.dir, name)); err != nil {
			return fmt.Errorf("index element: %w", err)
		}
	}

	return nil
}
