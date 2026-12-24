package cg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPlanLooksForARelativeOutputWhereTheRunWasLaunched: a relative path
// that is an output is refused only when it names something in the launch dir,
// where mrp finds and publishes it; one that names nothing mrp publishes as
// null, as OUTS does.
func TestPlanLooksForARelativeOutputWhereTheRunWasLaunched(t *testing.T) {
	src := sourceOf(t, `filetype txt;
pipeline P(in txt f, out txt o,)
{
    return (o = self.f,)
}
call P(f = "rel/a.txt",)
`)

	launch := t.TempDir()
	in := ReadInPlace{Host: true, Launch: launch}

	if _, err := MakePlan(src, src.Invocation, nil, t.TempDir(), in); err != nil {
		t.Errorf("a path that names nothing: %v", err)
	}

	if err := os.Mkdir(filepath.Join(launch, "rel"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(launch, "rel", "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := MakePlan(src, src.Invocation, nil, t.TempDir(), in); !errors.Is(err, ErrEntryFile) {
		t.Errorf("a path that names a file: %v, want %v", err, ErrEntryFile)
	}
}

// TestPlanRefusesARelativePathThatIsAnOutput: with no launch dir to look
// in, PLAN refuses a relative entry file value a pipeline output names, which
// mrp would link into outs/ from its own working dir and OUTS could not find,
// whatever holds it, and in any form of call. The same text in an output that
// is no file, and a relative path only a stage reads, mrp passes as written,
// and so does the plan.
func TestPlanRefusesARelativePathThatIsAnOutput(t *testing.T) {
	const head = `filetype txt;
struct Pair(string s, txt f,)
stage USE(in txt f, out int n, src py "stages/use",)
`

	for name, tc := range map[string]struct {
		mro     string
		refused bool
	}{
		"an output": {`pipeline P(in txt f, out txt o,)
{
    return (o = self.f,)
}
call P(f = "rel/a.txt",)
`, true},
		"in a struct in an array": {`pipeline P(in txt f, out Pair[] o,)
{
    return (o = [{s: "x", f: self.f}],)
}
call P(f = "rel/a.txt",)
`, true},
		"in a map call": {`pipeline P(in txt f, out txt o,)
{
    return (o = self.f,)
}
map call P(f = split ["/abs/a.txt", "rel/a.txt"],)
`, true},
		"absolute": {`pipeline P(in txt f, out txt o,)
{
    return (o = self.f,)
}
call P(f = "/abs/a.txt",)
`, false},
		"no path": {`pipeline P(in txt f, out txt o,)
{
    return (o = self.f,)
}
call P(f = null,)
`, false},
		"read by a stage alone": {`pipeline P(in txt f, in string s, out int n, out string o,)
{
    call USE(f = self.f,)
    return (n = USE.n, o = self.s,)
}
call P(f = "rel/a.txt", s = "rel/a.txt",)
`, false},
	} {
		t.Run(name, func(t *testing.T) {
			src := sourceOf(t, head+tc.mro)

			_, err := MakePlan(src, src.Invocation, nil, t.TempDir(), ReadInPlace{Host: true})
			if !tc.refused {
				if err != nil {
					t.Fatal(err)
				}

				return
			}

			if !errors.Is(err, ErrEntryFile) || !strings.Contains(err.Error(), "entry input 'f'") || strings.Contains(err.Error(), "rel/a.txt") {
				t.Errorf("MakePlan = %v, want ErrEntryFile naming the input and not its value", err)
			}
		})
	}
}
