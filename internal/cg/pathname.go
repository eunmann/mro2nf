package cg

import (
	"crypto/sha256"
	"encoding/hex"
)

// maxPathName is the longest name, in bytes, a file may have on Linux
// (NAME_MAX).
const maxPathName = 255

// hashBytes of a shortened name's hash leave it room for a stage's fqid, of
// at most 222 bytes, and someMembers: the driver finds a root's elements by
// that start (stage.nf's rootItem), whatever members follow.
const hashBytes = 14

// PathName is name, made of a .mro's identifiers, as the name of a dir: name
// itself where a file system takes it, or its start and a hash of all of it.
// It depends on name alone, so no other call of the pipeline changes it, and
// the hash follows a "-", which no identifier holds, so no name that fits is
// another's shortened one. Martian bounds a stage's fqid
// (syntax/resolve.go:191), but not an output's name, nor two fqids together.
func PathName(name string) string {
	if len(name) <= maxPathName {
		return name
	}

	sum := sha256.Sum256([]byte(name))
	hash := "-" + hex.EncodeToString(sum[:hashBytes])

	return name[:maxPathName-len(hash)] + hash
}
