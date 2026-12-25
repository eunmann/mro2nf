package shim

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// errOutsideWork is returned when a strict confinement meets a stage output
// that resolves outside the task work dir to a path the stage did not receive
// as a staged input.
var errOutsideWork = errors.New("stage output resolves outside the task work dir")

// maxLinkHops bounds a symlink chain the confinement check follows, as the
// kernel's own ELOOP limit does.
const maxLinkHops = 40

// errLinkHops is returned for a symlink chain longer than maxLinkHops.
var errLinkHops = errors.New("too many levels of symbolic links")

// Confinement governs which files a stage's outputs may pull into a bundle, and
// how. The stage writes inside its phase dir (<work>/<phase>); the rest of the
// task work dir holds what Nextflow staged there as inputs and what mre wrote.
// An output leaf, and each symlink it passes through, either stays inside the
// work dir (the stage's own file, hard-linked into the bundle), reaches a path
// in it outside the phase dir (a staged input, followed wherever it points),
// lands outside the task inside what a staged input links to (the input's real
// path, which a stage that resolves its args' paths returns), or lands outside
// the task elsewhere (a host file the stage was never given).
//
// What happens to a host file depends on the target. On an isolated container
// target (strict) its path cannot be valid downstream and copying it would
// upload host data, so the write fails. On a shared filesystem mrp publishes a
// symlink to it and pipelines legitimately return paths into host reference
// dirs, so one the job named and did not write stays its path
// (LeaveHostFiles), and any other is copied, never hard-linked, so no later
// write through the bundle can alias the host file.
type Confinement struct {
	work, phase []string
	strict      bool
	// roots hold what every task reads in place, an input the stage
	// received wherever the stage's own symlink to it lies.
	roots Roots
	// inputs are the real paths outside the work dir that its links outside
	// the phase dir resolve to, read the first time a leaf lands outside it.
	inputs     []string
	inputsRead bool
	// shared, where set, is that every task sees the host's paths, and when
	// the instance began (LeaveHostFiles); trees is whether each host path
	// asked for last changed before that.
	shared time.Time
	trees  map[string]bool
	// bundles are those the task staged (Given), whose unwritten leaves a
	// stage may pass on (vetUnwritten).
	bundles Staged
}

// clockSlack is how far behind the job's clock a file system's may stamp a
// change: a file changed that close before the job counts as the job's.
const clockSlack = 2 * time.Second

// LeaveHostFiles returns c for a run whose tasks all see the host's paths, of
// a stage instance whose first job began at start: a host file or dir outside
// every task that the job names and no job of the instance wrote stays the
// path it is, as under mrp, with no copy of a tree that may be a whole
// reference. One they wrote, or changed anything in, is copied, as a dir of
// a job's own, such as its host's temporary dir, need not outlive it. A
// strict confinement leaves none.
func (c *Confinement) LeaveHostFiles(start time.Time) *Confinement {
	c.shared, c.trees = start.Add(-clockSlack), map[string]bool{}

	return c
}

// Given returns c for a task that staged bundles.
func (c *Confinement) Given(bundles Staged) *Confinement {
	c.bundles = bundles

	return c
}

// leaves reports whether the existing file or dir at the clean absolute path
// abs stays the path it is (LeaveHostFiles).
func (c *Confinement) leaves(abs string) (bool, error) {
	if c == nil || c.strict || c.shared.IsZero() || withinAny(abs, c.work) {
		return false, nil
	}

	if kind, err := c.admit(abs); err != nil || kind != leafOutside {
		return false, err
	}

	if in, err := c.inTask(abs); err != nil || in {
		return false, err
	}

	if old, err := linksChangedBefore(abs, c.shared); err != nil || !old {
		return false, err
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false, fmt.Errorf("resolve %s: %w", abs, err)
	}

	old, seen := c.trees[resolved]
	if !seen {
		if old, err = treeChangedBefore(resolved, c.shared); err != nil {
			return false, err
		}

		c.trees[resolved] = old
	}

	return old, nil
}

// inTask reports whether the existing file or dir at the clean absolute path
// abs lies, by that path or its real one, in a dir the run's roots except: a
// task's work dir.
func (c *Confinement) inTask(abs string) (bool, error) {
	if withinAny(abs, c.roots.except) {
		return true, nil
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false, fmt.Errorf("resolve %s: %w", abs, err)
	}

	return withinAny(resolved, c.roots.except), nil
}

// treeChangedBefore reports whether the file at root, or each entry of the
// dir there, was last changed before t. It reads no file's content and stops
// at the first change: a job may write deep inside a dir it was only given,
// which leaves the dir's own change time as it was. An entry it may not read
// is one the job did not write; one that goes as it looks is a change. What
// a link in the dir reaches it does not look at.
func treeChangedBefore(root string, t time.Time) (bool, error) {
	old := true

	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		var info fs.FileInfo
		if err == nil {
			info, err = os.Lstat(p)
		}

		switch {
		case errors.Is(err, fs.ErrPermission):
			return nil
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("stat %s: %w", p, err)
		case err == nil && changedBefore(info, t):
			return nil
		}

		old = false

		return filepath.SkipAll
	})
	if err != nil {
		return false, fmt.Errorf("read what changed in %s: %w", root, err)
	}

	return old, nil
}

// linksChangedBefore reports whether each symlink on the way to abs was last
// changed before t: one the job made reaches a file it did not.
func linksChangedBefore(abs string, t time.Time) (bool, error) {
	for p := abs; p != filepath.Dir(p); p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return false, fmt.Errorf("stat %s: %w", p, err)
		}

		if info.Mode()&os.ModeSymlink != 0 && !changedBefore(info, t) {
			return false, nil
		}
	}

	return true, nil
}

// changedBefore reports whether the file info describes was last written,
// moved or linked before t. Its change time tells, which no program can set,
// where a copy or a move may keep an old modification time.
func changedBefore(info fs.FileInfo, t time.Time) bool {
	st, ok := info.Sys().(*syscall.Stat_t)

	return ok && time.Unix(st.Ctim.Unix()).Before(t)
}

// leafKind classifies where a stage output leaf resolves.
type leafKind int

const (
	// leafOwn is the stage's own file or dir inside the work dir; a dir's
	// entries are classified in turn.
	leafOwn leafKind = iota
	// leafStaged reaches a Nextflow-staged input; its tree is copied as is.
	leafStaged
	// leafInput lands outside the task work dir, inside what a staged input
	// links to; its tree is copied as a staged input's is.
	leafInput
	// leafOutside lands outside the task work dir; a non-strict confinement
	// copies its tree byte for byte.
	leafOutside
)

// ConfineStage returns the Confinement for the outputs of a stage phase
// ("split", "main" or "join") run in work. strict refuses an output that
// resolves outside the task instead of copying it, unless it resolves under
// roots.
func ConfineStage(work, phase string, strict bool, roots Roots) (*Confinement, error) {
	workDirs, err := pathForms(work)
	if err != nil {
		return nil, err
	}

	phaseDirs, err := pathForms(filepath.Join(work, phase))
	if err != nil {
		return nil, err
	}

	return &Confinement{work: workDirs, phase: phaseDirs, strict: strict, roots: roots}, nil
}

// pathForms returns dir's absolute path and, when it differs, its real path, so
// a path spelled either way is recognized.
func pathForms(dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", dir, err)
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", dir, err)
	}

	if resolved == abs {
		return []string{abs}, nil
	}

	return []string{abs, resolved}, nil
}

// within reports whether p is root or lies under it.
func within(p, root string) bool {
	rel, err := filepath.Rel(root, p)

	return err == nil && filepath.IsLocal(rel)
}

// withinAny reports whether p is within any of roots.
func withinAny(p string, roots []string) bool {
	for _, r := range roots {
		if within(p, r) {
			return true
		}
	}

	return false
}

// staged reports whether p lies in the work dir outside the phase dir and is
// not an ancestor of it.
func (c *Confinement) staged(p string) bool {
	for _, w := range c.work {
		if p == w || !within(p, w) {
			continue
		}

		if withinAny(p, c.phase) {
			return false
		}

		for _, ph := range c.phase {
			if within(ph, p) {
				return false
			}
		}

		return true
	}

	return false
}

// kernelPath is the clean absolute path of the existing file the kernel
// opens at p. A ".." after a symlink names the parent of what the link
// reaches, where filepath.Clean drops the link with it; any other link in p
// stays as it is spelled.
func kernelPath(p string) (string, error) {
	const up = ".."

	names := strings.Split(p, string(filepath.Separator))
	if !filepath.IsAbs(p) || !slices.Contains(names, up) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", p, err)
		}

		return abs, nil
	}

	at := string(filepath.Separator)

	for _, name := range names {
		if name != up {
			at = filepath.Join(at, name)

			continue
		}

		dir, err := resolveSymlink(at)
		if err != nil {
			return "", err
		}

		if dir == "" {
			return "", fmt.Errorf("resolve %s: %s: %w", p, at, fs.ErrNotExist)
		}

		at = filepath.Dir(dir)
	}

	return at, nil
}

// admit classifies a leaf src, following its symlinks one hop at a time. A
// strict confinement returns errOutsideWork, naming src and its target, where
// it would otherwise report leafOutside.
func (c *Confinement) admit(src string) (leafKind, error) {
	p, err := kernelPath(src)
	if err != nil {
		return leafOwn, err
	}

	for range maxLinkHops {
		if c.staged(p) {
			return leafStaged, nil
		}

		if c.roots.holdsGiven(p) {
			return leafInput, nil
		}

		parent, err := filepath.EvalSymlinks(filepath.Dir(p))
		if err != nil {
			return leafOwn, fmt.Errorf("resolve %s: %w", p, err)
		}

		p = filepath.Join(parent, filepath.Base(p))
		if c.staged(p) {
			return leafStaged, nil
		}

		info, err := os.Lstat(p)
		if err != nil {
			return leafOwn, fmt.Errorf("stat %s: %w", p, err)
		}

		if info.Mode()&os.ModeSymlink == 0 {
			return c.classify(src, p)
		}

		target, err := os.Readlink(p)
		if err != nil {
			return leafOwn, fmt.Errorf("read link %s: %w", p, err)
		}

		if !filepath.IsAbs(target) {
			target = filepath.Dir(p) + string(filepath.Separator) + target
		}

		if p, err = kernelPath(target); err != nil {
			return leafOwn, err
		}
	}

	return leafOwn, fmt.Errorf("resolve %s: %w", src, errLinkHops)
}

// classify places the real, non-symlink path p that leaf src resolved to.
func (c *Confinement) classify(src, p string) (leafKind, error) {
	if withinAny(p, c.work) {
		return leafOwn, nil
	}

	inputs, err := c.stagedInputs()
	if err != nil {
		return leafOwn, err
	}

	if withinAny(p, inputs) {
		return leafInput, nil
	}

	held, err := c.roots.holdsInput(p)
	if err != nil {
		return leafOwn, err
	}

	if held {
		return leafInput, nil
	}

	if c.strict {
		return leafOwn, fmt.Errorf("%w: %s resolves to %s; if every task sees that file at that path, name its directory in --mro2nf_input_roots", errOutsideWork, src, p)
	}

	return leafOutside, nil
}

// stagedInputs returns the real paths outside the work dir that the links in
// it outside the phase dir resolve to: what Nextflow staged, the args'
// links to it, and nothing the stage wrote. A dangling link stages nothing.
func (c *Confinement) stagedInputs() ([]string, error) {
	if c.inputsRead {
		return c.inputs, nil
	}

	err := filepath.WalkDir(c.work[0], func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if slices.Contains(c.phase, p) {
			return filepath.SkipDir
		}

		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}

		target, err := resolveSymlink(p)
		if err != nil || target == "" {
			return err
		}

		if !withinAny(target, c.work) {
			c.inputs = append(c.inputs, target)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read staged inputs of %s: %w", c.work[0], err)
	}

	c.inputsRead = true

	return c.inputs, nil
}
