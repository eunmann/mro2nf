package cg

import (
	"strings"
	"testing"
)

// TestPathName: a name a file system takes is kept, so no project's names
// change, and a longer one is shortened to one it takes, apart from every
// other name's.
func TestPathName(t *testing.T) {
	fits := strings.Repeat("a", 255)
	if got := PathName(fits); got != fits {
		t.Errorf("PathName of 255 bytes = %q, want it kept", got)
	}

	long := PathName(fits + "b")
	if len(long) != 255 || !strings.HasPrefix(long, "aaaa") {
		t.Errorf("PathName of 256 bytes = %q (%d bytes), want its start and a hash in 255", long, len(long))
	}

	if other := PathName(fits + "c"); other == long {
		t.Errorf("two names that differ past the limit are both %q", long)
	}
}

// TestPartnerDirFits: the dir of partner elements, named by two stages and an
// output, fits where each fqid is as long as Martian lets it be.
func TestPartnerDirFits(t *testing.T) {
	root, node := strings.Repeat("R", 222), strings.Repeat("N", 222)

	if got := PartnerDir(root, node, "xs", 0); len(got) > 255 {
		t.Errorf("PartnerDir is %d bytes, want at most 255", len(got))
	}

	if PartnerDir(root, node, "xs", 0) == PartnerDir(root, node, "ys", 0) {
		t.Error("the partner dirs of two outputs are one")
	}

	if got, want := PartnerDir("P.R", "P.N", "xs", 0), "P.R@P.N.xs"; got != want {
		t.Errorf("PartnerDir = %q, want %q", got, want)
	}
}
