package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLinter stands in for `go run golangci-lint`: it logs its last argument,
// rewrites every FIXME in p/ to FIXED as --fix would, and fails on a BAD.
const fakeLinter = `#!/usr/bin/env bash
echo "${@: -1}" >> "$LINT_LOG"
sed -i s/FIXME/FIXED/ p/*.go
if grep -q BAD p/*.go; then echo "p/a.go:1: bad"; exit 1; fi
`

type hookRepo struct {
	t        *testing.T
	dir, bin string
}

func newHookRepo(t *testing.T) hookRepo {
	t.Helper()

	for _, tool := range []string{"bash", "git", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on PATH", tool)
		}
	}

	r := hookRepo{t: t, dir: filepath.Join(t.TempDir(), "repo"), bin: t.TempDir()}
	if err := os.WriteFile(filepath.Join(r.bin, "go"), []byte(fakeLinter), 0o755); err != nil {
		t.Fatal(err)
	}

	r.write("p/a.go", "package p\n")
	r.git("init", "-q")
	r.git("add", "-A")
	r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "base")

	return r
}

func (r hookRepo) write(name, body string) {
	r.t.Helper()

	p := filepath.Join(r.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(body), 0o644)); err != nil {
		r.t.Fatal(err)
	}
}

func (r hookRepo) git(args ...string) string {
	r.t.Helper()

	out, err := exec.Command("git", append([]string{"-C", r.dir}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %q: %v\n%s", args, err, out)
	}

	return string(out)
}

// hook runs the pre-commit hook from cwd on a Bash tool call of command, and
// returns its exit code, its stderr and whether it linted.
func (r hookRepo) hook(cwd, command string) (int, string, bool) {
	r.t.Helper()

	script, err := filepath.Abs("../../.claude/hooks/pre-commit-lint.sh")
	if err != nil {
		r.t.Fatal(err)
	}

	input, err := json.Marshal(map[string]any{"cwd": cwd, "tool_input": map[string]string{"command": command}})
	if err != nil {
		r.t.Fatal(err)
	}

	log := filepath.Join(r.t.TempDir(), "lint.log")

	var stderr bytes.Buffer

	cmd := exec.Command("bash", script)
	cmd.Dir, cmd.Stdin, cmd.Stderr = cwd, bytes.NewReader(input), &stderr
	cmd.Env = append(os.Environ(), "PATH="+r.bin+":"+os.Getenv("PATH"), "LINT_LOG="+log)

	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		r.t.Fatal(err)
	}

	_, err = os.Stat(log)

	return cmd.ProcessState.ExitCode(), stderr.String(), err == nil
}

// TestLintHookFindsCommits: every form of git commit is linted in the
// repository it commits to, and a blocked one gets its reason on stderr, the
// stream a hook's caller reads.
func TestLintHookFindsCommits(t *testing.T) {
	const bad, clean = "package p // BAD\n", "package p\n\n"

	outside := t.TempDir()

	for name, c := range map[string]struct {
		command string
		staged  bool
		outside bool
		lints   bool
	}{
		"plain":          {command: "git commit -m x", staged: true, lints: true},
		"after_cd":       {command: "cd REPO && git commit -m x", staged: true, outside: true, lints: true},
		"quoted_cd":      {command: `cd "REPO" && git commit -m x`, staged: true, outside: true, lints: true},
		"dash_C":         {command: "git -C REPO commit -m x", staged: true, outside: true, lints: true},
		"config_option":  {command: "git -c user.name=t commit -m x", staged: true, lints: true},
		"second_line":    {command: "make lint\ngit commit -m x", staged: true, lints: true},
		"env_prefix":     {command: "GIT_EDITOR=true git commit --amend", staged: true, lints: true},
		"add_and_commit": {command: "git add . && git commit -m x", lints: true},
		"commit_all":     {command: "git commit -am x", lints: true},
		"nothing_staged": {command: "git commit --allow-empty -m x"},
		"other_command":  {command: "git log --oneline", staged: true},
	} {
		t.Run(name, func(t *testing.T) {
			for body, blocked := range map[string]bool{bad: true, clean: false} {
				r := newHookRepo(t)
				r.write("p/a.go", body)

				if c.staged {
					r.git("add", "-A")
				}

				cwd := r.dir
				if c.outside {
					cwd = outside
				}

				code, stderr, linted := r.hook(cwd, strings.ReplaceAll(c.command, "REPO", r.dir))
				if linted != c.lints {
					t.Errorf("%q linted %v, want %v", c.command, linted, c.lints)
				}

				want := 0
				if blocked && c.lints {
					want = 2
				}

				if code != want || (want == 2) != strings.Contains(stderr, "p/a.go:1: bad") {
					t.Errorf("%q on %q: exit %d, stderr %q; want exit %d with the finding only when blocked", c.command, body, code, stderr, want)
				}
			}
		})
	}
}

// TestLintHookRestagesFixes: a fix to a wholly staged file is staged; one to
// a partly staged file blocks the commit, and leaves the index alone.
func TestLintHookRestagesFixes(t *testing.T) {
	r := newHookRepo(t)
	r.write("p/a.go", "package p // FIXME\n")
	r.git("add", "-A")

	if code, stderr, _ := r.hook(r.dir, "git commit -m x"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}

	if got := r.git("show", ":p/a.go"); got != "package p // FIXED\n" {
		t.Errorf("staged %q, want the fix", got)
	}

	r.write("p/a.go", "package p // FIXME\n")
	r.git("add", "-A")
	r.write("p/a.go", "package p // FIXME\n\nvar unstaged int\n")

	code, stderr, _ := r.hook(r.dir, "git commit -m x")
	if code != 2 || !strings.Contains(stderr, "p/a.go") {
		t.Errorf("partly staged: exit %d, stderr %q; want 2, naming the file", code, stderr)
	}

	if got := r.git("show", ":p/a.go"); got != "package p // FIXME\n" {
		t.Errorf("partly staged: index became %q", got)
	}

	r = newHookRepo(t)
	r.write("p/new.go", "package p // FIXME\n")

	if code, stderr, linted := r.hook(r.dir, "git add p/a.go && git commit -m x"); code != 0 || !linted {
		t.Errorf("untracked: exit %d, linted %v: %s", code, linted, stderr)
	}

	if got := r.git("diff", "--cached", "--name-only"); got != "" {
		t.Errorf("untracked: the hook staged %q, which the command does not", got)
	}
}
