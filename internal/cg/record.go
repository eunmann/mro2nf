package cg

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/eunmann/mro2nf/internal/fileio"
)

// The records the package reads back from the items a task staged, which
// the driver never reads: an instance stamp beside an outs bundle's
// data.json, the task record beside a posted outs bundle's stamp, the fork
// record of a fork element dir, the record of a partner element dir
// (partnerJSON), and a count record (countJSON).
const (
	instanceFile = "instance.json"
	taskFile     = "task.json"
	elementFile  = "fork.json"
	partnerFile  = "partner.json"
	countFile    = "count.json"
)

var (
	errNotItem = errors.New("not an instance bundle, a fork element, a partner element or a count")
	errLens    = errors.New("fork counts do not match the fork's parts")
)

// Instance identifies one stage instance: its node, its fork, and whether
// it is disabled, which no record holds, as a disabled instance posts
// nothing. Lens are the fork counts of its parts (Graph.ForkID).
type Instance struct {
	Node     string
	Fork     Fork
	Lens     []int
	Disabled bool
}

// instanceJSON is an instance as a record names it. Item, in the stamp of a
// posted outs bundle, is the outs item the bundle holds.
type instanceJSON struct {
	Node string     `json:"node"`
	Fork []partJSON `json:"fork"`
	Lens []int      `json:"lens"`
	Item string     `json:"item,omitempty"`
}

// Element is one fork of a runtime fork root: its fork (the root's outer
// parts, then the root's own), the fork counts of those parts (Graph.ForkID),
// and its position among the root's forks under its outer parts, in mrp's
// order.
type Element struct {
	Fork     Fork
	Lens     []int
	Position int
}

type elementJSON struct {
	Fork     []partJSON `json:"fork"`
	Lens     []int      `json:"lens"`
	Position int        `json:"position"`
}

// readInstance reads the instance stamp in dir, an outs bundle, and the outs
// item it holds, "" for the whole outs.
func (g *Graph) readInstance(dir string) (Instance, string, error) {
	var rec instanceJSON
	if err := fileio.ReadJSON(filepath.Join(dir, instanceFile), &rec); err != nil {
		return Instance{}, "", fmt.Errorf("instance stamp: %w", err)
	}

	in, err := g.instance(rec)
	if err != nil {
		return Instance{}, "", fmt.Errorf("instance stamp in %s: %w", dir, err)
	}

	return in, rec.Item, nil
}

// instance is the instance rec stamps.
func (g *Graph) instance(rec instanceJSON) (Instance, error) {
	if _, err := g.Stage(rec.Node); err != nil {
		return Instance{}, err
	}

	f, err := g.decodeFork(rec.Fork)
	if err != nil {
		return Instance{}, err
	}

	if len(rec.Lens) != len(f) {
		return Instance{}, fmt.Errorf("%w: %d counts, %d parts", errLens, len(rec.Lens), len(f))
	}

	return Instance{Node: rec.Node, Fork: f, Lens: rec.Lens}, nil
}

func (in Instance) encode() instanceJSON {
	return instanceJSON{Node: in.Node, Fork: in.Fork.encode(), Lens: orEmpty(in.Lens)}
}

func writeInstance(dir string, in Instance, item string) error {
	rec := in.encode()
	rec.Item = item

	if err := fileio.WriteJSON(filepath.Join(dir, instanceFile), rec); err != nil {
		return fmt.Errorf("instance stamp: %w", err)
	}

	return nil
}

// taskJSON is where a posted outs bundle was written: the dir of the task
// that posted it, where its stage ran, and the bundle's path below it. The
// pipeline outs name a path the stage declared in that dir, a file it never
// wrote, below the task's work dir, which a scratch dir is not (#457).
type taskJSON struct {
	Dir string `json:"dir"`
	At  string `json:"at"`
}

// stampPosted stamps the posted outs bundle dir with its instance, the outs
// item it holds and the task posting it, which runs in the dir its stage ran
// in.
func stampPosted(dir string, in Instance, item string) error {
	if err := writeInstance(dir, in, item); err != nil {
		return err
	}

	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("task dir: %w", err)
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("task dir: %w", err)
	}

	at, err := filepath.Rel(wd, abs)
	if err != nil {
		return fmt.Errorf("task dir: %w", err)
	}

	if err := fileio.WriteJSON(filepath.Join(dir, taskFile), taskJSON{Dir: wd, At: filepath.ToSlash(at)}); err != nil {
		return fmt.Errorf("task record: %w", err)
	}

	return nil
}

// readTask reads the task record beside the posted outs bundle dir, and
// false for a bundle without one.
func readTask(dir string) (taskJSON, bool, error) {
	var rec taskJSON

	err := fileio.ReadJSON(filepath.Join(dir, taskFile), &rec)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, false, nil
	}

	if err != nil {
		return rec, false, fmt.Errorf("task record: %w", err)
	}

	return rec, true, nil
}

func orEmpty(lens []int) []int {
	if lens == nil {
		return []int{}
	}

	return lens
}

// ReadElement reads the fork record of the fork element dir.
func (g *Graph) ReadElement(dir string) (Element, error) {
	var rec elementJSON
	if err := fileio.ReadJSON(filepath.Join(dir, elementFile), &rec); err != nil {
		return Element{}, fmt.Errorf("fork element: %w", err)
	}

	el, err := g.element(rec)
	if err != nil {
		return Element{}, fmt.Errorf("fork element %s: %w", dir, err)
	}

	return el, nil
}

// DecodeElement reads a fork record passed as a value: the base64 of its
// JSON, so a map key of any characters crosses a shell unquoted.
func (g *Graph) DecodeElement(text string) (Element, error) {
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return Element{}, fmt.Errorf("decode fork record: %w", err)
	}

	var rec elementJSON
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Element{}, fmt.Errorf("decode fork record: %w", err)
	}

	el, err := g.element(rec)
	if err != nil {
		return Element{}, fmt.Errorf("fork record: %w", err)
	}

	return el, nil
}

func (g *Graph) element(rec elementJSON) (Element, error) {
	f, err := g.decodeFork(rec.Fork)
	if err != nil {
		return Element{}, err
	}

	if len(f) == 0 {
		return Element{}, fmt.Errorf("%w: no parts", errBadFork)
	}

	if len(rec.Lens) != len(f) {
		return Element{}, fmt.Errorf("%w: %d counts, %d parts", errLens, len(rec.Lens), len(f))
	}

	return Element{Fork: f, Lens: rec.Lens, Position: rec.Position}, nil
}

func (el Element) encode() elementJSON {
	return elementJSON{Fork: el.Fork.encode(), Lens: el.Lens, Position: el.Position}
}

// itemKind reports which record dir holds: instanceFile, elementFile,
// partnerFile, countFile, or "" for none.
func itemKind(dir string) string {
	for _, name := range []string{instanceFile, elementFile, partnerFile, countFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return name
		}
	}

	return ""
}
