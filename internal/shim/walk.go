package shim

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// errSymlinkCycle is returned by walkTree when a directory reaches one of its
// own ancestors through a symlink, which would otherwise recurse unbounded,
// and the visitor has no copy of the link to make (cycle).
var errSymlinkCycle = errors.New("directory symlink cycle")

func cycleError(src string) error {
	return fmt.Errorf("walk %s: %w", src, errSymlinkCycle)
}

// treeNode is a visitor at one path of the tree walkTree walks: a copy of
// the tree, its shape, or its bundle skeleton.
type treeNode interface {
	// admit is the node that visits src, which reaches something.
	admit(src string) (treeNode, error)
	// dangling visits src, a link that reaches nothing.
	dangling(src string) error
	// cycle visits src, which reaches the dir that above, one of the node's
	// ancestors, visits.
	cycle(src string, above treeNode) error
	// file visits the file at path, which src resolves to.
	file(path string, info fs.FileInfo) error
	// dir visits a dir before its entries are read.
	dir() error
	// child is the node of the dir's entry name, and false to leave it out.
	child(name string) (treeNode, bool)
	// leave visits the dir after its entries; empty when it has none.
	leave(info fs.FileInfo, empty bool) error
}

// walkTree walks the tree at src with n, following links to any target and
// handing n each link that reaches nothing. The identities of the dirs on
// the recursion stack bound it: a dir that (via a symlink) reaches one of
// its own ancestors would otherwise recurse until ENAMETOOLONG.
func walkTree(src string, n treeNode) error {
	return walkNode(src, n, map[dirID]treeNode{})
}

func walkNode(src string, n treeNode, ancestors map[dirID]treeNode) error {
	resolved, err := resolveSymlink(src)
	if err != nil {
		return err
	}

	if resolved == "" {
		return n.dangling(src)
	}

	if n, err = n.admit(src); err != nil {
		return err
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return fmt.Errorf("stat %s: %w", resolved, err)
	}

	if !info.IsDir() {
		if err := n.file(resolved, info); err != nil {
			return fmt.Errorf("%s: %w", src, err)
		}

		return nil
	}

	release, above := enterDir(info, n, ancestors)
	if above != nil {
		return n.cycle(src, above)
	}

	defer release()

	if err := n.dir(); err != nil {
		return err
	}

	entries, err := os.ReadDir(resolved)
	if err != nil {
		return fmt.Errorf("read dir %s: %w", resolved, err)
	}

	for _, e := range entries {
		c, ok := n.child(e.Name())
		if !ok {
			continue
		}

		if err := walkNode(filepath.Join(resolved, e.Name()), c, ancestors); err != nil {
			return err
		}
	}

	return n.leave(info, len(entries) == 0)
}

// resolveSymlink returns src, or its real target when src is a symlink, and ""
// for a dangling symlink. Nextflow stages inputs as symlinks, and link(2) does
// not follow them — hard-linking the symlink would leave a dangling link once
// the bundle is staged into another isolated task (AWS Batch + S3 /
// HealthOmics), where the original target is absent. A dangling symlink is
// left to the caller, which records it in a leaf's shape or leaves it out,
// rather than aborting the whole bundle.
func resolveSymlink(src string) (string, error) {
	lst, err := os.Lstat(src)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", src, err)
	}

	if lst.Mode()&os.ModeSymlink == 0 {
		return src, nil
	}

	if _, err := os.Stat(src); namesNothing(err) {
		return "", nil
	}

	resolved, err := filepath.EvalSymlinks(src)
	if err != nil {
		return "", fmt.Errorf("resolve symlink %s: %w", src, err)
	}

	return resolved, nil
}

// namesNothing reports whether err, a stat's, says its path names nothing:
// it is missing, runs through a file, or is a link that leads back to
// itself.
func namesNothing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP)
}

// dirID identifies a directory by (device, inode) — the same identity os.SameFile
// compares — so the walk detects a directory reached twice on one path
// regardless of the symlink route taken to it.
type dirID struct {
	dev, ino uint64
}

// enterDir records dir, which n visits, in ancestors for cycle detection. When
// dir was already on the recursion stack (a cycle), it returns the node that
// visits it there; the returned func pops dir on unwind.
func enterDir(dir os.FileInfo, n treeNode, ancestors map[dirID]treeNode) (func(), treeNode) {
	st, ok := dir.Sys().(*syscall.Stat_t)
	if !ok {
		return func() {}, nil
	}

	id := dirID{dev: st.Dev, ino: st.Ino}
	if seen, ok := ancestors[id]; ok {
		return func() {}, seen
	}

	ancestors[id] = n

	return func() { delete(ancestors, id) }, nil
}

// leadsBack reports whether src is a link whose copy at the path at, with
// the same target text, names the path top, as src leads to the dir top is
// the copy of.
func leadsBack(src, at, top string) (bool, error) {
	target, linked, err := readLink(src)
	if err != nil || !linked || filepath.IsAbs(target) {
		return false, err
	}

	return filepath.Join(filepath.Dir(at), target) == top, nil
}
