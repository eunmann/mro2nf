package cg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// entryFanMRO maps USE over an entry file array, beside a broadcast
// reference file, and runs SUM on USE's outs and a relative file value.
const entryFanMRO = `filetype txt;

stage USE(
    in  txt f,
    in  txt ref,
    out int n,
    src py  "stages/use",
)

stage SUM(
    in  int[] ns,
    in  txt   rel,
    out int   total,
    src py    "stages/sum",
)

pipeline FAN(
    in  txt[] fs,
    in  txt   ref,
    in  txt   rel,
    out int   total,
)
{
    map call USE(
        f   = split self.fs,
        ref = self.ref,
    )

    call SUM(
        ns  = USE.n,
        rel = self.rel,
    )

    return (
        total = SUM.total,
    )
}

call FAN(
    fs  = ["/data/a.txt", "s3://bucket/b.txt", "/data/a.txt"],
    ref = "/ref/genome.txt",
    rel = "input/rel.txt",
)
`

// planOf plans the invocation mro holds as the local profile does, reading
// head-node paths in place.
func planOf(t *testing.T, mro string) Plan {
	t.Helper()

	return planUnder(t, mro, ReadInPlace{Host: true})
}

// planUnder plans the invocation mro holds with its s3:// entry file values
// under in's mount, as mre plan plans a run.
func planUnder(t *testing.T, mro string, in ReadInPlace) Plan {
	t.Helper()

	src := sourceOf(t, mro)

	inv, err := MountEntryValues(src, src.Invocation, nil, in.Mount)
	if err != nil {
		t.Fatal(err)
	}

	p, err := MakePlan(src, inv, nil, t.TempDir(), in)
	if err != nil {
		t.Fatal(err)
	}

	return p
}

func sourceOf(t *testing.T, mro string) Source {
	t.Helper()

	path := filepath.Join(t.TempDir(), "pipeline.mro")
	if err := os.WriteFile(path, []byte(mro), 0o644); err != nil {
		t.Fatal(err)
	}

	src, err := ReadSource(path, nil)
	if err != nil {
		t.Fatal(err)
	}

	return src
}

// TestPlanStagesEachForksOwnEntryFiles: the run's entry file values are its
// absolute paths and URIs, each once, in type-walk order, and a relative
// path reaches the stage as given; each USE fork stages its own element of
// the mapped array and the broadcast reference, never the other forks'
// files, but for the paths it reads in place where the tasks run on the
// host, and SUM, whose one file value is relative, stages none.
func TestPlanStagesEachForksOwnEntryFiles(t *testing.T) {
	cases := []struct {
		host bool
		use  []PlanFiles
	}{
		{true, []PlanFiles{{Key: "1", Leaves: []int{1}}}},
		{false, []PlanFiles{{Key: "0", Leaves: []int{0, 2}}, {Key: "1", Leaves: []int{1, 2}}, {Key: "2", Leaves: []int{0, 2}}}},
	}

	for _, tc := range cases {
		p := planUnder(t, entryFanMRO, ReadInPlace{Host: tc.host})

		wantLeaves := []EntryLeaf{
			{Input: "fs", Value: "/data/a.txt", InPlace: tc.host},
			{Input: "fs", Value: "s3://bucket/b.txt"},
			{Input: "ref", Value: "/ref/genome.txt", InPlace: tc.host},
		}
		if d := cmp.Diff(wantLeaves, p.Leaves); d != "" {
			t.Errorf("host %t: entry leaves (-want +plan):\n%s", tc.host, d)
		}

		files := map[string][]PlanFiles{}
		for _, n := range p.Nodes {
			files[n.Fqid] = n.Files
		}

		if d := cmp.Diff(map[string][]PlanFiles{"FAN.USE": tc.use, "FAN.SUM": nil}, files); d != "" {
			t.Errorf("host %t: entry files per node and fork (-want +plan):\n%s", tc.host, d)
		}
	}
}

// TestPlanStagesEntryFilesOfPartlyFedForks: of a map call within one over a
// literal of a stage's collection and entry inputs, an inner fork an input
// fixes stages its own file of it, not the input's every file, and one the
// stage fixes only what every fork reads.
func TestPlanStagesEntryFilesOfPartlyFedForks(t *testing.T) {
	p := planUnder(t, `filetype txt;

stage LIST(
    out txt[] fs,
    src py    "stages/list",
)

stage USE(
    in  txt f,
    in  txt ref,
    src py  "stages/use",
)

pipeline EACH(
    in  txt[] fs,
    in  txt   ref,
)
{
    map call USE(
        f   = split self.fs,
        ref = self.ref,
    )

    return ()
}

pipeline P(
    in  txt[] xs,
    in  txt[] ys,
    in  txt   ref,
)
{
    call LIST()

    map call EACH as MIXED(
        fs  = split [LIST.fs, self.xs, self.ys],
        ref = self.ref,
    )

    map call EACH as PLAIN(
        fs  = split [LIST.fs, self.xs, self.ys],
        ref = null,
    )

    return ()
}

call P(
    xs  = ["s3://b/0.txt", "s3://b/1.txt"],
    ys  = ["y.txt"],
    ref = "s3://b/ref.txt",
)
`, ReadInPlace{})

	files := map[string][]PlanFiles{}
	for _, n := range p.Nodes {
		files[n.Fqid] = n.Files
	}

	want := map[string][]PlanFiles{
		"P.LIST": nil,
		"P.MIXED.USE": {
			{Key: "0", Leaves: []int{2}},
			{Key: "1", Leaves: []int{0, 1, 2}},
			{Key: "2", Leaves: []int{2}},
			{Key: "1.0", Leaves: []int{0, 2}},
			{Key: "1.1", Leaves: []int{1, 2}},
			{Key: "2.0", Leaves: []int{2}},
		},
		"P.PLAIN.USE": {
			{Key: "0"},
			{Key: "1", Leaves: []int{0, 1}},
			{Key: "2"},
			{Key: "1.0", Leaves: []int{0}},
			{Key: "1.1", Leaves: []int{1}},
			{Key: "2.0"},
		},
	}
	if d := cmp.Diff(want, files); d != "" {
		t.Errorf("entry files per node and fork (-want +plan):\n%s", d)
	}
}

// TestEntryFileReaders: of the witness's nodes, those whose bindings read
// an entry file value read entry files, whatever value the run gives it;
// a stage whose outs are read is no reader for that.
func TestEntryFileReaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipeline.mro")
	if err := os.WriteFile(path, []byte(entryFanMRO), 0o644); err != nil {
		t.Fatal(err)
	}

	src, err := ReadSource(path, nil)
	if err != nil {
		t.Fatal(err)
	}

	w, _, err := src.Witness(nil)
	if err != nil {
		t.Fatal(err)
	}

	got, err := w.EntryFileReaders()
	if err != nil {
		t.Fatal(err)
	}

	if d := cmp.Diff(map[string]bool{"FAN.USE": true, "FAN.SUM": true}, got); d != "" {
		t.Errorf("entry file readers (-want +got):\n%s", d)
	}
}

// TestVetEntryLeaf: of the values a run stages, an s3:// URI is staged on
// every profile, a head-node path, absolute or a file: URI, only where the
// profile sees the head node's files, a URI of any other scheme only when
// remote inputs are allowed, and a value Nextflow's stage-in script would
// expand never.
func TestVetEntryLeaf(t *testing.T) {
	cases := []struct {
		value        string
		host, remote bool
		ok           bool
	}{
		{"s3://b/x.txt", false, false, true},
		{"/data/x.txt", true, false, true},
		{"file:///data/x.txt", true, false, true},
		{"/data/x.txt", false, true, false},
		{"file:///data/x.txt", false, true, false},
		{"/data/s[1].txt", true, true, false},
		{"https://h/x.txt", true, false, false},
		{"https://h/x.txt", true, true, true},
		{"HTTP://h/x.txt", false, true, true},
		{"file:///data/s[1].txt", true, true, false},
		{"s3://b/t{a,b}.txt", true, true, false},
		{"file:///data/$HOME.txt", true, true, false},
		{"file:///data/a\tb.txt", true, true, false},
	}

	for _, tc := range cases {
		err := VetEntryLeaf(EntryLeaf{Input: "reads", Value: tc.value}, tc.host, tc.remote)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrEntryFile)) {
			t.Errorf("vet %q (host %t, remote %t): %v, want ok %t", tc.value, tc.host, tc.remote, err, tc.ok)
		}
	}
}

// TestVetHostLeaf: a head-node path is read in place only where the
// profile's tasks see the host's paths, and never when it is or holds the
// run's work dir, which a URI work dir, as on an object store, is not.
func TestVetHostLeaf(t *testing.T) {
	cases := []struct {
		value, work string
		host        bool
		want        string
	}{
		{"/data/x.txt", "/proj/work", true, ""},
		{"/data/x.txt", "/proj/work", false, "a head-node path is not read on this profile"},
		{"/proj/work/ab/cd/x.txt", "/proj/work", true, ""},
		{"/proj/work", "/proj/work", true, "is or holds the run's work dir /proj/work"},
		{"/proj/", "/proj/work", true, "is or holds the run's work dir /proj/work"},
		{"/projects", "/proj/work", true, ""},
		{"/", "s3://bucket/work", true, ""},
		{"/data/s[1].txt", "", true, ""},
	}

	for _, tc := range cases {
		err := VetHostLeaf(EntryLeaf{Input: "reads", Value: tc.value, InPlace: true}, tc.host, tc.work)

		switch {
		case tc.want == "" && err != nil:
			t.Errorf("vet %s (work %s, host %t): %v", tc.value, tc.work, tc.host, err)
		case tc.want != "" && (!errors.Is(err, ErrEntryFile) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "'reads'")):
			t.Errorf("vet %s (work %s, host %t): %v, want ErrEntryFile naming the input and saying %q", tc.value, tc.work, tc.host, err, tc.want)
		}
	}
}

// TestVetHostLeafRealPath: a head-node path whose real path holds the run's
// work dir is refused, though the path as given does not.
func TestVetHostLeafRealPath(t *testing.T) {
	proj := t.TempDir()

	link := filepath.Join(t.TempDir(), "proj")
	if err := os.Symlink(proj, link); err != nil {
		t.Fatal(err)
	}

	work := filepath.Join(proj, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}

	err := VetHostLeaf(EntryLeaf{Input: "reads", Value: link, InPlace: true}, true, work)
	if !errors.Is(err, ErrEntryFile) || !strings.Contains(err.Error(), "is or holds the run's work dir") {
		t.Errorf("vet a link to the dir holding the work dir: %v, want ErrEntryFile", err)
	}

	err = VetHostLeaf(EntryLeaf{Input: "reads", Value: proj, InPlace: true}, true, filepath.Join(link, "work"))
	if !errors.Is(err, ErrEntryFile) || !strings.Contains(err.Error(), "is or holds the run's work dir") {
		t.Errorf("vet the real dir holding a work dir given through a link: %v, want ErrEntryFile", err)
	}
}

// TestVetHostLeafUnresolvable: a head-node path that cannot be resolved is
// refused by an error naming the input, not the value.
func TestVetHostLeafUnresolvable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a dir of mode 000")
	}

	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	value := filepath.Join(locked, "secret-sample")

	err := VetHostLeaf(EntryLeaf{Input: "reads", Value: value, InPlace: true}, true, filepath.Join(t.TempDir(), "work"))
	if !errors.Is(err, ErrEntryFile) || !strings.Contains(err.Error(), "'reads'") || strings.Contains(err.Error(), "secret-sample") {
		t.Errorf("vet an unresolvable path: %v, want ErrEntryFile naming the input and not the value", err)
	}
}

// TestStagedEntryFiles: the i-th staged entry file is read where
// Nextflow's link points, the value's own path, as mrp passes it, or where
// it was fetched to; a dir holding no one item fails.
func TestStagedEntryFiles(t *testing.T) {
	p := planOf(t, entryFanMRO)

	path := filepath.Join(t.TempDir(), "pipeline.mro")
	if err := os.WriteFile(path, []byte(entryFanMRO), 0o644); err != nil {
		t.Fatal(err)
	}

	g, err := Load(path, p.Call, nil)
	if err != nil {
		t.Fatal(err)
	}

	task := t.TempDir()
	t.Chdir(task)

	for _, d := range []string{"entry/1", "entry/2", "entry/3"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Symlink("/ref/genome.txt", "entry/1/genome.txt"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile("entry/2/b.txt", nil, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := g.StagedEntryFiles("entry", []int{2, 1})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"/ref/genome.txt": "/ref/genome.txt", "s3://bucket/b.txt": filepath.Join(task, "entry", "2", "b.txt")}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("staged entry files (-want +got):\n%s", d)
	}

	if _, err := g.StagedEntryFiles("entry", []int{0, 1, 2}); !errors.Is(err, errStagedEntry) {
		t.Errorf("an empty staged dir: %v, want errStagedEntry", err)
	}

	if _, err := g.StagedEntryFiles("entry", []int{7}); !errors.Is(err, errStagedEntry) {
		t.Errorf("an index past the run's values: %v, want errStagedEntry", err)
	}
}

// echoMRO's pipeline outs return its entry file value, which no stage
// reads.
const echoMRO = `filetype txt;

pipeline ECHO(
    in  txt ref,
    out txt echoed,
)
{
    return (
        echoed = self.ref,
    )
}

call ECHO(
    ref = "s3://bucket/ref.txt",
)
`

// TestOutsPublishStagedEntryFiles: the pipeline outs that return a staged
// entry file value read it in OUTS, so OUTS stages it, and post-processing
// publishes it where OUTS staged it, as mrp publishes the file it finds at
// the value: a link in outs/ the outs JSON names. A container sees only
// what its task stages, but for a path OUTS reads in place. No stage task
// wrote it, so OUTS copies it beside its manifest, from which the run
// publishes it, as Nextflow publishes only a file a task wrote (#610).
func TestOutsPublishStagedEntryFiles(t *testing.T) {
	p := planOf(t, echoMRO)

	if d := cmp.Diff(PlanNode{Fqid: "ECHO", Files: []PlanFiles{{Leaves: []int{0}}}}, p.Outs); d != "" {
		t.Errorf("the pipeline outs' entry files (-want +plan):\n%s", d)
	}

	if inPlace := planOf(t, strings.Replace(echoMRO, "s3://bucket/ref.txt", "/data/ref.txt", 1)); inPlace.Outs.Files != nil {
		t.Errorf("OUTS stages a path it reads in place: %+v", inPlace.Outs.Files)
	}

	path := filepath.Join(t.TempDir(), "pipeline.mro")
	if err := os.WriteFile(path, []byte(echoMRO), 0o644); err != nil {
		t.Fatal(err)
	}

	g, err := Load(path, p.Call, nil)
	if err != nil {
		t.Fatal(err)
	}

	if readers, err := g.EntryFileReaders(); err != nil || !readers["ECHO"] {
		t.Errorf("entry file readers %v (%v), want the pipeline ECHO among them", readers, err)
	}

	t.Chdir(t.TempDir())

	if err := os.MkdirAll("entry/1", 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile("entry/1/ref.txt", []byte("ref"), 0o644); err != nil {
		t.Fatal(err)
	}

	files, err := g.StagedEntryFiles("entry", []int{0})
	if err != nil {
		t.Fatal(err)
	}

	spec := OutsSpec{EntryFiles: files, Work: "work", Manifest: "publish.json", OutsJSON: "pipeline_outs.json"}
	if err := g.WriteOuts(spec); err != nil {
		t.Fatal(err)
	}

	requireEchoPublished(t)
}

// requireEchoPublished checks the publish in the working dir of echoMRO's
// outs: the entry file, which no stage task wrote, from OUTS's own copy.
func requireEchoPublished(t *testing.T) {
	t.Helper()

	if m := readManifest(t, "publish.json"); len(m) != 1 || !m[0].Local || !strings.HasPrefix(m[0].Source, externalDir+"/") {
		t.Errorf("manifest %+v, want echoed.txt from OUTS's own copy below %s/", m, externalDir)
	}

	publishManifest(t, "publish.json", "results", func(src string) string { return src })

	if d := cmp.Diff(map[string]any{"echoed": "echoed.txt"}, outsJSON(t, "pipeline_outs.json")); d != "" {
		t.Errorf("pipeline_outs.json (-want +got):\n%s", d)
	}

	if d := cmp.Diff(map[string]string{"echoed.txt": "ref"}, publishedFiles(t, "results")); d != "" {
		t.Errorf("published tree (-want +got):\n%s", d)
	}
}

// splitEntryFilesMRO is a top-level map call over a file input and one of
// type %[1]s holding files, split by %[2]s and %[3]s.
const splitEntryFilesMRO = `filetype txt;

struct Sample(
    txt   reads,
    txt[] more,
    int   n,
)

stage USE(
    in  txt   f,
    in  %[1]s s,
    in  txt   ref,
    out int   n,
    src py    "stages/use",
)

pipeline P(
    in  txt   f,
    in  %[1]s s,
    in  txt   ref,
    out int   n,
)
{
    call USE(
        f   = self.f,
        s   = self.s,
        ref = self.ref,
    )

    return (
        n = USE.n,
    )
}

map call P(
    f   = split %[2]s,
    s   = split %[3]s,
    ref = "/ref/genome.txt",
)
`

// TestPlanStagesSplitEntryFiles: the file values inside a top-level call's
// split inputs, an array's or a map's, nested ones too, are entry file
// values like any other: each fork stages its own, a mounted bucket's is
// read at its mount path, and a task finds them at the indices PLAN gave.
func TestPlanStagesSplitEntryFiles(t *testing.T) {
	cases := map[string]string{
		"array": fmt.Sprintf(splitEntryFilesMRO, "Sample", `["s3://refs/a.txt", "s3://b/b.txt"]`,
			`[{ reads: "s3://b/x.txt", more: ["/data/x.txt"], n: 1 }, { reads: "s3://b/y.txt", more: ["/data/y.txt"], n: 2 }]`),
		"map": fmt.Sprintf(splitEntryFilesMRO, "txt[]", `{ "k0": "s3://refs/a.txt", "k1": "s3://b/b.txt" }`,
			`{ "k0": ["s3://b/x.txt", "/data/x.txt"], "k1": ["s3://b/y.txt", "/data/y.txt"] }`),
	}

	for name, mro := range cases {
		t.Run(name, func(t *testing.T) {
			root := s3Mount(t, "refs")
			p := planUnder(t, mro, ReadInPlace{Mount: root})

			want := []EntryLeaf{
				{Input: "f", Value: filepath.Join(string(root), "refs", "a.txt"), InPlace: true},
				{Input: "f", Value: "s3://b/b.txt"},
				{Input: "s", Value: "s3://b/x.txt"},
				{Input: "s", Value: "/data/x.txt"},
				{Input: "s", Value: "s3://b/y.txt"},
				{Input: "s", Value: "/data/y.txt"},
				{Input: "ref", Value: "/ref/genome.txt"},
			}
			if d := cmp.Diff(want, p.Leaves); d != "" {
				t.Fatalf("entry leaves (-want +plan):\n%s", d)
			}

			if d := cmp.Diff([]PlanFiles{{Key: "0", Leaves: []int{2, 3, 6}}, {Key: "1", Leaves: []int{1, 4, 5, 6}}}, p.Nodes[0].Files); d != "" {
				t.Errorf("USE's staged entry files (-want +plan):\n%s", d)
			}

			assertTaskLeaves(t, mro, p, want)
		})
	}
}

// TestSplitFileReaders: the witness keeps a split input's literal, which
// may hold no file where a launch's does, so every stage node, and the
// pipeline, counts as a reader of entry files where a split input's type
// holds one.
func TestSplitFileReaders(t *testing.T) {
	src := sourceOf(t, fmt.Sprintf(splitEntryFilesMRO, "Sample", `[null, null]`, `[{ reads: null, more: [], n: 1 }, null]`))

	g, _, err := src.Witness(nil)
	if err != nil {
		t.Fatal(err)
	}

	readers, err := g.EntryFileReaders()
	if err != nil {
		t.Fatal(err)
	}

	if d := cmp.Diff(map[string]bool{"P": true, "P.USE": true}, readers); d != "" {
		t.Errorf("readers of entry files (-want +got):\n%s", d)
	}
}
