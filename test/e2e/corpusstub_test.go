//go:build e2e

package e2e

// The corpus stub differential (#654): every corpus invocation Martian
// accepts (test/corpus) runs under mrp and under mro2nf + Nextflow with its
// topology verbatim and every stage's code the generative differential's
// stub (gen.WriteStubFixture), under a few stub seeds, which draw different
// disabled branches and split widths. Each run faces TestGenDiff's checks:
// at its literal and its witness invocation, the published outputs, the
// stage ABI, the stage tasks against mrp's jobs and, where either run fails,
// the run outcome, with every allowlist rule applied as to a generated
// program. A divergence's fixture is kept beside the run's logs under
// artifacts/e2e/.
//
// Environment:
//
//	CORPUS_SEEDS   stub seeds per invocation, 1 to n (default 2).
//	MRO2NF_CORPUS  an MROPATH whose pipelines run beside the vendored
//	               corpus (test/corpus), as make test-corpus sets it.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/eunmann/mro2nf/test/corpus"
	"github.com/eunmann/mro2nf/test/gen"
)

// TestCorpusStubDiff runs every corpus invocation Martian accepts, its
// stages stubbed, under mrp and mro2nf and fails on any divergence, and when
// too few of the runs were compared (comparisons).
func TestCorpusStubDiff(t *testing.T) {
	t.Parallel()

	requireTools(t, "nextflow", "java", "python3")

	env := loadGenEnv(t)
	seeds := envInt(t, "CORPUS_SEEDS", 2)

	srcs, err := corpus.Sources(filepath.Join(root, "testdata", "corpus"))
	if err != nil {
		t.Fatal(err)
	}

	entries, err := corpus.Load(t.TempDir(), srcs)
	if err != nil {
		t.Fatal(err)
	}

	var done comparisons

	t.Cleanup(func() { done.check(t) })

	for _, e := range corpus.Accepted(entries) {
		t.Run(corpus.Slug(e.Name), func(t *testing.T) {
			t.Parallel()
			shardSkip(t)

			for seed := range uint64(seeds) {
				t.Run("seed"+strconv.FormatUint(seed+1, 10), func(t *testing.T) {
					t.Parallel()
					done.run(func() { runCorpusStub(t, env, e, seed+1) })
				})
			}
		})
	}
}

// emptyStandInEntry is the entry whose strs output shows a known mro2nf bug:
// a string output bound to a file names, in pipeline_outs.json, the empty
// stand-in OUTS stages for the file (shim.ExpandSkeleton), where mrp names
// the file itself.
const emptyStandInEntry = "martian/martian/core/testdata/struct_pipeline.mro"

// emptyStandInDiff matches the difference of that bug alone, one file's
// content, an empty file's in mro2nf, and captures the names of both.
var emptyStandInDiff = regexp.MustCompile(`^[^\n]*\n[^-+]*-[^\n]*"<unpublished> file:[0-9a-f]{64}:([^"\n]+)"\n` +
	`\s*\+[^\n]*"<unpublished> file:` + emptySHA256 + `:([^"\n]+)"\n[^-+]*$`)

// emptySHA256 is the SHA-256 of no bytes.
const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// withoutEmptyStandIn is findings less emptyStandInEntry's known ones, and
// fails when there are none, so that the exception goes with the bug.
func withoutEmptyStandIn(t *testing.T, findings []genFinding) []genFinding {
	t.Helper()

	other := slices.DeleteFunc(slices.Clone(findings), func(f genFinding) bool {
		m := emptyStandInDiff.FindStringSubmatch(f.detail)

		return f.key == "outs:strs" && m != nil && m[1] == m[2]
	})

	if len(other) == len(findings) {
		t.Errorf("%s no longer names an empty stand-in in its strs output; delete emptyStandInEntry", emptyStandInEntry)
	}

	return other
}

// runCorpusStub runs the stub fixture of the corpus entry e under seed.
func runCorpusStub(t *testing.T, env genEnv, e corpus.Entry, seed uint64) {
	t.Helper()

	work := t.TempDir()
	dir := filepath.Join(work, "fixture")

	if err := gen.WriteStubFixture(dir, e.Mro, e.MroPath, seed); err != nil {
		t.Fatal(err)
	}

	v, err := evalGenInvocations(t, env, dir, work)
	if err != nil {
		t.Fatal(err)
	}

	for _, n := range v.notes {
		t.Log(n)
	}

	if e.Name == emptyStandInEntry && v.skip == "" {
		v.findings = withoutEmptyStandIn(t, v.findings)
	}

	switch {
	case v.skip != "":
		t.Skipf("%s seed %d is no test: %s", e.Name, seed, v.skip)
	case len(v.findings) > 0:
		repro, err := keepCorpusStubRepro(t.Name(), work, v)
		if err != nil {
			t.Fatal(err)
		}

		t.Errorf("%s seed %d diverges from mrp (repro %s):\n%s", e.Name, seed, repro, v)
	}
}

// keepCorpusStubRepro copies the fixture in work that reproduces v's
// findings, its witness invocation's when only that one diverged, beside
// the run logs of the test named test in the artifacts dir
// (keepRunLogsOnFailure), with the findings in divergence.txt, and returns
// the copy's dir.
func keepCorpusStubRepro(test, work string, v genVerdict) (string, error) {
	src := filepath.Join(work, "fixture")
	if v.atWitness() {
		src = filepath.Join(work, "witness", "fixture")
	}

	dir := filepath.Join(rootPath(envOr("E2E_ARTIFACTS", e2eArtifactsDefault)), artifactPath(test), "fixture")

	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("clear %s: %w", dir, err)
	}

	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		return "", fmt.Errorf("keep repro: %w", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "divergence.txt"), []byte(v.String()), 0o644); err != nil {
		return "", fmt.Errorf("write divergence report: %w", err)
	}

	return dir, removePycache(dir)
}
