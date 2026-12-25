# How mro2nf works

mro2nf is two programs. `mro2nf` turns a `.mro` into a Nextflow project once.
`mre` runs inside every task of a run: it builds a stage's inputs, runs the
stage as `mrp` runs it, and hands its outputs back to Nextflow. This page
explains each mechanism and links to the code that implements it.

## The contract

Faithfulness means two things:

1. **The stage ABI.** Each stage job receives `_args` and writes `_outs` in the
   byte shape Martian's adapter expects, with the `_jobinfo` `mrp` writes.
2. **The outputs.** A run publishes the same `outs/` tree and
   `pipeline_outs.json` as `mrp`, on every run, in a fixed order, stable under
   `-resume`, and fails loudly rather than diverge.

Everything between stage jobs (binding, forking, gathering, disabling,
staging) is free to be ordinary Nextflow: channels, joins and `path` inputs.
mro2nf does not replicate Martian's orchestration. It does reuse Martian's code
for every value Martian decides, so it never re-derives one.

| Concern | Owner |
|---|---|
| Scheduling, staging, caching, retries, publishing | Nextflow |
| Which stage runs where, and which outputs each instance reads | the topology `mro2nf` computes ([`internal/cg/topology.go`](../internal/cg/topology.go)) |
| Binding, projection, forks, gates, types, `_args`, `_outs`, `_jobinfo` | `mre`, through Martian's own functions |
| JSON values | `mre` only; the driver carries them as opaque base64 records |

The driver, the Groovy in `main.nf` and `stage.nf`, joins records by key and
looks values up in them. It parses no JSON a stage wrote, because Groovy's JSON
reader changes numbers (`1e6` becomes `1E+6`; 2^63 wraps). `mre` decodes every
value with `json.Number` ([`internal/types/object.go`](../internal/types/object.go)).

## Transpile time

```mermaid
flowchart LR
    mro["pipeline.mro"] -->|cg.ReadSource| src["Source<br/>declarations, call,<br/>invocation data"]
    src -->|Source.Witness| wit["witness call graph<br/>every node any<br/>invocation can run"]
    wit -->|Graph.Topology| topo["Topology<br/>fork roots, reads,<br/>gates, preflights"]
    topo -->|cgnf.Emit| proj["main.nf, subworkflows/,<br/>stage.nf, configs, _assets/"]
```

**Compile.** [`cg.ReadSource`](../internal/cg/source.go) parses the entry and
[`Graph`](../internal/cg/graph.go) builds its call graph with Martian's
`syntax` package, the step `mrp` runs before it makes a pipestance. A pipeline
`mrp` refuses is refused with `mrp`'s message.

**Witness.** The run's inputs are launch parameters, so the transpile cannot
know the invocation. [`Source.Witness`](../internal/cg/source.go) compiles a
made-up one: every collection two elements long, nested ones of different
lengths, every bool `false`, nothing null. Its call graph holds every node and
fork root a real invocation can have. Variants add the shapes Martian builds
only for some values ([`addVariants`](../internal/cg/variants.go)): one input
null, one flag true, uniform nested lengths, and for each distinct set of gates,
every input at once that leaves those gates alone. The last finds a stage that
drops a fork root only when several flags are true, without compiling each
combination of flags. A call that takes nothing of its fork but a flag of an
entry collection runs once where those flags agree, so where a witness whose
flags differ element to element forks a node on more roots, the project is
wired by that one. At run time PLAN checks the real invocation fits
([`Topology.Covers`](../internal/cg/topology.go)).

**Topology.** [`Graph.Topology`](../internal/cg/topology.go) reduces the call
graph to what tasks exchange:

- per node: its fork roots, the outputs of other nodes it reads, the stages
  that gate it, the preflights it waits for;
- per fork root: what fixes its forks, the entry or a stage, found by walking
  Martian's compiled split source as `mrp`'s fork expansion does. Over a
  literal of several stages' collections, each stage fixes the forks of its
  own elements. Those of the others are written by whatever fixes the
  innermost map call around them, a stage or the entry, so they run though
  the literal's stages are disabled.

Each read carries [`ReadPattern`](../internal/cg/align.go)s that say which
upstream instances a reader instance reads. A split over another map call's
outputs is *aligned*: fork *i* of the reader reads fork *i* of the upstream,
never all N. A merge reads the forks `mrp`'s `getParts` takes
([`Graph.mergeCounted`](../internal/cg/merge.go)). Shapes the tasks cannot
exchange, such as a fork whose collection comes from two stages, fail the
transpile.

**Emit.** [`cgnf.Emit`](../internal/cgnf/cgnf.go) writes the project:

- `stage.nf`, a fixed module ([`assets/stage.nf`](../internal/cgnf/assets/stage.nf)):
  the processes `STAGE`, `STAGE_SPLIT`, `STAGE_MAIN`, `STAGE_JOIN`, `OUTS`, and
  sub-workflows that wire one node (`GATE`, `READ`, `GATHER`, `CHUNKS`,
  `JOIN`, …). Each node includes the processes under its call's name and its
  phase's.
- `main.nf`: PLAN, a few lines per node of the entry pipeline, a call per
  sub-pipeline, OUTS and the workflow outputs. `subworkflows/` holds a workflow
  per sub-pipeline call, nested as the calls are.

A process's fully qualified name, its workflows' and its own, is part of
Nextflow's cache key, so it is a function of the Martian path alone
([`names.go`](../internal/cgnf/names.go)): no node's position, no size and no
other call may enter it, or an unrelated edit re-runs the stage. The JVM caps a
workflow at 64 KiB of code and a call at 255 arguments, so a pipeline can
outgrow one workflow ([`scope.go`](../internal/cgnf/scope.go)). Then its
processes stay in it and only the wiring between them moves to workflows that
hold no process ([`unwire.go`](../internal/cgnf/unwire.go)). A pipeline of
hundreds of direct stage calls outgrows even that and is cut into parts, whose
names do enter. More than 200 channels pass into a workflow as lists.
The rest of the project:

- `nextflow.config` and `conf/`: the profiles, the retry policy and the GPU
  rule ([`config.go`](../internal/cgnf/config.go)); `package.sh` for
  HealthOmics ([`healthomics.go`](../internal/cgnf/healthomics.go)).
- `_assets/`: a copy of the `.mro` files, so PLAN and OUTS need no code.

## Run time

```mermaid
flowchart LR
    PLAN["PLAN<br/>mre plan"] --> S1["stage task<br/>mre stage"]
    PLAN --> S2["stage task"]
    S1 -->|outs, forks, gates| S3["stage task"]
    S2 --> S3
    S3 --> OUTS["OUTS<br/>mre outs"]
    OUTS -->|manifest| PUB["workflow outputs<br/>copy each file from<br/>the task that wrote it"]
```

A run has PLAN, one task per job `mrp` would run, and OUTS. The driver
enumerates instances, decides gates and joins reads between them.

**PLAN** ([`cmd/mre/plan.go`](../cmd/mre/plan.go),
[`internal/cg/plan.go`](../internal/cg/plan.go)) refuses an `mre` of another
build than the `mro2nf` that transpiled the project
([`internal/buildinfo`](../internal/buildinfo)). It overlays the launch values
on the invocation, rebuilds the call as `mrp` does (`core.BuildCallAst`),
compiles it, checks it against the topology, and vets the file inputs. It
writes the call every task compiles, a record per node (spec digest, static
gates, resources and profiles under `--mro2nf_overrides`), the entry files,
and the forks of every entry-fed root.

**Instances.** An instance is one node at one fork, keyed by its ordinal in
each of its roots ([`internal/cg/record.go`](../internal/cg/record.go)). An
entry-fed root's forks come from PLAN, a stage-fed root's from the elements its
producers posted. The driver joins channels on these keys.

**Gates.** A disable binding is decided on the driver from PLAN's record and
the gates each gating stage posted: those of its own fork, or of the fork its
own is aligned with where a map call splits another's flags. A disabled
instance runs no task and reads as null downstream, as in Martian's call graph.
A gate another stage decides about the collection a map call splits, as over the
outs of a gated map call, is decided the same way: the collection's stage posts
the forks without waiting for the gate, which disables every node forked on them
([`countWalk.overRoot`](../internal/cg/graph.go)).

**Reads.** An instance gets only what its `_args` read of each upstream: an
output, or the member of a struct output a reference such as `X.o.member`
names, at any depth and through arrays, maps and forks
([`internal/cg/items.go`](../internal/cg/items.go)). Each such item is posted
on its own, so a reader of one file of a struct stages that file. An item that
holds no file and whose JSON is at most 4 KiB
([`cg.MaxValueBytes`](../internal/cg/values.go)) travels as a value record in
the channel. Any other is a staged bundle. A `string` a reader takes as a file,
or a struct taken as one with fewer files, is an item of its own, with the
files that reader takes. All items of a post travel in one channel, so they add
no edge to Nextflow's graph; the reader's `READ` picks them by name.

**Rows.** A map call over a row of a stage's nested output (`map call USE(f =
split self.fs)` within a map call over `split ROWS.fss`) reads its element of
the row, not the row. `ROWS`'s post writes, per fork, the element at its index
of each collection; the row's own fork without the row, for nodes that do not
read it; and how many forks each row fixes
([`internal/cg/counts.go`](../internal/cg/counts.go)). Where nodes take
different members of an element, a struct, the post writes it once per set of
members, each with the others null, a file two of them hold only once
([`internal/cg/members.go`](../internal/cg/members.go)): a call over a row's
files that also takes the row's id stages none of the other files, whatever
else reads the row. The launch values can change which members a call takes, so
PLAN's record of a node names the elements it takes in the run
(`PlanNode.Takes`), and the driver picks those. `mrp` counts a map
call's forks by resolving the collection they come from; a stage that gathers
them is given the count instead, and fails if it has neither the count nor a
gate that explains why there is none.

Over rows zipped from two stages (`map call ROW(as = split A.xss, bs = split
B.xss)`), `A` fixes the forks of `ROW` and `B` those of a call over `self.bs`.
`B` does not wait for `A`, as under `mrp`: its post writes the forks of every
row it holds, by the row's index, and the driver gives each fork of `ROW` the
row at its index ([`internal/cg/rowfed.go`](../internal/cg/rowfed.go), `ROWS`
in `stage.nf`). A row no fork of `ROW` takes is dropped; one `B` lacks fails the
run, as it does under `mrp`.

**Split stages.** The split task writes chunk definitions and a
`resources.tsv` that sizes each chunk and the join. Each chunk is a task; the
join waits for all of them with `groupTuple` on a `groupKey` of the chunk
count, and fails the run if the count differs.

**OUTS** ([`internal/cg/outs.go`](../internal/cg/outs.go)) stages only
skeletons of the bundles the pipeline outs read: paths and records, no file
bytes. It runs Martian's `Pipestance.PostProcess` over them, writes
`pipeline_outs.json` and a manifest, and the workflow outputs copy each file
once, from the task that wrote it. A file no task wrote it copies first, by its
bytes, as the run may publish over it: an earlier run's output given to this one.
It is held (`HELD` in `stage.nf`) until every instance any node took has posted,
whether the outs read that node or not, so a failed run publishes nothing, as
`mrp` writes no `outs/`.

**Cache keys.** Every stage task keys on the run's call, its node's spec digest
and resources, the mro2nf build, its staged inputs and value records, and the
launch parameters its script reads, carried in its `meta` input
([`gen.go`](../internal/cgnf/gen.go)). A changed entry value re-runs every
task, as `mrp` refuses to resume a changed invocation. Every staged list is
sorted by instance key or chunk name, never completion order. A stage process
emits its small values as `env` outputs, not `eval` ones: Nextflow 26.04 keys a
task on a number it gives each `eval` output by the modules loaded before it
([nextflow#7572](https://github.com/nextflow-io/nextflow/issues/7572)).

**Code drift.** A stage task compiles the call over the code at its
transpile-time path. If its node's spec digest differs from PLAN's, the task
fails (`cg.ErrSpecDrift`), so a stale image or edited `.mro` never runs.

### A fork and a split

`map call SAMPLE(x = split self.xs)` over a split stage `COUNT`, then a map
call `REPORT(c = split SAMPLE.c)` over its outputs, with two elements:

```mermaid
flowchart LR
    PLAN --> SP0["COUNT split<br/>fork 0"] & SP1["COUNT split<br/>fork 1"]
    SP0 --> M00["chunk 0"] & M01["chunk 1"]
    SP1 --> M10["chunk 0"]
    M00 & M01 --> J0["COUNT join<br/>fork 0"]
    M10 --> J1["COUNT join<br/>fork 1"]
    J0 --> R0["REPORT fork 0"]
    J1 --> R1["REPORT fork 1"]
    R0 & R1 --> OUTS
```

PLAN fixes the forks from the entry array. Each fork's split decides its own
chunk count. The read of `SAMPLE.c` is aligned, so `REPORT` fork *i* stages
only `COUNT` fork *i*'s output. Every box is a job `mrp` also runs, except
PLAN and OUTS.

## The `mre stage` task

`mre stage -phase split|main|join` ([`cmd/mre/stage.go`](../cmd/mre/stage.go))
compiles the call graph once and runs three steps:

1. **Args.** It resolves the instance and its `_args` from what the task
   staged, with Martian core's per-instance resolution
   ([`internal/mrcore`](../internal/mrcore)) and Martian's binding,
   projection and `FilterJson` ([`internal/cg/resolve.go`](../internal/cg/resolve.go)).
   `internal/mrcore` is core's source at the pinned commit, adapted to read
   staged records; an output the task did not stage fails loudly.
2. **Job.** [`internal/job`](../internal/job) writes the metadata `mrp` writes
   (`_args`, `_jobinfo`, the files and journal directories) with Martian's
   writer, sets `mrp`'s thread variables, and runs `py` and `comp` stages under
   `mrjob` with `mrp`'s argv, `exec` stages directly. `mrjob` exits 0 however
   the stage ends, so `mre` reads the outcome: `_assert` exits 42, an error
   `mrp` retries 75 ([`retry.go`](../internal/job/retry.go)), any other 1.
   Each job is granted resources as `mrp` grants them in the profile's jobmode
   ([`Runtime.Resources`](../internal/job/resources.go)).
3. **Post** (a join, or a stage that does not split). It validates the outputs
   with Martian's `ValidateOutputs` and writes, one by one, only the outputs
   and members of outputs a reader reads, the fork elements of each root the
   stage feeds, each with only the files the types its readers take it as hold,
   and the instances its outputs disable ([`internal/cg/post.go`](../internal/cg/post.go)).

## Moving files

A task sees only what Nextflow stages into it. [`internal/shim`](../internal/shim)
moves typed values and their files between tasks; `internal/fileio` writes
files and records with `mrp`'s modes.

- **Bundles.** A bundle is a directory: `data.json` with each file leaf
  replaced by a marker `@mre:file:f/L<nnnn>/<basename>`, and the files under
  `f/`. [`internal/types`](../internal/types) walks Martian's compiled types to
  find the file leaves, so no string is guessed to be a path. A user string
  that starts with `@mre:` is escaped. Leaves keep the basename `mrp` passes.
- **Origins.** Each leaf records the absolute path it was first written at. A
  file reached by several outputs is one file, published as `mrp` publishes it.
- **References.** A task that passes on a file it staged names it by
  reference, `@mre:ref:<origin>`, instead of copying it. The reader stages it
  from the producer's work directory, so a file is uploaded once. A file
  several chunk definitions name is written in the first and named by
  reference in the rest, and a job reads a file at one path whichever of its
  args, chunk definitions and chunk outs name it.
- **Linked args.** A task links its args' leaves below its args directory
  rather than copying them.
- **Shapes.** An object store keeps no empty directory, dangling link, named
  pipe or socket, and a link to a directory that holds it has no finite copy,
  so a bundle records them beside the leaf and each reader restores them. No
  task opens a pipe or a device, whose read may never end.
- **Confinement.** A stage may name in its outputs a file it did not write and
  was not given, such as a path it read from a config file. Where every task
  sees the host's files, that file stays the path it is, as under `mrp`. One
  the stage wrote or linked itself is copied in, as it need not outlive the
  stage. A change time after the instance's first job began tells it, of the
  file or of any entry of a directory; the split records that start in the
  chunks dir its chunks and join stage, so it is in no task's script. Under
  `--mro2nf_confine` and on the container profiles either fails the task, since
  another task would not see the path and copying would take in a file the run
  was not given.
- **Unwritten outputs.** An output that names nothing stays its path, and is
  null when published. A bundle lists such leaves, so a stage may pass one on;
  any other that the task cannot tell from a file out of its sight fails it
  under `--mro2nf_confine`, as does one in another task's scratch dir on every
  profile.
- **Read-only roots.** Paths into the pipeline's code, the S3 mount, an input
  read in place and the dirs of `--mro2nf_input_roots` stay paths on every
  profile. PLAN, itself a task, refuses an input root it sees no file under, so
  a root one profile does not mount fails at the run's start.

## Martian code reused

`go.mod` pins `github.com/martian-lang/martian`. mro2nf calls its compiler,
types, `core.BuildCallAst`, `ReadOverrides`, `ApplyResourceOverrides`,
`GetProfile`, `ValidateOutputs`, `PostProcess` and `NewMetadata`, and builds
`mrjob` from it. Five parts are copies, each held to the module by a test: the
Python adapters in `vendor-martian/python` (`TestVendoredMartianMatchesModule`),
the retry patterns (`TestRetryPatternsMatchModule`), the job-manager settings
(`TestJobSettingsMatchModule`), its profiles (`TestJobProfilesMatchModule`)
and `internal/mrcore` (`TestMrcoreMatchesCore`,
with every adaptation listed in
[`test/thirdparty/mrcore_test.go`](../test/thirdparty/mrcore_test.go)).

## The overhead rule

Orchestration cost must be O(pipeline size + data), never growing with fork
width or chunk count:

- tasks are PLAN, one per `mrp` job, and OUTS;
- the plumbing task count is the same at every width;
- each stage task stages only the upstream outputs its `_args` read.

`make bench` runs the [`bench/`](../bench) fixtures at two widths and fails
when the plumbing task count differs between widths, a lane's stage tasks
differ from `mrp`'s job count, the most bytes one stage task stages grows with
the width, a file is copied or uploaded once more per fork, a plumbing task
touches a published file's bytes, or a lane exceeds `bench/baseline.json`.
`make test-scale` runs the shapes but `chain`, `mapgather`, `maprows`,
`memberreads` and `rowmembers`, and a wide fan-in, at up to 10,000 forks or chunks.
`make gen-diff` and `TestCorpusStubDiff` hold every run's stage tasks to the
jobs `mrp` ran. `TestStandInStagesOnlyWhatItReads` holds to the staging rule
every fixture and every invocation of the real-world `.mro` corpus
(`testdata/corpus`, `make test-corpus`) its stand-in can run; `standInSkipped`
lists the others.

## Divergences

Every known difference from `mrp` is an entry of
[`test/e2e/divergences.json`](../test/e2e/divergences.json), with its reason
and tests. The differential tests excuse a difference only through an entry,
and [Divergences](divergences.md) is generated from it.

## Packages

| Package | Holds |
|---|---|
| [`cmd/mro2nf`](../cmd/mro2nf) | the transpiler CLI |
| [`cmd/mre`](../cmd/mre) | the runtime shim: `plan`, `stage`, `outs` |
| [`internal/cg`](../internal/cg) | the call graph: source, witness, topology, plan, resolver, posts, pipeline outs |
| [`internal/mrcore`](../internal/mrcore) | Martian core's per-instance resolution, adapted to staged records |
| [`internal/cgnf`](../internal/cgnf) | the project emitter |
| [`internal/job`](../internal/job) | one job through `mrjob`, as `mrp` runs it |
| [`internal/types`](../internal/types) | the file-leaf walk over Martian's compiled types |
| [`internal/shim`](../internal/shim) | bundles, markers, origins, shapes, confinement |
| [`internal/fileio`](../internal/fileio) | file and record writers with `mrp`'s modes |
| [`internal/buildinfo`](../internal/buildinfo) | the build name a project records and PLAN checks |
