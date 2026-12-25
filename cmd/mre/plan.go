package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/eunmann/mro2nf/internal/buildinfo"
	"github.com/eunmann/mro2nf/internal/cg"
	"github.com/eunmann/mro2nf/internal/fileio"
	"github.com/eunmann/mro2nf/internal/job"
	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/core"
	"github.com/martian-lang/martian/martian/syntax"
	"github.com/martian-lang/martian/martian/util"
)

var (
	// errBuild reports a project transpiled by another mro2nf build than this
	// mre's, whose flags and records the project's tasks may not match.
	errBuild   = errors.New("the project and mre are different mro2nf builds")
	errNoInput = errors.New("entry value for no input of")
)

const inputRootsUsage = "colon-separated read-only dirs every task sees at the same path, whose files an entry value or a stage output names as they are, with no copy"

// planFlags are `mre plan`'s inputs and outputs.
type planFlags struct {
	entry, values, mropath, call, nodes, roots, leaves, files, work string
	overrides, psid, s3Mount, runWork, codeMropath, pipelines       string
	build, profile, launch, inputRoots                              string
	hostInputs, hostInPlace, remoteInputs                           bool
	local                                                           job.Pool
}

func (f *planFlags) define(fs *flag.FlagSet) {
	fs.StringVar(&f.entry, "entry", "", "the transpiled entry .mro")
	fs.StringVar(&f.build, "build", "", "the mro2nf build that transpiled the project, which must be this mre's (mre version)")
	fs.StringVar(&f.values, "values", "", "JSON file of {input: value} entry values; a null sets the input to null, and an input it leaves out keeps the transpiled value")
	fs.StringVar(&f.mropath, "mropath", "", "colon-separated include path")
	fs.StringVar(&f.overrides, "overrides", "", "the run's mrp --overrides file")
	fs.StringVar(&f.profile, "profile", "", "the run's mrp --profile, which must disable profiling or name a profile")
	fs.StringVar(&f.psid, "psid", "", "the pipestance id, whose fqnames the overrides walk, as mrp requires it: letters, digits, '-' and '_'")
	fs.StringVar(&f.call, "call", "call", "file to write the run's call into, base64 of the gzip of the call as mrp's invocation generator builds it")
	fs.StringVar(&f.nodes, "nodes", "nodes", "file to write one line per witness node into: fqid digest off disabled-keys cpus mem-gb overrides collapsed-roots disabled-key-roots vmem-gb element-dirs")
	fs.StringVar(&f.roots, "roots", "roots", "file to write one line per fork of every entry-fed fork root into: root key record index-token")
	fs.StringVar(&f.leaves, "leaves", "leaves", "file to write one line per entry file value a task stages into: index base64-value")
	fs.StringVar(&f.files, "files", "files", "file to write one line per instance group that stages entry files into: fqid fork-key indices")
	fs.StringVar(&f.codeMropath, "code-mropath", "", "colon-separated include path the stage tasks find the pipeline's code on, whose version every job's _jobinfo records")
	fs.StringVar(&f.pipelines, "pipelines", "pipelines", "file to write the pipelines' version found on -code-mropath into, as mrp finds it at its start")
	fs.BoolVar(&f.hostInputs, "host-inputs", true, "an entry file value may name a head-node path")
	fs.BoolVar(&f.hostInPlace, "host-in-place", false, "every task reads a head-node path in place, as the tasks run on the host's filesystem; otherwise it is staged")
	fs.StringVar(&f.runWork, "run-workdir", "", "the run's work dir, which no head-node path read in place may be or hold")
	fs.StringVar(&f.launch, "launch-dir", "", "the dir the run was launched in, where this task can read it: a relative input that is a pipeline output is refused only when it names a file there")
	fs.BoolVar(&f.remoteInputs, "remote-inputs", false, "an entry file value may name a URI of any scheme, not only s3")
	fs.StringVar(&f.s3Mount, "s3-mount", "", "the root every task may mount input buckets under, read-only: an s3://<bucket>/<key> entry file value whose bucket is a directory there is <root>/<bucket>/<key>, which no task stages; any other is staged")
	fs.StringVar(&f.inputRoots, "input-roots", "", inputRootsUsage)
	fs.StringVar(&f.work, "work", ".", "scratch dir")
	definePool(fs, &f.local)
}

// runPlan starts a run: it refuses a project another mro2nf build
// transpiled than this mre's, then rebuilds the invocation from the transpiled
// entry and the run's entry values as mrp builds an invocation from its
// JSON form, compiles it as mrp does, so mrp's refusals fail the run before
// any stage starts, and checks its call graph is within the witness's, and
// that every entry file value is one the run may read: a head-node path
// read in place under -host-in-place, one the -s3-mount root shows, an
// s3:// one of a bucket that root shows rewritten to its path there, and
// any other staged. It writes the call every task compiles, each witness
// node's spec digest, disabled instances and entry files, the forks of
// each entry-fed root, and the pipelines' version every job records.
func runPlan(_ context.Context, argv []string) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)

	var f planFlags

	f.define(fs)

	if err := fs.Parse(argv); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	if err := f.checkRun(); err != nil {
		return err
	}

	over, err := readOverrides(f.overrides)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	mount, err := shim.ParseMount(f.s3Mount)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	paths := filepath.SplitList(f.mropath)

	src, err := cg.ReadSource(f.entry, paths)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	inv, err := overlayInvocation(src, f.values, paths)
	if err != nil {
		return err
	}

	if inv, err = cg.MountEntryValues(src, inv, paths, mount); err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	inputs, err := shim.ParseInputRoots(f.inputRoots)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	in := cg.ReadInPlace{Mount: mount, Inputs: inputs, Host: f.hostInPlace, Launch: f.launch}
	if err := in.VetInputRoots(f.runWork); err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	p, err := cg.MakePlan(src, inv, paths, f.work, in)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	if err := f.vetLeaves(p.Leaves, in); err != nil {
		return err
	}

	if err := f.writeEntryFiles(p); err != nil {
		return err
	}

	return f.write(p, job.Runtime{PSID: f.psid, Overrides: over, Local: f.local})
}

// checkBuild refuses a project that build transpiled when it is not this
// mre's.
func checkBuild(build string) error {
	if mine := buildinfo.Version(version); build != mine {
		return fmt.Errorf("%w: project transpiled by %s, mre is %s; run the project with the mre of the build that transpiled it, or transpile it again with this build's mro2nf", errBuild, build, mine)
	}

	return nil
}

// checkRun refuses a project another build transpiled, and a run mrp
// would not start: one with no entry, or a psid, pool or profile mode mrp
// refuses.
func (f *planFlags) checkRun() error {
	if f.entry == "" {
		return errNoEntry
	}

	if err := checkBuild(f.build); err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	if err := util.ValidateID(f.psid); err != nil {
		return fmt.Errorf("plan: psid: %w", err)
	}

	if err := f.local.Check(); err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	if err := job.CheckProfile(core.ProfileMode(f.profile)); err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	return nil
}

// vetLeaves refuses an entry file value the run may not read: one under
// the mount the mount does not show or under an input root that names
// nothing, a head-node path where the tasks do not see it or that holds the
// work dir, and a staged one the run may not stage.
func (f *planFlags) vetLeaves(leaves []cg.EntryLeaf, in cg.ReadInPlace) error {
	for _, l := range leaves {
		var vet error

		switch {
		case in.Mount.Holds(l.Value):
			vet = cg.VetMountedLeaf(l, in.Mount)
		case in.HoldsInput(l.Value):
			vet = cg.VetRootLeaf(l)
		case l.InPlace:
			vet = cg.VetHostLeaf(l, f.hostInputs, f.runWork)
		default:
			vet = cg.VetEntryLeaf(l, f.hostInputs, f.remoteInputs)
		}

		if vet != nil {
			return fmt.Errorf("plan: %w", vet)
		}
	}

	return nil
}

// writeEntryFiles writes the run's entry file values a task stages, each by
// its index, and per node and fork of the roots PLAN writes, those its
// instance there stages, "-" for none, and by the pipeline's fqid, those
// OUTS stages.
func (f *planFlags) writeEntryFiles(p cg.Plan) error {
	var leaves, files strings.Builder

	for i, l := range p.Leaves {
		if !l.InPlace {
			fmt.Fprintf(&leaves, "%d %s\n", i, base64.StdEncoding.EncodeToString([]byte(l.Value)))
		}
	}

	for _, n := range append(slices.Clone(p.Nodes), p.Outs) {
		for _, pf := range n.Files {
			ids := make([]string, len(pf.Leaves))
			for i, x := range pf.Leaves {
				ids[i] = strconv.Itoa(x)
			}

			fmt.Fprintf(&files, "%s %s %s\n", n.Fqid, orDash(pf.Key), orDash(strings.Join(ids, ",")))
		}
	}

	if err := writeText(f.leaves, leaves.String()); err != nil {
		return err
	}

	return writeText(f.files, files.String())
}

// overlayInvocation is the source's invocation with the run's entry values
// over its own: a string for a scalar input parsed as its declared type, as
// a command-line param is a string, a null as the null literal mrp's
// invocation takes, and a split input's value in Martian's invocation form,
// {"split": v}, whose v the rebuilt call splits. An input the values leave
// out keeps the source's value; a value of no input is an error.
func overlayInvocation(src cg.Source, valuesFile string, mroPaths []string) (*core.InvocationData, error) {
	inv := *src.Invocation
	inv.Args = maps.Clone(src.Invocation.Args)

	if valuesFile == "" {
		return &inv, nil
	}

	raw, err := os.ReadFile(valuesFile)
	if err != nil {
		return nil, fmt.Errorf("read values: %w", err)
	}

	over, err := rawToMap(raw)
	if err != nil {
		return nil, fmt.Errorf("decode values: %w", err)
	}

	params, tbl, err := src.InParams(inv.Call, mroPaths)
	if err != nil {
		return nil, fmt.Errorf("plan: entry params: %w", err)
	}

	for _, k := range slices.Sorted(maps.Keys(over)) {
		if !slices.ContainsFunc(params, func(p *syntax.StructMember) bool { return p.Id == k }) {
			return nil, fmt.Errorf("%w %s: %q", errNoInput, inv.Call, k)
		}
	}

	if err := splitOverrides(over, inv.SplitArgs); err != nil {
		return nil, err
	}

	unsplit := slices.DeleteFunc(params, func(p *syntax.StructMember) bool { return slices.Contains(inv.SplitArgs, p.Id) })
	if err := typeOverrides(over, unsplit, tbl); err != nil {
		return nil, err
	}

	for _, k := range slices.Sorted(maps.Keys(over)) {
		v, err := json.Marshal(types.Sorted(over[k]))
		if err != nil {
			return nil, fmt.Errorf("encode entry value %s: %w", k, err)
		}

		if err := cg.CheckValue(v); err != nil {
			return nil, fmt.Errorf("entry input %q: %w", k, err)
		}

		inv.Args[k] = v
	}

	return &inv, nil
}

func (f *planFlags) write(p cg.Plan, rt job.Runtime) error {
	call, err := encodeCall(p.Call)
	if err != nil {
		return err
	}

	if err := writeText(f.call, call); err != nil {
		return err
	}

	var nodes strings.Builder

	for _, n := range p.Nodes {
		off, at := "0", "-"
		if n.Off {
			off = "1"
		}

		if len(n.OffAt) > 0 {
			at = strings.Join(n.OffAt, ",")
		}

		res, vmem, err := nodeResources(rt, n)
		if err != nil {
			return err
		}

		fmt.Fprintf(&nodes, "%s %s %s %s %s %s %s %s %s\n", n.Fqid, orDash(n.Digest), off, at, res, positions(n.Collapse), positions(n.OffRoots), vmem, takes(n.Takes))
	}

	if err := writeText(f.nodes, nodes.String()); err != nil {
		return err
	}

	if err := writeText(f.pipelines, job.PipelinesVersion(filepath.SplitList(f.codeMropath))); err != nil {
		return err
	}

	return f.writeRoots(p.Roots)
}

// writeRoots writes the forks of every entry-fed root as one record
// whatever the number of roots, so PLAN's outputs and the driver's wiring
// of them stay fixed; each line leads with its root.
func (f *planFlags) writeRoots(roots map[string][]cg.PlanFork) error {
	var forks strings.Builder

	for _, root := range slices.Sorted(maps.Keys(roots)) {
		for _, pf := range roots[root] {
			fmt.Fprintf(&forks, "%s %s %s %s\n", root, cg.DottedKey(pf.Key), pf.Record, pf.Token)
		}
	}

	return writeText(f.roots, forks.String())
}

// takes is dirs, a node's PlanNode.Takes, as its record holds them: what
// each dir's elements are of, then the dir.
func takes(dirs map[string]string) string {
	ofs := slices.Sorted(maps.Keys(dirs))
	out := make([]string, len(ofs))

	for i, of := range ofs {
		out[i] = of + "," + dirs[of]
	}

	return orDash(strings.Join(out, ","))
}

// nodeResources is node n's record of its resources under the run's
// overrides: the cpus and memory in GB its first task, its split or its
// one main, is scheduled with, and the overrides file that gives its jobs
// what the run's gives them (Runtime.Override), which every task of the
// node hands mre stage, and whose split writes its chunks' and join's into
// the resources table they are scheduled by; and, apart, the first task's
// vmem in GB.
func nodeResources(rt job.Runtime, n cg.PlanNode) (string, string, error) {
	st := job.Stage{Fqid: n.Fqid, Using: job.Using(n.Stage), Split: n.Stage.Split}
	res := rt.Resources(st, st.Phases()[0], nil)

	over, err := rt.Override(st)
	if err != nil {
		return "", "", fmt.Errorf("plan: %w", err)
	}

	line := strings.ReplaceAll(string(over), " ", jsonSpace)

	return fmt.Sprintf("%d %s %s", job.CPUs(res), gigabytes(res.MemGB), orDash(line)), gigabytes(res.VMemGB), nil
}

// jsonSpace is JSON's escape of a space, which a node's overrides holds in
// place of each space, as its line's fields are space-separated: compact
// JSON holds a space only inside a string, where the escape decodes to it.
const jsonSpace = `\` + "u0020"

// positions is a node record's list of positions in a key, comma-joined,
// or "-" for none.
func positions(at []int) string {
	out := make([]string, len(at))
	for x, a := range at {
		out[x] = strconv.Itoa(a)
	}

	return orDash(strings.Join(out, ","))
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}

	return s
}

func writeText(path, text string) error {
	if err := fileio.Write(path, []byte(text)); err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	return nil
}
