//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestEntryFileGlobCharName checks an entry file override Nextflow stages,
// such as a file: URI, whose name holds a character bash would expand fails
// the run at PLAN, before any stage task stages it, naming the input and the
// character (#276). Nextflow's stage-in script leaves the source path
// unquoted on 26.04, so `s[1].txt` beside `s1.txt` would otherwise
// stage s1.txt silently, and a brace would be expanded; file(x, glob: false)
// keeps only the head node from globbing. A head-node path, which every task
// reads in place, no task stages, so it reaches the stage as given, as under
// mrp (#543): the stage reads s[1].txt, not s1.txt.
func TestEntryFileGlobCharName(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java")

	t.Run("in_place", func(t *testing.T) {
		t.Parallel()

		proj, dir := transpile(t, "entry_file"), t.TempDir()
		writeTestFile(t, filepath.Join(dir, "s[1].txt"), "10\n")
		writeTestFile(t, filepath.Join(dir, "s1.txt"), "999\n")
		writeParams(t, proj, map[string]any{"reads": filepath.Join(dir, "s[1].txt")})

		if err := runNextflow(t, proj, "-params-file", "params.json"); err != nil {
			t.Fatal(err)
		}

		var got, want any

		readJSON(t, filepath.Join(proj, "results", "pipeline_outs.json"), &got)

		if err := decodeJSONNumber([]byte(`{"total": 20.0}`), &want); err != nil {
			t.Fatal(err)
		}

		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("pipeline outs (-want +got):\n%s", d)
		}
	})

	cases := []struct {
		name, fixture, stage string
		params               func(t *testing.T, dir string) any
		want                 string
	}{
		{"glob_beside_match", "entry_file", "COUNT_MAIN", func(t *testing.T, dir string) any {
			t.Helper()
			writeTestFile(t, filepath.Join(dir, "s[1].txt"), "10\n")
			writeTestFile(t, filepath.Join(dir, "s1.txt"), "999\n")

			return map[string]string{"reads": "file://" + filepath.Join(dir, "s[1].txt")}
		}, "entry input 'reads': the path contains '['"},
		{"brace_in_array", "entry_filearr", "COUNTARR_MAIN", func(_ *testing.T, dir string) any {
			return map[string][]string{"reads": {"file://" + filepath.Join(dir, "a.txt"), "file://" + filepath.Join(dir, "t{a,b}.txt")}}
		}, "entry input 'reads': the path contains '{'"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			proj := transpile(t, tc.fixture)
			dir := t.TempDir()

			params, err := json.Marshal(tc.params(t, dir))
			if err != nil {
				t.Fatalf("marshal params: %v", err)
			}

			writeTestFile(t, filepath.Join(proj, "params.json"), string(params))

			if err := runNextflowAllowingFailedAttempts(t, proj, "-params-file", "params.json"); err == nil {
				t.Fatal("an override naming a file Nextflow would mis-stage must fail the run")
			}

			runLog := readRunLog(t, proj)

			for _, want := range []string{tc.want, "Nextflow staging limitation, see mro2nf's docs/usage.md#file-names-nextflow-cannot-stage"} {
				if !strings.Contains(runLog, want) {
					t.Errorf("run log does not report %q:\n%s", want, runLog)
				}
			}

			if strings.Contains(runLog, tc.stage) {
				t.Errorf("%s ran; the override must be refused before any stage task stages it:\n%s", tc.stage, runLog)
			}
		})
	}
}

// TestEntryFileRemoteURL checks an http:// file override is refused at PLAN,
// before the driver hands it to file(), which would GET any URL, the cloud
// metadata endpoint included (#330). With the mro2nf_allow_remote_inputs
// opt-in the same override is fetched, staged into the task that reads it,
// and reaches the stage.
func TestEntryFileRemoteURL(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java")

	fixtureDir := filepath.Join(root, "testdata", "entry_file")

	content, err := os.ReadFile(filepath.Join(fixtureDir, "input", "override.txt"))
	if err != nil {
		t.Fatalf("read override input: %v", err)
	}

	t.Run("rejected", func(t *testing.T) {
		t.Parallel()

		proj, hits := remoteReadsProject(t, content)

		if err := runNextflowAllowingFailedAttempts(t, proj, "-params-file", "params.json"); err == nil {
			t.Fatal("an http:// file override must fail the run")
		}

		if want := "entry input 'reads': scheme 'http' is not allowed"; !strings.Contains(readRunLog(t, proj), want) {
			t.Errorf("run log does not report %q:\n%s", want, readRunLog(t, proj))
		}

		if n := hits.Load(); n != 0 {
			t.Errorf("the rejected URL was fetched %d time(s)", n)
		}
	})

	t.Run("opted_in", func(t *testing.T) {
		t.Parallel()

		proj, hits := remoteReadsProject(t, content)

		if err := runNextflow(t, proj, "-params-file", "params.json", "--mro2nf_allow_remote_inputs", "true"); err != nil {
			t.Fatal(err)
		}

		goldenJSON(t, "entry_file",
			filepath.Join(proj, "results", "pipeline_outs.json"),
			filepath.Join(fixtureDir, "expected", "ep_override_outs.json"))

		if hits.Load() == 0 {
			t.Error("the opted-in URL was never fetched")
		}
	})
}

// stagedEntry matches, in a .command.run, a line copying one entry file in.
var stagedEntry = regexp.MustCompile(`(?m)\bcp .* entry/\d+/(\S+)$`)

// TestEntryFilesOfPartlyFedForks: of a map call within one over a literal of
// a stage's collection and an entry input (entry_mixed), a fork the input
// fixes stages its own file of it and the one every fork reads, and a fork
// the stage fixes that one alone, each in a scratch dir its inputs are copied
// into, on a run whose tasks read no head-node path in place.
func TestEntryFilesOfPartlyFedForks(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java")

	proj, dir := transpile(t, "entry_mixed"), t.TempDir()
	writeCloudConfig(t, proj)

	path := func(name string) string {
		p := filepath.Join(dir, name+".txt")
		writeTestFile(t, p, name)

		return p
	}

	writeParams(t, proj, map[string]any{"xs": []string{path("x0"), path("x1"), path("x2")}, "ref": path("ref")})

	if err := runNextflow(t, proj, "-c", "cloud.config", "-params-file", "params.json", "--mro2nf_host_in_place", "false", "-with-trace", "trace.txt"); err != nil {
		t.Fatal(err)
	}

	var outs map[string][][]string

	readJSON(t, filepath.Join(proj, "results", "pipeline_outs.json"), &outs)

	if d := cmp.Diff(map[string][][]string{"ss": {{"l2_0+ref", "l2_1+ref"}, {"x0+ref", "x1+ref", "x2+ref"}}}, outs); d != "" {
		t.Errorf("pipeline outs (-want +got):\n%s", d)
	}

	var staged []string

	for proc, dirs := range taskDirs(t, proj) {
		if !strings.HasSuffix(proc, "TWO_MAIN") {
			continue
		}

		for _, d := range dirs {
			var names []string
			for _, m := range stagedEntry.FindAllStringSubmatch(commandRun(t, d), -1) {
				names = append(names, m[1])
			}

			slices.Sort(names)

			staged = append(staged, strings.Join(names, " "))
		}
	}

	slices.Sort(staged)

	if d := cmp.Diff([]string{"ref.txt", "ref.txt", "ref.txt x0.txt", "ref.txt x1.txt", "ref.txt x2.txt"}, staged); d != "" {
		t.Errorf("entry files staged per TWO task (-want +got):\n%s", d)
	}
}

// remoteReadsProject transpiles entry_file with a params.json overriding reads
// with the URL of a local http server that serves body, and returns the
// project dir and the server's request count.
func remoteReadsProject(t *testing.T, body []byte) (string, *atomic.Int32) {
	t.Helper()

	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)

		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	proj := transpile(t, "entry_file")
	writeTestFile(t, filepath.Join(proj, "params.json"), `{"reads": "`+srv.URL+`/override.txt"}`)

	return proj, &hits
}

func readRunLog(t *testing.T, proj string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(proj, "run.log"))
	if err != nil {
		t.Fatalf("read run.log: %v", err)
	}

	return string(raw)
}
