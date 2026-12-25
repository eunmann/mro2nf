package shim

import (
	"errors"
	"fmt"
	"path/filepath"
)

var (
	// errRelativeMount reports a mount root that is not an absolute path.
	errRelativeMount = errors.New("the S3 mount root must be an absolute path")
	// errInputRoot reports a dir no input root may be.
	errInputRoot = errors.New("an input root must be an absolute path below /")
)

// Mount is the root of a read-only filesystem every task of a run sees at
// the same path, one of the run's Roots: the S3 mount, under which Mountpoint
// for S3 shows each input bucket on each instance, <mount>/<bucket>, or an
// input root (ParseInputRoots). The zero Mount holds nothing.
type Mount string

// ParseMount is the mount rooted at root, "" for none.
func ParseMount(root string) (Mount, error) {
	if root != "" && !filepath.IsAbs(root) {
		return "", fmt.Errorf("%w: %q", errRelativeMount, root)
	}

	return Mount(root), nil
}

// ParseInputRoots are the read-only dirs list names, as a PATH lists dirs,
// each of which every task sees at the same path. A list naming "/", a
// relative dir or an empty one is refused: a root says every file below it
// may leave its task by its path alone.
func ParseInputRoots(list string) ([]Mount, error) {
	if list == "" {
		return nil, nil
	}

	var out []Mount

	for _, dir := range filepath.SplitList(list) {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) == string(filepath.Separator) {
			return nil, fmt.Errorf("%w: %q in %q", errInputRoot, dir, list)
		}

		out = append(out, Mount(filepath.Clean(dir)))
	}

	return out, nil
}

// Holds reports whether the absolute path p, cleaned, is the mount root or
// lies under it.
func (m Mount) Holds(p string) bool {
	return m != "" && filepath.IsAbs(p) && within(filepath.Clean(p), string(m))
}
