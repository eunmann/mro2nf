//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// assertParsesFast requires every script of the projects below parent to
// parse in SLL mode, the first of the two ANTLR modes Nextflow parses a
// script in. A valid script SLL refuses is parsed a second time, in the
// slower LL mode, at every launch: about 0.7 s of a small project's. Four
// forms the parser takes only in LL have crept in before, each with an SLL
// spelling: `x instanceof T ? a : b` ((x instanceof T) ? a : b), `path x,
// stageAs: s` (path(x, stageAs: s)), `path('x'), emit: x` (path('x', emit:
// x)), and a blank line before a workflow's emit: or publish:. A script no
// mode parses must be reported, or the check has no teeth.
func assertParsesFast(t *testing.T, parent string, projects []string) {
	t.Helper()

	guard := writeTestFile(t, filepath.Join(t.TempDir(), "guard.nf"), "workflow { if ( }\n")

	scripts := []string{guard, filepath.Join(parent, projects[0], "stage.nf")} // every project's stage.nf is the same
	for _, proj := range projects {
		modules, err := filepath.Glob(filepath.Join(parent, proj, "subworkflows", "*.nf"))
		if err != nil {
			t.Fatal(err)
		}

		scripts = append(append(scripts, filepath.Join(parent, proj, "main.nf")), modules...)
	}

	args := append([]string{"-cp", nextflowClassPath(t), filepath.Join(root, "test", "e2e", "SllParse.java")}, scripts...)

	out, err := exec.Command("java", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("SllParse.java, which runs Nextflow's script parser: %v\n%s", err, tail(out, runLogTailLines))
	}

	guarded := false

	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(line, guard+":") {
			guarded = true

			continue
		}

		t.Errorf("Nextflow parses this script twice, as its SLL mode stops at %s", strings.TrimSpace(line))
	}

	if !guarded {
		t.Errorf("SllParse.java reports no error for a script with a syntax error:\n%s", out)
	}
}

var classPathLine = regexp.MustCompile(`(?m)^\s*Class-path:\s*(\S+)$`)

// nextflowClassPath is the class path the installed Nextflow runs with.
func nextflowClassPath(t *testing.T) string {
	t.Helper()

	cmd := exec.Command("nextflow", "info", "-d")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "NXF_ANSI_LOG=false")

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("nextflow info -d: %v\n%s", err, out)
	}

	m := classPathLine.FindSubmatch(out)
	if m == nil {
		t.Fatalf("nextflow info -d names no class path:\n%s", out)
	}

	return string(m[1])
}
