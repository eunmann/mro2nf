package shim

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eunmann/mro2nf/internal/fileio"
)

// unwrittenFile names the file in a bundle dir that lists the file leaves of
// its payload that name nothing, by the paths they are: outputs a stage
// declared and did not write, which mrp nulls when it publishes. A task a
// stage passes such a path to cannot see whether it ever was a file, as the
// work dir it lies in is not its own.
const unwrittenFile = ".mre-unwritten.json"

// scratchPrefix begins the name of the dir Nextflow makes for a task's
// scratch (its nxf_mktemp), which it removes when the task ends.
const scratchPrefix = "nxf."

var (
	// errUnseen reports an output that names nothing where the task cannot
	// tell a file never written from one it does not see.
	errUnseen = errors.New("stage output names a file the task does not see")
	// errEnded reports an output that names a file in the scratch dir of a
	// task that ended.
	errEnded = errors.New("stage output names a file in another task's scratch dir, which ended with that task")
)

// vetUnwritten fails for the leaf src, which names nothing, unless mrp would
// null it too: it lies, or its link leads, inside the task's own work dir, a
// root or what a staged input reaches, where the task sees that no file is
// there, or a bundle the task staged lists it as unwritten. Of any other, a
// strict confinement cannot tell a missing file from one its container does
// not mount, and none is left in a scratch dir another task had: a string
// that carried the path there brought no file.
func (c *Confinement) vetUnwritten(src string) error {
	at, err := c.missingAt(src)
	if err != nil || at == "" || withinAny(at, c.work) {
		return err
	}

	ended := c.endedScratch(at)
	if !ended && !c.strict {
		return nil
	}

	passed, err := c.bundles.unwritten()
	if err != nil || slices.Contains(passed, src) {
		return err
	}

	if ended {
		return fmt.Errorf("%w: %s; return it as a file, not as a string or in text", errEnded, src)
	}

	if held, err := c.roots.Holds(at); err != nil || held {
		return err
	}

	inputs, err := c.stagedInputs()
	if err != nil || withinAny(at, inputs) {
		return err
	}

	return fmt.Errorf("%w: %s names nothing at %s; if it is a file of the host, name its directory in --mro2nf_input_roots", errUnseen, src, at)
}

// endedScratch reports whether p lies in a scratch dir beside the task's own,
// where its work dir is one.
func (c *Confinement) endedScratch(p string) bool {
	for _, w := range c.work {
		if !strings.HasPrefix(filepath.Base(w), scratchPrefix) {
			continue
		}

		rel, err := filepath.Rel(filepath.Dir(w), p)
		if err == nil && filepath.IsLocal(rel) && strings.HasPrefix(rel, scratchPrefix) {
			return true
		}
	}

	return false
}

// missingAt is the path at which the absolute path p stops naming anything,
// its links followed as the kernel follows them, but for a link the task was
// given that reaches nothing, which is that link; and "" where it names
// something or its links lead back to themselves.
func (c *Confinement) missingAt(p string) (string, error) {
	const sep = string(filepath.Separator)

	at, rest := sep, strings.Split(p, sep)

	for hops := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]

		switch name {
		case "", ".":
			continue
		case "..":
			at = filepath.Dir(at)

			continue
		}

		next := filepath.Join(at, name)

		target, linked, err := readLink(next)
		if namesNothing(err) {
			return filepath.Join(append([]string{next}, rest...)...), nil
		}

		if err != nil {
			return "", err
		}

		if !linked {
			at = next

			continue
		}

		if _, err := os.Stat(next); c.staged(next) && namesNothing(err) {
			return next, nil
		}

		if hops++; hops > maxLinkHops {
			return "", nil
		}

		if filepath.IsAbs(target) {
			at = sep
		}

		rest = append(strings.Split(target, sep), rest...)
	}

	return "", nil
}

// writeUnwritten lists paths in the bundle dir as its unwritten leaves.
func writeUnwritten(dir string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}

	slices.Sort(paths)

	if err := fileio.WriteJSON(filepath.Join(dir, unwrittenFile), slices.Compact(paths)); err != nil {
		return fmt.Errorf("unwritten leaves: %w", err)
	}

	return nil
}

// unwritten are the unwritten leaves of the bundles s holds.
func (s Staged) unwritten() ([]string, error) {
	var out []string

	for _, d := range s.dirs {
		below, err := entriesOf(d.abs)
		if err != nil {
			return nil, fmt.Errorf("unwritten leaves of %s: %w", d.name, err)
		}

		for _, bundle := range append(below, d.abs) {
			path := filepath.Join(bundle, unwrittenFile)
			if _, err := os.Lstat(path); namesNothing(err) {
				continue
			}

			var paths []string
			if err := fileio.ReadJSON(path, &paths); err != nil {
				return nil, fmt.Errorf("unwritten leaves: %w", err)
			}

			out = append(out, paths...)
		}
	}

	return out, nil
}
