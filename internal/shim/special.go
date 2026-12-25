package shim

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	// errDevice reports a stage output that reaches a device other than the
	// null device: no bundle holds one, and a read of it may never end.
	errDevice = errors.New("is a device, which no other task can be given")
	// errSpecial reports a named pipe, a socket or a device where only its
	// bytes could be copied.
	errSpecial = errors.New("a named pipe, a socket or a device has no copy")
)

// nullMajor and nullMinor are the null device's number on Linux.
const nullMajor, nullMinor = 1, 3

// special reports whether the file info describes, a dir aside, is a named
// pipe, a socket or a device: nothing may open it to copy it, as a read of it
// may never end. The null device is none, as it reads as an empty file.
func special(info fs.FileInfo) bool {
	if info.Mode().IsRegular() {
		return false
	}

	st, ok := info.Sys().(*syscall.Stat_t)

	return !ok || info.Mode()&fs.ModeCharDevice == 0 || st.Rdev != unix.Mkdev(nullMajor, nullMinor)
}

// shapeSpecial is a named pipe or a socket the bundle does not hold, by its
// path and its mode, type bits included, as mknod(2) takes it.
type shapeSpecial struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
}

// special records the named pipe or socket src, which the copy leaves out,
// as the copy's path dst.
func (r *shapeRecorder) special(src, dst string, info fs.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&fs.ModeDevice != 0 {
		return fmt.Errorf("%s %w", src, errDevice)
	}

	rel, err := r.rel(dst)
	if err != nil {
		return err
	}

	r.shape.Special = append(r.shape.Special, shapeSpecial{Path: rel, Mode: st.Mode & (unix.S_IFMT | uint32(fs.ModePerm))})

	return nil
}

// restoreSpecial makes the named pipe or socket at at, unless at is one
// already, as when another reader of the same staged leaf restored it first.
func restoreSpecial(at string, mode uint32) error {
	err := unix.Mknod(at, mode, 0)
	if err == nil {
		return nil
	}

	if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("restore %s: %w", at, err)
	}

	info, err := os.Lstat(at)
	if err != nil {
		return fmt.Errorf("stat %s: %w", at, err)
	}

	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Mode&unix.S_IFMT != mode&unix.S_IFMT {
		return fmt.Errorf("%w: %s is %s, want the pipe or socket its stage made", errShapeMismatch, at, info.Mode().Type())
	}

	return nil
}
