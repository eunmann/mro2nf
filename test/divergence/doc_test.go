package divergence

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	divergencesDoc  = "../../docs/divergences.md"
	featureCoverage = "../../docs/feature-coverage.md"
)

// TestDivergencesDocIsCurrent fails when the checked-in divergence table of
// docs/divergences.md is not what the allowlist renders.
func TestDivergencesDocIsCurrent(t *testing.T) {
	allow, err := Load(checkedIn)
	if err != nil {
		t.Fatal(err)
	}

	doc, err := os.ReadFile(divergencesDoc)
	if err != nil {
		t.Fatal(err)
	}

	want, err := Splice(string(doc), Markdown(allow))
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff(want, string(doc)); diff != "" {
		t.Errorf("docs/divergences.md's divergence table is stale; run make docs-divergences (-want +got):\n%s", diff)
	}
}

// TestWarningsAreGenerated fails on a ⚠️ table row written by hand outside
// the generated section, in the feature coverage or the divergences doc.
func TestWarningsAreGenerated(t *testing.T) {
	for _, path := range []string{featureCoverage, divergencesDoc} {
		doc, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		before, rest, _ := strings.Cut(string(doc), BeginMarker)
		_, after, _ := strings.Cut(rest, EndMarker)

		for line := range strings.Lines(before + after) {
			if strings.HasPrefix(line, "|") && strings.Contains(line, "⚠️") {
				t.Errorf("%s: hand-written ⚠️ row; make it an allowlist entry: %s", path, strings.TrimSpace(line))
			}
		}
	}
}

func TestMarkdown(t *testing.T) {
	const ok = `"summary": "s | t", "justification": "j", "evidence": ["TestX", "TestY/sub"]`

	allow, err := Parse([]byte(`{"divergences": [
		{"id": "how", "kind": "mechanism", "feature": "f | f", ` + ok + `},
		{"id": "nf-fails", "kind": "outcome", "feature": "g", "issue": 9, ` + ok + `, "outcome": {"failed": true}},
		{"id": "b-paths", "kind": "published-tree", "feature": "h", "issue": 4, ` + ok + `, "comparator": {"rule": "outs-json-strip-outs-prefix", "fixtures": ["fx", "fy"]}},
		{"id": "c-stage", "kind": "outcome", "feature": "e", ` + ok + `, "comparator": {"rule": "compare-failure-stage-and-kind"}},
		{"id": "a-key", "kind": "abi", "feature": "i", ` + ok + `, "abi": {"fixtures": ["fx"], "file": "_args", "rule": "ignore-key", "key": "k"}}]}`))
	if err != nil {
		t.Fatal(err)
	}

	const tests = "\n\nTests: `TestX`, `TestY/sub`.\n"

	want := "| Feature | Status | Divergence |\n|---|---|---|\n" +
		"| i | ⚠️ abi, permanent | [`a-key`](#a-key) |\n" +
		"| h | ⚠️ published-tree, #4 | [`b-paths`](#b-paths) |\n" +
		"| e | ⚠️ outcome, permanent | [`c-stage`](#c-stage) |\n" +
		"| g | ⚠️ outcome, #9 | [`nf-fails`](#nf-fails) |\n" +
		"| f \\| f | ⚠️ mechanism, permanent | [`how`](#how) |\n" +
		"\n### `a-key`\n\ns | t\n\nj Scoped to `fx`." + tests +
		"\n### `b-paths`\n\ns | t\n\nj Scoped to `fx`, `fy`." + tests +
		"\n### `c-stage`\n\ns | t\n\nj" + tests +
		"\n### `nf-fails`\n\ns | t\n\nj" + tests +
		"\n### `how`\n\ns | t\n\nj" + tests

	if diff := cmp.Diff(want, Markdown(allow)); diff != "" {
		t.Errorf("Markdown (-want +got):\n%s", diff)
	}
}

func TestSplice(t *testing.T) {
	doc := "intro\n" + BeginMarker + "\nold\n" + EndMarker + "\noutro\n"

	got, err := Splice(doc, "new\n")
	if err != nil {
		t.Fatal(err)
	}

	if want := "intro\n" + BeginMarker + "\nnew\n" + EndMarker + "\noutro\n"; got != want {
		t.Errorf("Splice = %q, want %q", got, want)
	}

	for name, bad := range map[string]string{
		"no markers":   "intro\n",
		"no end":       BeginMarker + "\nold\n",
		"end first":    EndMarker + "\n" + BeginMarker + "\n",
		"two sections": doc + doc,
	} {
		if _, err := Splice(bad, "new\n"); !errors.Is(err, ErrNoSection) {
			t.Errorf("%s: err = %v, want ErrNoSection", name, err)
		}
	}
}

// TestWriteDoc checks the generator rewrites only the generated section and
// keeps the document's mode.
func TestWriteDoc(t *testing.T) {
	dir := t.TempDir()
	allowPath := filepath.Join(dir, "divergences.json")
	docPath := filepath.Join(dir, "doc.md")

	const allowDoc = `{"divergences": [{"id": "how", "kind": "mechanism", "feature": "f", "summary": "s",
		"justification": "j", "evidence": ["TestX"]}]}`
	if err := os.WriteFile(allowPath, []byte(allowDoc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(docPath, []byte("intro\n"+BeginMarker+"\nold\n"+EndMarker+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}

	if err := WriteDoc(allowPath, docPath); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}

	allow, err := Parse([]byte(allowDoc))
	if err != nil {
		t.Fatal(err)
	}

	if want := "intro\n" + BeginMarker + "\n" + Markdown(allow) + EndMarker + "\n"; string(got) != want {
		t.Errorf("doc = %q, want %q", got, want)
	}

	if info, err := os.Stat(docPath); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("doc mode = %v (err %v), want 0640", info.Mode().Perm(), err)
	}

	if err := WriteDoc(allowPath, filepath.Join(dir, "missing.md")); err == nil {
		t.Error("WriteDoc of a missing doc succeeded")
	}
}

func TestParseRejectsHTMLInText(t *testing.T) {
	for _, summary := range []string{"see <ps>/outs", "an `unclosed span"} {
		doc := `{"divergences": [{"id": "a", "kind": "mechanism", "feature": "f", "summary": "` + summary +
			`", "justification": "j", "evidence": ["TestX"]}]}`
		if _, err := Parse([]byte(doc)); !errors.Is(err, ErrInvalid) {
			t.Errorf("summary %q: err = %v, want ErrInvalid", summary, err)
		}
	}

	if _, err := Parse([]byte(`{"divergences": [{"id": "a", "kind": "mechanism", "feature": "f",
		"summary": "see ` + "`<ps>/outs`" + `", "justification": "j", "evidence": ["TestX"]}]}`)); err != nil {
		t.Errorf("a < inside a code span: %v", err)
	}
}
