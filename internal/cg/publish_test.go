package cg

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/google/go-cmp/cmp"
	"github.com/martian-lang/martian/martian/core"
)

// publishMRO is a pipeline whose outs reach a stage's file directly and
// through a stage that returns the file it was given, a stage's link to a
// host file from two outputs, and files below a 2-D array.
const publishMRO = `filetype txt;

stage MAKE(
    out txt     made,
    out txt[][] grid,
    src py      "make",
)

stage PASS(
    in  txt x,
    out txt y,
    src py  "pass",
)

stage LINK(
    out txt l,
    src py  "link",
)

pipeline P(
    out txt     made,
    out txt     passed,
    out txt     linked,
    out txt     relinked,
    out txt[][] grid,
)
{
    call MAKE()

    call PASS(
        x = MAKE.made,
    )

    call LINK()

    return (
        made     = MAKE.made,
        passed   = PASS.y,
        linked   = LINK.l,
        relinked = LINK.l,
        grid     = MAKE.grid,
    )
}

call P()
`

// publishRun is a run of publishMRO whose tasks each ran in a scratch dir
// and left their posted outs in their work dir, as on an object store.
type publishRun struct {
	t    *testing.T
	g    *Graph
	mro  string
	root string
	// makeWork and linkWork are MAKE's and LINK's work dirs, and staged the
	// outs bundles OUTS staged, each in its producer's work dir by the path
	// it is staged at: the bundle itself, or with skeletons its skeleton
	// expanded, as mre outs stages it.
	makeWork, linkWork string
	staged             map[string]string
	skeletons          bool
}

// nestedMRO is a pipeline whose outs reach a stage's directory and, through
// a stage that returns a path inside the directory it was given, a file
// inside it.
const nestedMRO = `filetype txt;

stage MKDIR(
    out path d,
    src py   "mkdir",
)

stage PICK(
    in  path d,
    out txt  x,
    src py   "pick",
)

pipeline P(
    out path d,
    out txt  x,
)
{
    call MKDIR()

    call PICK(
        d = MKDIR.d,
    )

    return (
        d = MKDIR.d,
        x = PICK.x,
    )
}

call P()
`

// newRun loads mro as a run's invocation.
func newRun(t *testing.T, mro string) *publishRun {
	t.Helper()

	root := t.TempDir()
	r := &publishRun{t: t, mro: filepath.Join(root, "pipeline.mro"), root: root, staged: map[string]string{}}
	writeFileOf(t, r.mro, mro)

	var err error
	if r.g, err = Load(r.mro, "", nil); err != nil {
		t.Fatal(err)
	}

	return r
}

// newPublishRun runs MAKE, PASS and LINK, and stages the outs bundles the
// pipeline outs read, or their skeletons, into the OUTS task's dir, its
// working dir.
func newPublishRun(t *testing.T, skeletons bool) *publishRun {
	t.Helper()

	r := newRun(t, publishMRO)
	r.skeletons = skeletons
	host := writeFileOf(t, filepath.Join(r.root, "host", "ref.txt"), "host")

	r.makeWork = r.task("P.MAKE", nil, func(_ map[string]any, files string) map[string]any {
		cells := []any{writeFileOf(t, filepath.Join(files, "cell.txt"), "cell"), filepath.Join(files, "gone.txt")}

		return map[string]any{"made": writeFileOf(t, filepath.Join(files, "made.txt"), "made"), "grid": []any{cells}}
	})

	passWork := r.task("P.PASS", []string{filepath.Join(r.makeWork, "outs", "made")}, func(args map[string]any, _ string) map[string]any {
		return map[string]any{"y": args["x"]}
	})

	r.linkWork = r.task("P.LINK", nil, func(_ map[string]any, files string) map[string]any {
		if err := os.Symlink(host, filepath.Join(files, "l.txt")); err != nil {
			t.Fatal(err)
		}

		return map[string]any{"l": filepath.Join(files, "l.txt")}
	})

	r.stageOuts(filepath.Join(r.makeWork, "outs", "made"), filepath.Join(r.makeWork, "outs", "grid"), filepath.Join(passWork, "outs", "y"), filepath.Join(r.linkWork, "outs", "l"))

	return r
}

// stageOuts stages the outs bundles items into the OUTS task's dir, and
// makes it the working dir.
func (r *publishRun) stageOuts(items ...string) {
	r.t.Helper()

	task := filepath.Join(r.root, "outs-task")
	if err := os.MkdirAll(filepath.Join(task, "in"), 0o755); err != nil {
		r.t.Fatal(err)
	}

	r.t.Chdir(task)

	for i, item := range items {
		at := filepath.Join(task, "in", "u"+strconv.Itoa(i+1))

		var err error
		if r.skeletons {
			err = shim.ExpandSkeleton(filepath.Join(item, shim.SkeletonFile), at)
		} else {
			err = os.Symlink(item, at)
		}

		if err != nil {
			r.t.Fatal(err)
		}

		r.staged[at] = item
	}
}

// task runs node's task in its scratch dir: its args from the staged items
// in, then the outs its stage returns, written under the stage's
// confinement and posted output by output. It returns the work dir the
// posted outs are unstaged to.
func (r *publishRun) task(node string, in []string, outs func(args map[string]any, files string) map[string]any) string {
	r.t.Helper()

	scratch, work := filepath.Join(r.root, "scratch", node), filepath.Join(r.root, "work", node)
	files := filepath.Join(scratch, "main", "files")

	if err := os.MkdirAll(files, 0o755); err != nil {
		r.t.Fatal(err)
	}

	r.t.Chdir(scratch)

	inst, linked, err := r.g.WriteArgs(ArgsSpec{Node: node, In: in, Out: "args"})
	if err != nil {
		r.t.Fatal(err)
	}

	var args map[string]any

	raw, err := json.Marshal(linked)
	if err == nil {
		err = json.Unmarshal(raw, &args)
	}

	if err != nil {
		r.t.Fatal(err)
	}

	if err := r.post(inst, scratch, outs(args, files)); err != nil {
		r.t.Fatal(err)
	}

	if err := shim.CopyTree(filepath.Join(scratch, "outs"), filepath.Join(work, "outs")); err != nil {
		r.t.Fatal(err)
	}

	return work
}

func (r *publishRun) post(inst Instance, scratch string, outs map[string]any) error {
	conf, err := shim.ConfineStage(scratch, "main", false, shim.Roots{})
	if err != nil {
		return err
	}

	m := core.LazyArgumentMap{}

	for k, v := range outs {
		if m[k], err = json.Marshal(v); err != nil {
			return err
		}
	}

	spec := PostSpec{
		Instance: inst, Outs: m, Opts: shim.Opts{Confine: conf},
		Forks: "forks", ForkValues: "fork_values", ForkRefs: "fork_refs", Fields: "outs", Values: "values", FieldRefs: "outs_refs",
	}

	return r.g.Post(spec)
}

// writeOuts publishes the pipeline outs from the staged bundles with
// locations, into the working dir.
func (r *publishRun) writeOuts(locations map[string]string) error {
	spec := OutsSpec{In: []string{"in"}, Locations: locations, Work: "work", Manifest: "publish.json", OutsJSON: "pipeline_outs.json"}

	return r.g.WriteOuts(spec)
}

// stagings are the two ways OUTS's outs may be staged: the bundles whole,
// and their skeletons, which mre outs expands (#610). WriteOuts publishes
// the same from either.
func stagings() map[string]bool {
	return map[string]bool{"bundles": false, "skeletons": true}
}

// TestWriteOutsPublishesAsMrp: the pipeline outs publish as mrp's
// post-processing publishes them. The file PASS returns is the MAKE file it
// was given, published once and named by its first path (#446); LINK's link
// to a host file is linked, so copied, at each output that reaches it
// (#485); and the files below MAKE's 2-D array stay unpublished, each named
// where MAKE's work dir keeps it, as is the file MAKE declared and never
// wrote, though MAKE ran in a scratch dir (#457). Each published file is
// published from where the task that wrote it keeps it (#610).
func TestWriteOutsPublishesAsMrp(t *testing.T) {
	for name, skeletons := range stagings() {
		t.Run(name, func(t *testing.T) {
			r := newPublishRun(t, skeletons)

			locations := map[string]string{}
			for at, item := range r.staged {
				locations[at] = "s3://bucket" + item
			}

			if err := r.writeOuts(locations); err != nil {
				t.Fatal(err)
			}

			work := "s3://bucket" + r.makeWork
			want := map[string]any{
				"made": "made.txt", "passed": "made.txt", "linked": "linked.txt", "relinked": "relinked.txt",
				"grid": []any{[]any{work + "/outs/grid/f/L0000/cell.txt", work + "/main/files/gone.txt"}},
			}

			if d := cmp.Diff(want, outsJSON(t, "pipeline_outs.json")); d != "" {
				t.Errorf("pipeline_outs.json (-mrp +got):\n%s", d)
			}

			made, link := work+"/outs/made/f/L0000/made.txt", "s3://bucket"+r.linkWork+"/outs/l/f/L0000/l.txt"
			manifest := []published{
				{Path: "linked.txt", Source: link},
				{Path: "made.txt", Source: made},
				{Path: "passed.txt", Source: made},
				{Path: "relinked.txt", Source: link},
			}

			if d := cmp.Diff(manifest, readManifest(t, "publish.json")); d != "" {
				t.Errorf("published tree's sources (-want +got):\n%s", d)
			}

			for _, dir := range []string{filepath.Join("work", "pipestance", "outs"), filepath.Join("work", "linked")} {
				requireNoBytes(t, dir)
			}

			publishManifest(t, "publish.json", "results", func(src string) string { return strings.TrimPrefix(src, "s3://bucket") })

			tree := map[string]string{"made.txt": "made", "passed.txt": "made", "linked.txt": "host", "relinked.txt": "host"}
			if d := cmp.Diff(tree, publishedFiles(t, "results")); d != "" {
				t.Errorf("published tree (-mrp +got):\n%s", d)
			}
		})
	}
}

// requireNoBytes fails t for each regular file below dir that holds a byte:
// OUTS places files as their shapes.
func requireNoBytes(t *testing.T, dir string) {
	t.Helper()

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}

		info, err := d.Info()
		if err == nil && info.Size() != 0 {
			t.Errorf("OUTS wrote %d bytes at %s", info.Size(), path)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// outsJSON decodes the outs JSON at path.
func outsJSON(t *testing.T, path string) map[string]any {
	t.Helper()

	var got map[string]any

	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}

	if err != nil {
		t.Fatal(err)
	}

	return got
}

// readManifest reads the published tree's entries from the manifest at path.
func readManifest(t *testing.T, path string) []published {
	t.Helper()

	var entries []published
	if err := fileio.ReadJSON(path, &entries); err != nil {
		t.Fatal(err)
	}

	return entries
}

// publishManifest publishes the tree the manifest at path lists into
// results, as the run's workflow outputs do: each entry's source, a task's
// file at the path local maps it to here or a path beside the manifest,
// an empty dir's made again first, copied to the entry's path below
// results.
func publishManifest(t *testing.T, path, results string, local func(string) string) {
	t.Helper()

	for _, e := range readManifest(t, path) {
		dst := filepath.Join(results, filepath.FromSlash(e.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}

		src := local(e.Source)
		if e.Local {
			src = filepath.Join(filepath.Dir(path), filepath.FromSlash(e.Source))
		}

		if e.Dir {
			if err := os.MkdirAll(src, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		if err := shim.CopyTree(src, dst); err != nil {
			t.Fatal(err)
		}
	}
}

// TestWriteOutsHoldsOneTree: a file inside a stage's directory that the
// pipeline outs reach lies inside that directory in the pipestance, as in
// mrp's, so PostProcess moves it out of the directory it moved into outs/
// and leaves there a link that reaches nothing, which fails the pipeline outs
// rather than publish the file twice. A skeleton holds the directory's
// layout, so the same holds when OUTS stages skeletons.
func TestWriteOutsHoldsOneTree(t *testing.T) {
	for name, skeletons := range stagings() {
		t.Run(name, func(t *testing.T) { holdsOneTree(t, skeletons) })
	}
}

func holdsOneTree(t *testing.T, skeletons bool) {
	t.Helper()

	r := newRun(t, nestedMRO)
	r.skeletons = skeletons

	mkdirWork := r.task("P.MKDIR", nil, func(_ map[string]any, files string) map[string]any {
		d := filepath.Join(files, "d")
		writeFileOf(t, filepath.Join(d, "sub", "x.txt"), "x")
		writeFileOf(t, filepath.Join(d, "y.txt"), "y")

		return map[string]any{"d": d}
	})

	pickWork := r.task("P.PICK", []string{filepath.Join(mkdirWork, "outs", "d")}, func(args map[string]any, _ string) map[string]any {
		d, _ := args["d"].(string)

		return map[string]any{"x": filepath.Join(d, "sub", "x.txt")}
	})

	r.stageOuts(filepath.Join(mkdirWork, "outs", "d"), filepath.Join(pickWork, "outs", "x"))

	locations := map[string]string{}
	for at, item := range r.staged {
		locations[at] = "s3://bucket" + item
	}

	err := r.writeOuts(locations)
	if !errors.Is(err, errUnpublished) {
		t.Fatalf("pipeline outs reaching a directory and a file inside it: %v, want %v", err, errUnpublished)
	}

	for _, want := range []string{
		"outs/d/sub/x.txt is a link that reaches nothing",
		"the pipeline outs also publish it separately",
		"mrp leaves this dangling link and succeeds",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}

	outs := filepath.Join("work", "pipestance", "outs")
	if info, err := os.Lstat(filepath.Join(outs, "d", "sub", "x.txt")); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("outs/d/sub/x.txt = %v, %v, want the link PostProcess leaves where it moved the file from", info, err)
	}

	if info, err := os.Lstat(filepath.Join(outs, "x.txt")); err != nil || !info.Mode().IsRegular() {
		t.Errorf("outs/x.txt = %v, %v, want the file inside the directory, placed as its shape", info, err)
	}
}

// dirMRO is a pipeline whose outs publish a stage's directory.
const dirMRO = `stage MKDIR(
    out path d,
    src py   "mkdir",
)

pipeline P(
    out path d,
)
{
    call MKDIR()

    return (
        d = MKDIR.d,
    )
}

call P()
`

// newDirRun runs MKDIR, whose directory write fills, and stages its outs
// bundle, or its skeleton, into the OUTS task's dir. It returns MKDIR's
// work dir.
func newDirRun(t *testing.T, skeletons bool, write func(d string)) (*publishRun, string) {
	t.Helper()

	r := newRun(t, dirMRO)
	r.skeletons = skeletons

	work := r.task("P.MKDIR", nil, func(_ map[string]any, files string) map[string]any {
		d := filepath.Join(files, "d")
		write(d)

		return map[string]any{"d": d}
	})

	r.stageOuts(filepath.Join(work, "outs", "d"))

	return r, work
}

// TestWriteOutsRefusesAStageDanglingLink (#624): a published directory
// holding a link its stage wrote that reaches nothing fails the pipeline
// outs, naming the link, rather than publish the directory without it, as
// the run publishes copies, which the link has none of, into a results dir
// that may be an object store.
//
// So does one that reaches the directory holding it, whose copy has no end.
func TestWriteOutsRefusesAStageDanglingLink(t *testing.T) {
	for name, skeletons := range stagings() {
		for _, target := range []string{"/nonexistent", "dangling", "."} {
			t.Run(name+" "+target, func(t *testing.T) {
				r, _ := newDirRun(t, skeletons, func(d string) {
					writeFileOf(t, filepath.Join(d, "real.txt"), "real")

					if err := os.Symlink(target, filepath.Join(d, "dangling")); err != nil {
						t.Fatal(err)
					}
				})

				err := r.writeOuts(stagedLocations(r))
				if !errors.Is(err, errUnpublished) {
					t.Fatalf("pipeline outs publishing a stage's dangling link: %v, want %v", err, errUnpublished)
				}

				if want := "outs/d/dangling is a link that reaches nothing, or a directory that holds it"; !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			})
		}
	}
}

// TestWriteOutsRefusesAGivenDanglingLink: a directory the run was given that
// holds such a link fails the same way, and the message lays the link to no
// stage.
func TestWriteOutsRefusesAGivenDanglingLink(t *testing.T) {
	given := t.TempDir()
	if err := os.Symlink("/nonexistent", filepath.Join(given, "gone")); err != nil {
		t.Fatal(err)
	}

	r := newRun(t, `pipeline P(in path d, out path d,)
{
    return (d = self.d,)
}
call P(d = "`+given+`",)
`)

	t.Chdir(t.TempDir())

	err := r.g.WriteOuts(OutsSpec{Work: "work", Manifest: "publish.json", OutsJSON: "pipeline_outs.json"})
	if want := "outs/d/gone is a link that reaches nothing"; !errors.Is(err, errUnpublished) || !strings.Contains(err.Error(), want) {
		t.Errorf("pipeline outs publishing a given dangling link: %v, want %v saying %q", err, errUnpublished, want)
	}
}

// TestWriteOutsRefusesAStagePipe: a published directory holding a named pipe
// its stage wrote fails the pipeline outs, naming the pipe, as the run would
// wait for ever to copy it.
func TestWriteOutsRefusesAStagePipe(t *testing.T) {
	for name, skeletons := range stagings() {
		t.Run(name, func(t *testing.T) {
			r, _ := newDirRun(t, skeletons, func(d string) {
				writeFileOf(t, filepath.Join(d, "real.txt"), "real")

				if err := syscall.Mkfifo(filepath.Join(d, "pipe"), 0o600); err != nil {
					t.Fatal(err)
				}
			})

			requireRefusesPipe(t, "outs/d/pipe", r.writeOuts(stagedLocations(r)))
		})
	}
}

// TestWriteOutsRefusesAGivenPipe: so does a pipe or a device the run was
// given, as the output, in a directory or by a link.
func TestWriteOutsRefusesAGivenPipe(t *testing.T) {
	given := t.TempDir()
	pipe, link := filepath.Join(given, "pipe"), filepath.Join(t.TempDir(), "link")

	if err := errors.Join(syscall.Mkfifo(pipe, 0o600), os.Symlink(pipe, link)); err != nil {
		t.Fatal(err)
	}

	for in, want := range map[string]string{given: "outs/d/pipe", pipe: "outs/d", link: "outs/d", "/dev/ptmx": "outs/d"} {
		t.Run(in, func(t *testing.T) {
			r := newRun(t, `pipeline P(in path d, out path d,)
{
    return (d = self.d,)
}
call P(d = "`+in+`",)
`)

			t.Chdir(t.TempDir())
			requireRefusesPipe(t, want, r.g.WriteOuts(OutsSpec{Work: "work", Manifest: "publish.json", OutsJSON: "pipeline_outs.json"}))
		})
	}
}

func requireRefusesPipe(t *testing.T, at string, err error) {
	t.Helper()

	if want := at + " is a named pipe, a socket or a device"; !errors.Is(err, errUnpublished) || !strings.Contains(err.Error(), want) {
		t.Errorf("pipeline outs: %v, want %v saying %q", err, errUnpublished, want)
	}
}

// TestWriteOutsPublishesTheNullDevice: an output that is the null device, by
// any path, is published as the empty file it reads as.
func TestWriteOutsPublishesTheNullDevice(t *testing.T) {
	given := t.TempDir()
	link := filepath.Join(given, "none.txt")

	if err := os.Symlink("/dev/null", link); err != nil {
		t.Fatal(err)
	}

	r := newRun(t, `pipeline P(in file dev, in file link, in path d, out file dev, out file link, out path d,)
{
    return (dev = self.dev, link = self.link, d = self.d,)
}
call P(dev = "/dev/null", link = "`+link+`", d = "`+given+`",)
`)

	t.Chdir(t.TempDir())

	if err := r.g.WriteOuts(OutsSpec{Work: "work", Manifest: "publish.json", OutsJSON: "pipeline_outs.json"}); err != nil {
		t.Fatal(err)
	}

	publishManifest(t, "publish.json", "results", func(src string) string { return src })

	if d := cmp.Diff(map[string]string{"dev": "", "link": "", "d/none.txt": ""}, publishedFiles(t, "results")); d != "" {
		t.Errorf("published tree (-want +got):\n%s", d)
	}
}

// TestWriteOutsHoldsHostFilesBytes: OUTS copies a file no task wrote by its
// bytes, so what the run publishes stays right whatever it publishes over the
// file, one a given dir's link leads to included; and it leaves the file
// without a new link, which would change its change time, by which another
// run's stage tells what it wrote (shim.Confinement.LeaveHostFiles).
func TestWriteOutsHoldsHostFilesBytes(t *testing.T) {
	given := t.TempDir()
	file, inner, linked := filepath.Join(given, "in.txt"), filepath.Join(given, "ref", "genome.fa"), filepath.Join(t.TempDir(), "linked.txt")

	for _, p := range []string{file, inner, linked} {
		writeFileOf(t, p, "given")
	}

	if err := os.Symlink(linked, filepath.Join(given, "ref", "link.txt")); err != nil {
		t.Fatal(err)
	}

	r := newRun(t, `pipeline P(in file f, in path d, out file f, out path d,)
{
    return (f = self.f, d = self.d,)
}
call P(f = "`+file+`", d = "`+filepath.Dir(inner)+`",)
`)

	t.Chdir(t.TempDir())

	if err := r.g.WriteOuts(OutsSpec{Work: "work", Manifest: "publish.json", OutsJSON: "pipeline_outs.json"}); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{file, inner, linked} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}

		if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Nlink != 1 {
			t.Errorf("%s has %d links after OUTS, want the one it had", p, st.Nlink)
		}

		writeFileOf(t, p, "replaced")
	}

	publishManifest(t, "publish.json", "results", func(src string) string { return src })

	if d := cmp.Diff(map[string]string{"f": "given", "d/genome.fa": "given", "d/link.txt": "given"}, publishedFiles(t, "results")); d != "" {
		t.Errorf("published tree (-want +got):\n%s", d)
	}
}

// TestWriteOutsNamesALinkOutOfItsRoot: a published file that is a link to a
// path the task does not see, as a link under an input root to a dir beside
// the root is to a container, fails the pipeline outs, naming the link, where
// it leads and the param that mounts it.
func TestWriteOutsNamesALinkOutOfItsRoot(t *testing.T) {
	link := filepath.Join(t.TempDir(), "in.txt")
	if err := os.Symlink("/unmounted/in.txt", link); err != nil {
		t.Fatal(err)
	}

	r := newRun(t, `pipeline P(in file f, out file f,)
{
    return (f = self.f,)
}
call P(f = "`+link+`",)
`)

	t.Chdir(t.TempDir())

	err := r.g.WriteOuts(OutsSpec{Work: "work", Manifest: "publish.json", OutsJSON: "pipeline_outs.json"})
	if want := link + " is a link to /unmounted/in.txt"; !errors.Is(err, errUnpublished) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "--mro2nf_input_roots") {
		t.Errorf("pipeline outs publishing a link out of its root: %v, want %v saying %q", err, errUnpublished, want)
	}
}

// stagedLocations are the locations of r's staged outs bundles, each below
// an s3:// prefix.
func stagedLocations(r *publishRun) map[string]string {
	locations := map[string]string{}
	for at, item := range r.staged {
		locations[at] = "s3://bucket" + item
	}

	return locations
}

// TestWriteOutsNeedsLocations: a staged outs bundle without a location
// fails the pipeline outs rather than name its unpublished files nowhere.
func TestWriteOutsNeedsLocations(t *testing.T) {
	r := newPublishRun(t, false)

	if err := r.writeOuts(nil); !errors.Is(err, errNoLocation) {
		t.Errorf("pipeline outs without their bundles' locations: %v, want %v", err, errNoLocation)
	}
}

// TestPublishedNamesFailLoudly: a post-processed outs path the published outs
// cannot name as mrp does fails the pipeline outs rather than reach
// pipeline_outs.json: a reconstructed pipestance path no file was placed at,
// and a name in outs/ or a link there that reaches no file.
func TestPublishedNamesFailLoudly(t *testing.T) {
	p, err := newPipestance(OutsSpec{Work: t.TempDir()}, nil, forkShape{})
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(p.outs, 0o755); err != nil {
		t.Fatal(err)
	}

	dangling := filepath.Join(p.outs, "dangling.txt")
	if err := os.Symlink(filepath.Join(p.linked, "1", "gone.txt"), dangling); err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct {
		path string
		want error
	}{
		"an unplaced pipestance path": {filepath.Join(p.dir, "files", "3", "x.txt"), errStrayPath},
		"an unplaced linked path":     {filepath.Join(p.linked, "3", "x.txt"), errStrayPath},
		"a missing name in outs":      {filepath.Join(p.outs, "missing.txt"), errUnpublished},
		"a dangling link in outs":     {dangling, errUnpublished},
	}

	for name, tc := range cases {
		if got, err := p.name(tc.path); !errors.Is(err, tc.want) {
			t.Errorf("name of %s = %q, %v, want %v", name, got, err, tc.want)
		}
	}

	err = p.manifest(filepath.Join(t.TempDir(), "publish.json"))
	if !errors.Is(err, errUnpublished) {
		t.Errorf("manifest of outs/ holding a dangling link: %v, want %v", err, errUnpublished)
	}

	if err != nil && strings.Contains(err.Error(), "published directory") {
		t.Errorf("a dangling link outside any directory: %v, want no directory shape named", err)
	}
}

// publishedFiles maps each file below dir to its content, failing on any
// entry that is not a regular file or a dir.
func publishedFiles(t *testing.T, dir string) map[string]string {
	t.Helper()

	out := map[string]string{}

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return recordEmptyDir(out, dir, path)
		}

		if !d.Type().IsRegular() {
			t.Errorf("%s is published as %v, not a regular file", path, d.Type())
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(dir, path)
		out[rel] = string(raw)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// recordEmptyDir maps the dir path below dir, when it is empty, by its
// path relative to dir and a trailing "/", to "".
func recordEmptyDir(out map[string]string, dir, path string) error {
	names, err := os.ReadDir(path)
	if err != nil || len(names) > 0 || path == dir {
		return err
	}

	rel, err := filepath.Rel(dir, path)
	out[rel+"/"] = ""

	return err
}

// TestWriteOutsPublishesEmptyDirs (#624): an empty dir inside a published
// directory is published though no object store holds it: neither the
// producer's upload of its bundle nor OUTS's upload of its publish dir
// creates an object for it. The manifest lists each such dir as its own
// entry, which the driver makes again, and the directory's other entries
// apart, so no entry lies below another.
func TestWriteOutsPublishesEmptyDirs(t *testing.T) {
	for name, skeletons := range stagings() {
		t.Run(name, func(t *testing.T) {
			r, work := newDirRun(t, skeletons, func(d string) {
				writeFileOf(t, filepath.Join(d, "sub", "x.txt"), "x")
				writeFileOf(t, filepath.Join(d, "y.txt"), "y")

				for _, e := range []string{"empty", filepath.Join("deep", "er")} {
					if err := os.MkdirAll(filepath.Join(d, e), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			})

			dropEmptyDirs(t, filepath.Join(work, "outs"))

			if err := r.writeOuts(stagedLocations(r)); err != nil {
				t.Fatal(err)
			}

			leaf := "s3://bucket" + work + "/outs/d/f/L0000/d"
			manifest := []published{
				{Path: "d/deep/er", Source: "external/2/er", Local: true, Dir: true},
				{Path: "d/empty", Source: "external/3/empty", Local: true, Dir: true},
				{Path: "d/sub", Source: leaf + "/sub"},
				{Path: "d/y.txt", Source: leaf + "/y.txt"},
			}

			if d := cmp.Diff(manifest, readManifest(t, "publish.json")); d != "" {
				t.Errorf("published tree's entries (-want +got):\n%s", d)
			}

			dropEmptyDirs(t, externalDir)
			publishManifest(t, "publish.json", "results", func(src string) string { return strings.TrimPrefix(src, "s3://bucket") })

			tree := map[string]string{"d/sub/x.txt": "x", "d/y.txt": "y", "d/empty/": "", "d/deep/er/": ""}
			if d := cmp.Diff(tree, publishedFiles(t, "results")); d != "" {
				t.Errorf("published tree (-mrp +got):\n%s", d)
			}
		})
	}
}

// dropEmptyDirs removes each dir below dir that holds no file, as a copy
// through an object store, which holds only files, loses it.
func dropEmptyDirs(t *testing.T, dir string) {
	t.Helper()

	var dirs []string

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && path != dir {
			dirs = append(dirs, path)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range slices.Backward(dirs) {
		if names, err := os.ReadDir(d); err == nil && len(names) == 0 {
			if err := os.Remove(d); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// writeFileOf writes content to a file at path, and returns path.
func writeFileOf(t *testing.T, path, content string) string {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}
