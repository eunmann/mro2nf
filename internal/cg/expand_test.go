package cg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// expandMRO is an entry whose call and declarations name environment
// variables, one inside a number and one undefined, over an include that
// names one too.
const expandMRO = `@include "sub.mro"

stage ECHO(
    in  string s,
    in  string t,
    in  int    n,
    out string e,
    src py     "stages/$MRO2NF_T_STAGE",
)

# costs $MRO2NF_T_DIR
pipeline P(
    in  string s,
    in  string t,
    in  int    n,
    out string e,
    out string inc,
)
{
    call ECHO(
        s = self.s,
        t = self.t,
        n = self.n,
    )

    call SUB(
        s = "$MRO2NF_T_DIR",
    )

    return (
        e   = ECHO.e,
        inc = SUB.e,
    )
}

call P(
    s = "$MRO2NF_T_DIR/${MRO2NF_T_DIR}",
    t = "a${MRO2NF_T_UNDEFINED}b",
    n = 1$MRO2NF_T_N,
)
`

// expandSubMRO is the file expandMRO includes.
const expandSubMRO = `stage SUB(
    in  string s,
    out string e,
    src py     "stages/$MRO2NF_T_STAGE",
)
`

// TestEntryExpandsTheEnvironment: the entry's environment variables expand
// at transpile as mrp expands an invocation's (core/runtime.go
// InvokePipeline): everywhere in the file, an undefined one to nothing, a
// value holding a $ no further, and none in an included file. PLAN,
// compiling the project's copy, and a task, compiling the run's call over
// the original file, read the transpile's values whatever their own
// environment holds.
func TestEntryExpandsTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pipeline.mro")

	for name, src := range map[string]string{path: expandMRO, filepath.Join(dir, "sub.mro"): expandSubMRO} {
		if err := os.WriteFile(name, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("MRO2NF_T_DIR", "/real/$HOME")
	t.Setenv("MRO2NF_T_STAGE", "echo")
	t.Setenv("MRO2NF_T_N", "2")

	src, err := ReadEntry(path, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("MRO2NF_T_DIR", "/other")
	t.Setenv("MRO2NF_T_STAGE", "other")
	t.Setenv("MRO2NF_T_N", "")

	copied := filepath.Join(t.TempDir(), "pipeline.mro")

	for name, text := range map[string]string{copied: src.Text, filepath.Join(filepath.Dir(copied), "sub.mro"): expandSubMRO} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	planned, err := ReadSource(copied, nil)
	if err != nil {
		t.Fatalf("PLAN reads the project's copy: %v", err)
	}

	p, err := MakePlan(planned, planned.Invocation, nil, t.TempDir(), ReadInPlace{Host: true})
	if err != nil {
		t.Fatal(err)
	}

	g, err := Load(path, p.Call, nil)
	if err != nil {
		t.Fatalf("a task loads the original file: %v", err)
	}

	inv, err := g.Invocation()
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}
	for k, v := range inv.Args {
		got[k] = string(v)
	}

	if d := cmp.Diff(map[string]string{"s": `"/real/$HOME//real/$HOME"`, "t": `"ab"`, "n": "12"}, got); d != "" {
		t.Errorf("a task's entry values (-mrp +got):\n%s", d)
	}

	for node, want := range map[string]string{"P.ECHO": "stages/echo", "P.SUB": "stages/$MRO2NF_T_STAGE"} {
		s, err := g.decl(node)
		if err != nil {
			t.Fatal(err)
		}

		if s.Src.Path != want {
			t.Errorf("%s runs %s, want %s", node, s.Src.Path, want)
		}
	}
}

// TestEntryWithoutVariablesIsUnchanged: an entry that names no environment
// variable is copied byte for byte, and the run's call holds the call alone.
func TestEntryWithoutVariablesIsUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipeline.mro")
	if err := os.WriteFile(path, []byte(entryFanMRO), 0o644); err != nil {
		t.Fatal(err)
	}

	src, err := ReadEntry(path, nil)
	if err != nil {
		t.Fatal(err)
	}

	if d := cmp.Diff(entryFanMRO, src.Text); d != "" {
		t.Errorf("entry text (-file +source):\n%s", d)
	}

	p, err := MakePlan(src, src.Invocation, nil, t.TempDir(), ReadInPlace{Host: true})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(p.Call, "call FAN(") {
		t.Errorf("the run's call holds more than the call:\n%s", p.Call)
	}
}
