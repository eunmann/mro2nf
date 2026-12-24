package cg

import "testing"

// TestIndexAnswersForItsMode: an array index has no key and a map key no
// position.
func TestIndexAnswersForItsMode(t *testing.T) {
	if ArrayIndex(3).MapKey() != "" || MapKey("k").ArrayIndex() != -1 {
		t.Error("an index answers for the other mode")
	}
}
