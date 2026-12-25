package shim

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// watch is what the files of a task's own copies of its inputs were before
// its job ran, and the paths the job changed. A stage may write to an input
// it was given; what it returns is then the changed file, which the
// producer's bundle holds only where the task staged that bundle by a link.
type watch struct {
	roots   []string
	before  map[string]fs.FileInfo
	changed map[string]bool
}

// Watch is s recording the files the task holds itself, before its job
// runs: those of each item it staged as a copy, and those in the dirs own,
// the links LinkLeaves made in the args and the entry files the task staged.
// An item staged by a link is the producer's own, so a change to it is one
// to the file a reference names, as under mrp.
func (s Staged) Watch(own ...string) (Staged, error) {
	w := &watch{}
	dirs := s.absDirs()

	for _, dir := range own {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return Staged{}, fmt.Errorf("watch %s: %w", dir, err)
		}

		dirs = append(dirs, abs)
	}

	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
			continue
		}

		if err != nil {
			return Staged{}, fmt.Errorf("watch %s: %w", dir, err)
		}

		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return Staged{}, fmt.Errorf("watch %s: %w", dir, err)
		}

		w.roots = append(w.roots, root)
	}

	before, err := w.files()
	if err != nil {
		return Staged{}, err
	}

	w.before = before
	s.watch = w

	return s, nil
}

func (s Staged) absDirs() []string {
	out := make([]string, len(s.dirs))
	for i, d := range s.dirs {
		out[i] = d.abs
	}

	return out
}

// Settle finds what the job changed of the files Watch recorded, before the
// task writes any bundle.
func (s Staged) Settle() error {
	if s.watch == nil {
		return nil
	}

	after, err := s.watch.files()
	if err != nil {
		return err
	}

	s.watch.changed = map[string]bool{}

	for p, now := range after {
		if was, ok := s.watch.before[p]; !ok || !sameContent(was, now) {
			s.watch.change(p)
		}
	}

	for p := range s.watch.before {
		if _, ok := after[p]; !ok {
			s.watch.change(p)
		}
	}

	return nil
}

// sameContent reports whether was and now describe one file no write
// touched.
func sameContent(was, now fs.FileInfo) bool {
	return os.SameFile(was, now) && was.Mode().Type() == now.Mode().Type() &&
		was.Size() == now.Size() && was.ModTime().Equal(now.ModTime())
}

// change records p as changed, and each dir above it, whose tree it is in.
func (w *watch) change(p string) {
	for !w.changed[p] {
		w.changed[p] = true
		p = filepath.Dir(p)
	}
}

// files are the files and links below the watched roots, by path. A link is
// itself, not what it reaches.
func (w *watch) files() (map[string]fs.FileInfo, error) {
	out := map[string]fs.FileInfo{}

	for _, root := range w.roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			// A dir the stage made unreadable holds no file it can return.
			if errors.Is(err, fs.ErrPermission) {
				return nil
			}

			if err != nil || d.IsDir() {
				return err
			}

			info, err := d.Info()
			if err != nil {
				return fmt.Errorf("stat %s: %w", p, err)
			}

			out[p] = info

			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("watch staged files: %w", err)
		}
	}

	return out, nil
}

// changedByJob reports whether the job changed the file or tree at the
// absolute path abs, one the task holds itself, or the one it links to, as
// the args link the task's own copy of an entry file.
func (s Staged) changedByJob(abs string) (bool, error) {
	if s.watch == nil || len(s.watch.changed) == 0 {
		return false, nil
	}

	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return false, fmt.Errorf("resolve %s: %w", abs, err)
	}

	if s.watch.changed[filepath.Join(dir, filepath.Base(abs))] {
		return true, nil
	}

	target, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false, fmt.Errorf("resolve %s: %w", abs, err)
	}

	return s.watch.changed[target], nil
}
