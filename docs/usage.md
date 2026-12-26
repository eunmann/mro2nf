# Using mro2nf

Install mro2nf, transpile a Martian pipeline, and run it with Nextflow.

> [!NOTE]
> This page describes the `main` branch, which can be ahead of the latest
> release. For a release, read the docs at its tag; to follow this page,
> build [from source](#from-source).

## Requirements

| Need | For |
|---|---|
| Linux, amd64 or arm64 | everything: mro2nf ships and is tested on Linux only |
| Nextflow 26.04.0 or later, on Java 17 to 26; for local runs 26.10 or later, as an older one [can hang](#a-local-run-that-hangs) | running a project (`curl -s https://get.nextflow.io \| bash`) |
| Python 3 | `py` stages on the `standard` and grid profiles |
| Docker | the `docker` profile, and building images |
| `zip` | `package.sh`, which packages a HealthOmics workflow |
| Go 1.27 and `make` | building from source |

A project declares `manifest.nextflowVersion '!>=26.04.0'`, so an older
Nextflow refuses to run it. It needs Nextflow's default strict (v2) syntax
parser: under `NXF_SYNTAX_PARSER=v1`, Nextflow converts command-line values
before the run sees them (`--s 007` becomes the number `7`).

## Install

### From a release

Each [release](https://github.com/eunmann/mro2nf/releases) has an archive per
platform and a `SHA256SUMS` file:

```bash
tag=v1.2.3 platform=linux-amd64       # or linux-arm64
base=https://github.com/eunmann/mro2nf/releases/download/$tag
curl -fL -O "$base/mro2nf-$tag-$platform.tar.gz" -O "$base/SHA256SUMS"
sha256sum -c SHA256SUMS --ignore-missing
tar -xzf "mro2nf-$tag-$platform.tar.gz"
export PATH="$PWD/mro2nf-$tag-$platform:$PATH"
mro2nf -version
```

The archive holds three programs:

| Program | Role |
|---|---|
| `mro2nf` | the transpiler |
| `mre` | the runtime shim every task of a run calls |
| `mrjob` | Martian's job runner, which `mre` runs for `py` and `comp` stages |

Keep `mre` and `mrjob` in one directory: `mre` runs the `mrjob` beside it.
Releases after v0.6.0 carry build provenance. This checks that the release
workflow built an archive:

```bash
gh attestation verify "mro2nf-$tag-$platform.tar.gz" --repo eunmann/mro2nf \
    --signer-workflow eunmann/mro2nf/.github/workflows/release.yml
```

### From source

```bash
git clone https://github.com/eunmann/mro2nf
cd mro2nf
make install                          # into ~/.local/bin; PREFIX=<dir> for <dir>/bin
export PATH="$HOME/.local/bin:$PATH"
```

## Transpile

```bash
mro2nf [-o <dir>] [-mropath <path>] <pipeline.mro>
```

| Argument | Meaning |
|---|---|
| `<pipeline.mro>` | the entry file: the pipeline and the `call` `mrp` would run. The call's arguments are the run's default inputs. |
| `-o <dir>` | the project directory (default `out`): a new or empty one, or one holding a project mro2nf v0.6.0 or later emitted ([below](#the-generated-project)) |
| `-mropath <path>` | the `@include` search path, `:`-separated. Default: `$MROPATH`, else the entry's directory, as under `mrp`. |
| `-version` | print the version |

mro2nf compiles the pipeline with Martian's compiler, so it fails with
`mrp`'s message wherever `mrp` would refuse to start, and writes no project.
It also refuses:

- a shape whose data the tasks cannot exchange
  ([Feature coverage](feature-coverage.md));
- an entry input named `job_resources` or `mro2nf_*`, which the project
  defines itself;
- an entry input named with a Groovy or Nextflow keyword, such as `def` or
  `class`, which Nextflow's `params` block cannot declare (divergence
  `keyword-input`);
- a pipeline output published as `pipeline_outs.json`, the name of the outs
  JSON at the root of `results/`;
- a number literal `mrp` panics on: an int outside int64, a float beyond
  float64, or a `threads`, `mem_gb` or `vmem_gb` beyond float32.

> [!IMPORTANT]
> The project names the entry `.mro`, its includes and its stage code by
> their absolute paths at transpile time, and every profile runs the code
> from there. Don't move them; if you do, transpile again.

### The generated project

| File | Holds |
|---|---|
| `main.nf` | the parameters, PLAN, the stage calls, OUTS and the published outputs |
| `subworkflows/` | a workflow per sub-pipeline call, nested as the `.mro` nests them |
| `stage.nf` | the stage processes and the wiring every stage call uses |
| `nextflow.config`, `conf/` | the Nextflow floor, the settings every profile shares, the profiles |
| `nextflow_schema.json` | every parameter's type, default and description, in the nf-schema format |
| `package.sh`, `parameter-template.json` | the HealthOmics package |
| `_assets/` | a copy of the `.mro` files, which PLAN and OUTS compile |

Transpiling again into the same directory rewrites these files, edits included,
and removes the earlier project's modules in `subworkflows/` and
`_assets/mro/`. It leaves every other file, such as your `-c` configs, `work/`
and `results/`. mro2nf refuses any other directory that is not empty.

### Process names

A process is named by its stage call's path below the entry pipeline, with
`:` between the calls, and by the phase it runs:

| Martian job | Task in the log, trace and reports |
|---|---|
| `REPORT`, a stage that does not split | `REPORT_MAIN (fork0)` |
| `ALIGN`'s split, second chunk and join, in the pipeline call `COUNT` | `COUNT:ALIGN_SPLIT (fork0)`, `COUNT:ALIGN_MAIN (fork0 chnk1)`, `COUNT:ALIGN_JOIN (fork0)` |
| fork 2 of a map call; fork 1 of a map call in fork 0 of another | `(fork2)`, `(fork0.1)` |

- `CALL` is the name the call has in the `.mro`, its `as` name included.
- Forks count from 0 in `mrp`'s order, a map call over a map too.
- A pipeline call that would share a name with something else in the generated
  code, such as `READ`, `Count` or `ALIGN_MAIN`, has an underscore added:
  `READ_:ALIGN_MAIN`.
- AWS Batch cuts a job's name at 128 characters, which a deep call's path can
  pass. The trace's `native_id` is the job's id.

Only the path decides a name, so no edit elsewhere in the `.mro` changes it.
The exception is a pipeline of more than about 150 stage calls of its own (not
those of the pipelines it calls), which one Nextflow workflow cannot hold. Its
calls run in parts, `W0`, `W1`, …, that show in the names
(`COUNT:W1:ALIGN_MAIN`) and move when calls are added.

Select processes with `withName:`:

| Selector | Selects |
|---|---|
| `'ALIGN_MAIN'` | the chunks (or the one job) of every call named `ALIGN`, in any pipeline |
| `'COUNT:ALIGN_MAIN'` | those of the one call |
| `'ALIGN_(SPLIT\|MAIN\|JOIN)'` | every phase of `ALIGN` |
| `'COUNT:.*'` | every stage in the pipeline call `COUNT` |
| `'STAGE_MAIN'` | the chunks of every split stage; `'STAGE_SPLIT'` and `'STAGE_JOIN'` are the other phases, `'STAGE'` every stage that does not split |
| `'STAGE.*'` | every stage task, not PLAN or OUTS |

Where several match a process, one of a whole path overrides one of a call's
name, which overrides a `STAGE` one.

## Run

### A first run

This example transpiles a fixture of this repository, so run it from a clone:

```bash
mro2nf -o out testdata/split_test/pipeline.mro
cd out
echo '{"values": [5, 6, 7]}' > inputs.json
nextflow run main.nf -params-file inputs.json
cat results/pipeline_outs.json        # {"sum": 110}
```

The run has 8 tasks: PLAN, the split of `SUM_SQUARES`, one task per chunk
(3), its join, `REPORT`, and OUTS. `mrp` runs the same 6 stage jobs.

### Your own pipeline

From a shell where `mrp` runs the pipeline, as local tasks inherit its
environment:

```bash
mro2nf -mropath "$MROPATH" -o out my_run.mro   # the file you would pass mrp
cd out
nextflow run main.nf                           # with the call's own arguments
```

Give other inputs as [parameters](#pipeline-inputs). To run it in containers,
build [its image](#your-pipelines-image).

### Outputs

| Path | Holds |
|---|---|
| `results/` | `mrp`'s `outs/` tree and `pipeline_outs.json` |
| `work/` | one directory per task, with the job's metadata and logs |
| `.nextflow/`, `.nextflow.log`, `trace-<timestamp>.txt` | Nextflow's state, log and task trace |

A run publishes only once every stage has finished, so a failed run publishes
nothing, whichever stage failed. No run clears `results/`: after a failed
run it still holds the last successful run's outputs, and after a successful
one also any file only an earlier run published. Trust it only when
`nextflow run` exits 0, or give each run its own `-output-dir <dir>`. A run may
take a file there as an input: the run replaces the file only by an output of its
name, or of a directory's it is in, once every stage has finished.

`-output-dir <dir>`, or `outputDir = '<dir>'` in a `-c` config, publishes
elsewhere, an `s3://` prefix included.

With a work directory on an object store, use Nextflow 26.10 or later to publish
a stage's file or directory whose name ends in a space, a tab or a line break:
an older one fails the run, naming it.

### Resume

`nextflow run main.nf -params-file inputs.json -resume` reuses every task
whose inputs did not change.

- A changed entry value re-runs every task: every task reads the run's call.
- A changed `--mro2nf_psid` or `--mro2nf_profile` re-runs every task;
  `--mro2nf_monitor`, every stage task and OUTS; an overrides file, the
  stages whose resources or profiles it changes and the tasks after them.
- A changed `--mro2nf_mre` or `--mro2nf_input_roots` re-runs every task;
  `--mro2nf_mrjob`, `--mro2nf_adapters` or `--mro2nf_confine`, every stage task
  and OUTS.
- A `-c` change to `cpus` or `memory` re-runs nothing.
- An edit of the `.mro`, transpiled again into the same directory, re-runs the
  stages it changes, those that read them, PLAN and OUTS, and a stage of whose
  outputs it changes what other calls use: an output or struct member no call
  read before, or one a new or changed call splits over or is disabled by.
  Calls that are added, removed or reordered leave every other stage cached.
- A changed pipelines version, which stage code can read
  (`martian.get_pipelines_version()`), re-runs every stage task. As in `mrp`, it
  is the content of the `.version` file beside the `MROPATH` directory or, with
  none, `git describe --tags --dirty`. So in a git checkout the first
  uncommitted edit and each commit re-run everything. To keep the cache while
  you edit, write a fixed version to `.version`.
- An input read in place is keyed on its path; a staged input on its path,
  size and modification time (a directory's own, not its files'). Give
  changed data a new path, or run without `-resume`.

> [!WARNING]
> Nextflow does not see edits to stage code, so `-resume` reuses the outputs the
> old code wrote. After changing the code of a stage that has succeeded, run
> without `-resume`. A stage that failed has no outputs to reuse: fix its code
> and run with `-resume`.

### Clean up work/

`work/` keeps every run's intermediate files until you delete them. `results/`
holds copies, so deleting `work/` loses no output, only what `-resume` reuses:

```bash
nextflow log                          # list the runs
nextflow clean -f -before <run name>  # delete the tasks of the runs before it
nextflow clean -f <run name>          # delete one run's tasks
```

## Profiles

One project runs on every target; `-profile <name>` picks it.

| Profile | Runs on | Needs |
|---|---|---|
| `standard` (default) | the local host | `mre`, `mrjob`, Python 3 and the pipeline's code on the host |
| `slurm`, `sge`, `lsf`, `pbs` (Torque), `pbspro` | a grid scheduler | the same, on a filesystem the compute nodes share |
| `docker` | local Docker, a container per task | `--mro2nf_image` |
| `awsbatch` | AWS Batch over an S3 work directory | `--mro2nf_image` in ECR, `-work-dir s3://…`, `process.queue`, `aws.region` |
| `healthomics` | AWS HealthOmics | `./package.sh <image>@sha256:<digest>` |

[`deploy/awsbatch-cdk`](../deploy/awsbatch-cdk/README.md) deploys the AWS
resources both AWS profiles need, and walks through a run on each.

### Local and grid

These profiles run the host's `mre` and the pipeline's code in place, and read
absolute file inputs where they are. A grid profile sets only
`process.executor`; put the queue and other scheduler settings in a `-c`
config:

```groovy
// site.config
process.queue = 'long'
process.clusterOptions = '--account=lab'
params.job_resources = [highmem: '--partition=highmem']
```

Every job gets `process.clusterOptions`, and a stage's job the options
[`job_resources`](#job_resources) maps its `special` value to after them. A
`clusterOptions` in a `withName:` selector replaces both.

No live scheduler has run a project: the tests submit to a stand-in and check
the directives of each job.

#### Coming from an mrp jobmode

A `-c` config takes the place of `jobmanagers/<jobmode>.template`:

| `mrp` | `-c` config |
|---|---|
| `MRO_ACCOUNT` | the scheduler's flag in `process.clusterOptions`, such as `'--account=lab'` (Slurm) or `'-P lab'` (SGE) |
| `MRO_JOBRESOURCES` | [`params.job_resources`](#job_resources), each value a whole flag: `[gpu: '-l gpu=1']` where `mrp`'s SGE mode takes `gpu:gpu=1` |
| `#$ -pe <name>` in `sge.template` | `process.penv = '<name>'`. Without it, a job of more than one thread asks for `-l slots=N`, which a site may reject or ignore |
| other lines of a template | `process.queue`, `process.time`, `process.beforeScript`, or a flag in `process.clusterOptions` |
| `--mempercore=N` | the `cpus` below |
| the `sge`, `pbspro` and `torque` modes, which request `vmem_gb` as the memory | none: `sge`, `pbs` and `pbspro` do too |

```groovy
process {
    withName: 'STAGE.*' {
        cpus = { Math.max(meta.cpus, Math.ceil(meta.mem_gb / 8) as int) }  // --mempercore=8
    }
}
```

No profile runs Singularity, Apptainer or Podman, and none was tested.

### Docker

```bash
nextflow run main.nf -profile docker --mro2nf_image <image>
```

A `-c` config may name the image instead: `params.mro2nf_image = '<image>'`.

Each container runs as the invoking user with `HOME=/tmp`
(`process.containerOptions = '-u $(id -u):$(id -g) -e HOME=/tmp'`), so
`work/` stays yours. A `docker.runOptions` in a `-c` config adds to that; a
`process.containerOptions` replaces it. On rootless Docker set
`process.containerOptions = ''`: the container's root already is you.

Docker kills a container that exceeds its task's memory; `mrp` without
`--monitor` lets a job overrun its request.

### AWS Batch

Push the pipeline's image to ECR, built for the compute environment's
architecture. Name the queue, region and the tasks' IAM role (otherwise the
instance's) in a config:

```groovy
// batch.config
process.queue = '<job queue>'
aws.region = '<region>'
aws.batch.jobRole = '<job role ARN>'
```

```bash
nextflow run main.nf -profile awsbatch -c batch.config \
    --mro2nf_image <account>.dkr.ecr.<region>.amazonaws.com/<repo>:<tag> \
    -work-dir s3://<bucket>/work -output-dir s3://<bucket>/results
```

- Pass file inputs as `s3://` URIs; the profile refuses head-node paths.
- Keep `-output-dir` on S3: the default `results` publishes to the launch
  host.
- The profile limits submission and S3 transfers so a wide fan-out does not
  throttle AWS, retries a reclaimed Spot task, and polls job status every 2 s.

#### Reading S3 inputs in place

Where the instances mount an input's bucket read-only at `/mnt/s3/<bucket>`
(the example stack does, with Mountpoint for S3), the profile bind-mounts
`/mnt/s3` into every container and passes the stage
`/mnt/s3/<bucket>/<key>` instead of staging the file. Every task then sees one
path, as under `mrp`, so a stage may record it for a later stage to open.

- PLAN decides each input at run start: a mounted bucket is read in place,
  any other is staged. Every instance must mount the same buckets.
- A staged input's bucket must be readable by the tasks' role.
- A key no object has fails the run at its start. A key with an empty, `.`
  or `..` component is refused, as Mountpoint cannot show it.
- `-resume` keys a mounted input on its path: put new data under a new key.
- `--mro2nf_s3_mount <dir>`, or a `-params-file`, names another root. A `-c`
  config that sets the parameter must set `aws.batch.volumes` too, or the run
  fails at its start.

### AWS HealthOmics

Push the pipeline's image to a private ECR repository HealthOmics may pull from
(the example stack's allows it).

HealthOmics applies `standard`, the local profile, to a run that names none. So
`package.sh` builds a workflow whose own config is `conf/base.config`, the
`healthomics` profile's settings and the image pinned by digest, with no
profiles and no executor:

```bash
docker push <account>.dkr.ecr.<region>.amazonaws.com/<repo>:<tag>
IMAGE=$(docker inspect --format '{{index .RepoDigests 0}}' \
    <account>.dkr.ecr.<region>.amazonaws.com/<repo>:<tag>)
./package.sh "$IMAGE"            # writes workflow.zip
WF=$(aws omics create-workflow --engine NEXTFLOW --main main.nf \
    --definition-zip fileb://workflow.zip \
    --parameter-template file://parameter-template.json \
    --query 'id' --output text)
aws omics wait workflow-active --id "$WF"
aws omics start-run --workflow-id "$WF" --role-arn <role ARN> \
    --parameters file://inputs.json \
    --output-uri s3://<bucket>/omics-out
```

- `parameter-template.json` declares the pipeline inputs and
  `mro2nf_overrides`, all optional; a run's parameters can set nothing
  else, so none changes the image.
- HealthOmics' form of `-c` is a config in S3, which `start-run` takes as
  `--engine-settings '{"engineConfig": "s3://<bucket>/site.config"}'`. It
  overrides the workflow's own settings
  ([AWS docs](https://docs.aws.amazon.com/omics/latest/dev/workflow-definition-nextflow.html)),
  so it can change the image. No mro2nf workflow has run with one.
- Settings added to `nextflow.config` stay out of the package; put them in
  `conf/base.config` or `conf/healthomics.config`.
- A directory input is an `s3://` prefix ending in `/`.
- Outputs land at `<output-uri>/<run-id>/`: `pipeline_outs.json` and `mrp`'s
  `outs/` tree.

## Parameters

### Pipeline inputs

Each entry input is a parameter of the same name. Unset, it takes the value
in the `.mro`'s `call`. PLAN compiles the call with the launch values, so a
value changes forks, disabled calls and chunk counts as the same literal in
the `.mro` would under `mrp`.

| Value | How | Example |
|---|---|---|
| `int`, `float`, `bool`, `string` | command line or `-params-file` | `--n 5 --skip false` |
| array, map, struct | typed JSON or YAML in a `-params-file` | `{"values": [5, 6, 7]}` |
| `null` | a `-params-file` (`--n null` is the string `null`) | `{"n": null}` |
| an input the top-level `map call` splits | Martian's split form in a `-params-file` | `{"x": {"split": [4, 5]}}` |
| `file`, `path`, a `filetype` | an absolute path or an `s3://` URI | `--reads /data/r1.fastq` |
| an input named `_x` | `--_x=value` | `--_tag=x` |

- An undeclared parameter, such as a typo, fails the launch before any task.
- PLAN checks every value against its Martian type and fails naming the
  input, its type and the value.
- A whole-number float for an `int` (`{"n": 5.0}`) runs as the int, as
  `mrp` reads the literal `5.0`.

> [!CAUTION]
> Nextflow's JSON reader wraps an int beyond int64 (`9223372036854775808`
> becomes `-9223372036854775808`) and reads `-0.0` as `0.0` before mro2nf
> sees them (divergence `params-json-int-wrap`). A YAML params file or the
> command line keeps both.

`nextflow_schema.json` describes every parameter for launch forms. Nothing
loads it at launch; PLAN does the type checks.

### mro2nf options

| Parameter | Default | Effect |
|---|---|---|
| `--mro2nf_overrides <file>` | none | `mrp`'s `--overrides` file ([below](#mrp---overrides)) |
| `--mro2nf_localcores <n>`, `--mro2nf_localmem <GB>` | the host's cpus, 90% of its memory | `mrp`'s `--localcores` and `--localmem`, on `standard` and `docker` ([below](#how-a-job-is-sized)) |
| `--mro2nf_monitor true` | `false` | `mrp`'s `--monitor`: `mrjob` kills a job over its memory request |
| `--mro2nf_profile <mode>` | `disable` | `mrp`'s `--profile`: `cpu`, `line`, `mem`, `perf`, `pyflame` or `pyspy` profiles each job an overrides key does not ([below](#mrp---overrides)) |
| `--mro2nf_confine true` | `false` | fail a task whose output names a file outside its work directory; the container profiles set it |
| `--mro2nf_input_roots <dir>[:<dir>...]` | none | read-only directories every task sees at the same path ([below](#files-a-stage-names-but-did-not-write)) |
| `--mro2nf_image <image>` | none | the image every task runs in; the container profiles require it |
| `--mro2nf_mre <path>` | `mre` on `PATH` | the `mre` the tasks run |
| `--mro2nf_mrjob <path>` | the `mrjob` beside `mre` | the `mrjob` for `py` and `comp` stages |
| `--mro2nf_adapters <dir>` | the adapters `mre` embeds | Martian's adapters, holding `python/martian_shell.py` |
| `--mro2nf_psid <id>` | the call's name | `mrp`'s pipestance ID, which names each job in `_jobinfo` |
| `--mro2nf_allow_remote_inputs true` | `false` | accept file inputs with schemes other than `s3://` |
| `--mro2nf_s3_mount <dir>` | `/mnt/s3` on `awsbatch` | the root the instances mount input buckets under |

`--mro2nf_mre`, `--mro2nf_mrjob` and `--mro2nf_adapters` run the stages under
another Martian runtime, such as a vendor bundle's. A boolean option alone
(`--mro2nf_monitor`) means `true`.

Under confinement, an output path that every task sees stays a path, as under
`mrp`: one under the include path, a stage's code dir, an input read in place,
the S3 mount or an input root. Any other path into the image, such as a
library's data dir, fails the task where `mrp` keeps it. Unconfined, such a
path stays a path too.

### job_resources

`params.job_resources`, set in a `-c` config, maps a stage's `special` value to
its tasks' `clusterOptions` on a grid, like `mrp`'s `MRO_JOBRESOURCES`. They
follow the config's own `process.clusterOptions`:

```groovy
params.job_resources = [highmem: '--partition=highmem']
```

## Resources and retries

### How a job is sized

Each job is granted its request as `mrp` grants it in the jobmode the profile
runs as. The stage sees the grant in `_jobinfo`, `__threads`, `__mem_gb`,
`__vmem_gb` and `mrp`'s thread variables such as `OMP_NUM_THREADS`. The task
requests its threads rounded up, and its memory exactly on `standard` and
`docker`. Elsewhere it requests memory as `mrp`'s job templates do: rounded up
to whole GB, or on `lsf` to whole MB, and on `sge`, `pbs` and `pbspro` the
larger of `mem_gb` and `vmem_gb`.

| Profiles | Granted as `mrp`'s | Rule |
|---|---|---|
| `standard`, `docker` | local jobmode | from a pool, by default the host's cpus and 90% of its memory; an adaptive (negative) request gets the whole pool, and every request but `vmem_gb` is capped at it |
| grid, `awsbatch`, `healthomics` | cluster jobmode | a negative request gets its magnitude, threads round up, nothing is capped |

Unset, a job gets 1 thread, 1 GB, and `vmem_gb` 3 GB above its memory. A
split's chunks and join get the resources the split returned for them.

On `standard` and `docker`, `--mro2nf_localcores 8 --mro2nf_localmem 32` sets the
pool, as `mrp --localcores=8 --localmem=32` does: the most one job gets, and the
most the jobs running at once use. Pass them on the command line or in a
`-params-file`; a `-c` config is read too late. A config sets the two parts
itself, and the run warns if they differ:

```groovy
process.resourceLimits = [cpus: 8, memory: 32.GB]   // the most one job gets
executor { cpus = 8; memory = 32.GB }               // the most running at once
```

Under a cgroup quota, Nextflow counts the quota's cpus where `mrp` counts every
cpu, so set the pool to match `mrp`'s. An adaptive memory request is the one
grant that can differ: `mrp` grants what the host has free (divergence
`adaptive-memory-pool`).

### mrp --overrides

```bash
nextflow run main.nf --mro2nf_overrides overrides.json
```

PLAN reads the file with Martian's reader, so a key `mrp` does not know fails
the run before any stage. Each job's resources resolve as under `mrp`, into its
task and what the stage sees. A `*.profile` key, or `--mro2nf_profile` for a
job no key sets, profiles the job as under `mrp`: the stage's adapter profiles `cpu`, `line` and `mem`, and `mrjob` runs
`perf`, `pyspy` and `pyflame` from the task's `PATH`, logging and running the
job unprofiled without it. `line` also needs the Python package
`line_profiler`. The runtime image has none of these, so add them to your
pipeline's image. The profile lands in the job's metadata directory
([A task's work directory](#a-tasks-work-directory)). `force_volatile` has no
effect.

### Size one stage

A `withName:` selector sizes a stage's tasks without changing what the stage
sees:

```groovy
process {
    withName: 'ALIGN_MAIN' { memory = '8 GB'; cpus = 4 }        // each chunk of every ALIGN
    withName: 'COUNT:ALIGN_JOIN' { memory = '32 GB' }           // the join of COUNT's ALIGN
}
```

[Process names](#process-names) lists what a selector can match. Nextflow only
warns when a selector matches no process.

### Retries

A task is retried only for a failure that can pass on a second attempt, up to
twice (`mrp`'s `default_retries`), at the same cpus and memory:

| Exit | Meaning | Retried |
|---|---|---|
| 42 | the stage failed an `ASSERT` (`martian.exit`) | no |
| 75 | a failure `mrp` retries: an `_errors` line matches a `retry_on` pattern of `mrp`'s `jobmanagers/retry.json` (a signal, `ENOMEM`, a scheduler failure) | yes |
| 104, 130–145 | the executor killed the task or stopped it at a time limit (137: out of memory) | yes |
| none (`-` in the trace) | the job began and left no exit code, as on a grid node that died | yes |
| 1 | a stage exception, or a failed `mre` step | no |

Any other failure ends the run at once. A `-c` config may set another
`process.errorStrategy`, and whichever it is, a run with a failed stage
publishes nothing and exits non-zero:

- `'finish'` lets the tasks already running end first, so `-resume` reuses them.
- `'ignore'` runs every stage that does not need the failed one's outs, then
  fails.

Either replaces the retries above.

A retry of a stage that deleted its file input may fail before the stage
runs, where `mrp` runs it (divergence `stage-deletes-input`): Martian
requires stages not to alter their inputs.

`process.maxRetries = N` in a `-c` config is `mrp --autoretry=N`. mro2nf has
no `--auto-adjust-memory`; this config raises memory on each retry instead:

```groovy
process {
    withName: 'STAGE.*' { memory = { "${Math.ceil(meta.mem_gb * task.attempt) as int} GB" } }
}
```

### GPU stages

A stage whose `special`, as `mrp` resolves it, is `gpu` or `gpu:N` requests 1
or N GPUs (`accelerator`). For a split's chunks and join that is the
`__special` the split returned.

- **AWS Batch** adds a GPU requirement to the job. One queue can serve both
  kinds: a CPU compute environment first, a GPU one second.
- **HealthOmics** is not tested with a GPU. The request names a count and no
  accelerator type, where AWS's examples
  [name one](https://docs.aws.amazon.com/omics/latest/dev/task-accelerators.html).
  To name it, add to `conf/healthomics.config` before `package.sh`:
  `process { withName: '<process>' { accelerator = [request: 1, type: 'nvidia-l4'] } }`.
  The account needs the GPU quota.
- **Local** ignores it. On a **grid**, map it:
  `params.job_resources = [gpu: '--gres=gpu:1']`.

A container profile runs every task in one image, so a pipeline with a GPU
stage needs one CUDA image ([below](#a-cuda-image)).

## Container images

The `docker`, `awsbatch` and `healthomics` profiles run every task in the one
image `--mro2nf_image` names. Build it `FROM` the mro2nf runtime image and add
the pipeline's code.

### The runtime image

`ghcr.io/eunmann/mro2nf-runtime:<tag>` holds `mre`, `mrjob` and the Martian
adapters at `/opt/mro2nf`, on `PATH`, on `python:3.12-slim`, for linux/amd64
and linux/arm64. Use the tag of the release that transpiled the project: every
task fails under another build's `mre` with
`project transpiled by <build>, mre is <build>`.

For an unreleased build, build the image from the same checkout, with the
build your `mro2nf` names:

```bash
docker build --build-arg VERSION="$(mro2nf -version | cut -d' ' -f2)" \
  -f deploy/runtime/Dockerfile -t mro2nf-runtime:local .
```

### Your pipeline's image

Copy the code, the entry `.mro` included, to the absolute path it was
transpiled from. For the [first run](#a-first-run), from the clone's root:

```bash
cat > split_test.Dockerfile <<EOF
FROM mro2nf-runtime:local
COPY . $PWD/testdata/split_test/
EOF
docker build -f split_test.Dockerfile -t split-test:local testdata/split_test
cd out
nextflow run main.nf -profile docker --mro2nf_image split-test:local -params-file inputs.json
```

Install what the stages need in the same image: the program a stage whose `src`
names a command runs, and Python packages, before the `COPY` of the code so an
edit to it does not reinstall them:

```dockerfile
FROM mro2nf-runtime:local
COPY requirements.txt /tmp/
RUN pip install --no-cache-dir -r /tmp/requirements.txt
COPY . /abs/path/the/pipeline/was/transpiled/from/
```

A task whose code compiles to
another pipeline than PLAN planned fails with `the node compiles to another
spec than the run's plan holds`.

### A vendor bundle such as Cell Ranger

A bundle runs its stages under its own environment and writes the call it
runs into a generated `.mro`. These steps ran Cell Ranger 10.1.0 `count` on
AWS, by hand:

1. `cellranger count --id=<id> --fastqs=<dir> --transcriptome=<dir> --dry`
   writes `__<id>.mro`.
2. `mro2nf -mropath <bundle>/mro -o out __<id>.mro`.
3. Build the image `FROM` the runtime image: `COPY` the bundle and
   `__<id>.mro` to their transpile-time paths, and set the environment the
   bundle's `sourceme.bash` sets as `ENV` lines, its `PATH` entries ahead of
   `/opt/mro2nf` (`env -i bash -c 'source <bundle>/sourceme.bash; env'`
   prints them).
4. Pass the inputs in a `-params-file`, with `s3://` URIs for paths.

Cell Ranger writes its FASTQ path into JSON that later stages open, so on
`awsbatch` the FASTQ bucket must be [mounted](#reading-s3-inputs-in-place).

Without an image, transpile as in step 2 and run on `standard` from a shell
that sourced the bundle's `sourceme.bash`, under the bundle's own Martian. This
is the route `make test-cellranger` compares with `mrp`:

```bash
nextflow run main.nf \
    --mro2nf_mrjob <bundle>/external/martian/bin/mrjob \
    --mro2nf_adapters <bundle>/external/martian/adapters
```

### A CUDA image

```dockerfile
FROM ghcr.io/eunmann/mro2nf-runtime:<version> AS mro2nf
FROM nvidia/cuda:12.4.1-runtime-ubuntu22.04
# ps for Nextflow's task metrics, python3 for py stages, the aws CLI for Batch
RUN apt-get update \
 && apt-get install -y --no-install-recommends procps python3 awscli \
 && rm -rf /var/lib/apt/lists/*
COPY --from=mro2nf /opt/mro2nf /opt/mro2nf
ENV PATH="/opt/mro2nf:${PATH}"
COPY . /abs/path/the/pipeline/was/transpiled/from/
```

The host supplies the NVIDIA driver.

## Files and paths

`mrp` runs every job on one filesystem. A Nextflow task sees only what is
staged into it, so mro2nf stages each file to the tasks whose `_args` name it.

### File inputs

A file input is an absolute path or an `s3://` URI. Other schemes need
`--mro2nf_allow_remote_inputs true`. A relative path reaches a stage as
written, as under `mrp`, and names nothing in its job directory. `mrp` also
publishes a pipeline output that is a relative path from the directory it was
started in, or null where it finds no file there. mro2nf publishes null, so
PLAN refuses a relative input that is a pipeline output when it names a file in
the launch directory, or on a profile whose tasks cannot look there. A relative
path a stage returns is always published as null.

| Input | `standard`, grid | `docker` | `awsbatch` | `healthomics` |
|---|---|---|---|---|
| absolute path | read in place | staged, or read in place under an input root | refused, unless under `/mnt/s3` or an input root | refused |
| `s3://` URI | staged | staged | read in place if its bucket is mounted, else staged | staged |

A stage given a path read in place sees that path, as under `mrp`. An output
naming a file outside the run's work dir by a path the run was not given,
such as an input's `os.path.realpath`, makes its task look up the real path
of every input read in place, once. A stage
given a staged file sees a path in its own task directory with the same name
and content (divergence `staged-input-paths`). On the local and grid profiles,
an input that is or holds the run's work directory is refused.

### Files a stage names but did not write

A stage may return a path it read from a text file, such as the FASTQ and
reference directories of a config CSV. No task wrote those files and no input
names them.

| Profile | What happens to such a path |
|---|---|
| `standard`, grid | it stays the path, as under `mrp`; nothing is copied |
| `docker` | the task fails, unless `--mro2nf_input_roots` holds the path |
| `awsbatch` | as `docker`; a path under `/mnt/s3/<bucket>` also stays |
| `healthomics` | the task fails: pass the files as inputs |

```bash
nextflow run main.nf -profile docker --mro2nf_image <image> \
    --mro2nf_input_roots /data/fastqs:/refs/GRCh38
```

- Each root is an absolute path, separated by `:`, without a comma, quote,
  backslash or any of ``* ? [ ] { } $ ` ``. Name the narrowest directories that
  hold the files: a stage may then return any path below them.
- The `docker` profile mounts each root read-only at its own path, beside your
  own `docker.runOptions` and `process.containerOptions`. A `withName:` or
  `withLabel:` selector that sets `containerOptions` replaces the mounts for its
  processes, so repeat them there.
- `awsbatch` mounts them from the instance, where every instance must hold
  them, through `aws.batch.volumes`. A `-c` config that sets the parameter must
  set `aws.batch.volumes` too, or the run fails at its start. The profile's
  volumes replace any in `~/.nextflow/config`: name yours in a `-c` config,
  beside `/mnt/s3` and the roots.
- An input under a root is read in place, not staged.
- The run refuses a root PLAN sees no file under, and one that is, holds or
  links to a directory holding the work directory.
- A link under a root that leads out of it reaches nothing in a container: name
  the directory it leads into as a root too.
- A returned path that names nothing is null, as under `mrp`, where the task
  sees that no file is there: in its own work directory, under a root or in an
  input. Any other fails the task on the container profiles, a file the stage
  deleted from `/tmp` included, as the file may exist where the container does
  not see it (divergence `unseen-output-path`).
- An `s3://` URI in a text file stays a string. A stage that opens files needs
  a path: on `awsbatch` write `/mnt/s3/<bucket>/<key>`.
- `-resume` keys such a file on its path. Give changed data a new path, or run
  without `-resume`.
- On `standard` and the grid, a file the stage itself wrote outside its work
  directory, such as in the host's `/tmp`, is copied in, whichever of its
  split, chunks and join wrote it. So is an output that is the stage's own
  symlink to a file outside, and a directory in which anything changed since
  the stage began, whoever changed it: do not return one that something else is
  writing to.
- A stage that returns its own directory holding a link to its input can leave a
  hard link to that input in `work/`. A run at the same time that names the
  input then may not find the files beside it, and an edit of the input in place
  changes the copy a later `-resume` reads.

### Companion files

A task stages only the files an input names. A stage that opens a file beside
its input, such as an index beside a BAM, finds it under `mrp` but not when
the input is another stage's output or a staged input (divergence
`input-file-siblings`). Declare the companion as its own input, and as its own
output of the stage that writes it, or pass a directory holding both.

### Paths written into text

Typed file values (`file`, `path`, a filetype, and every file leaf of a struct,
array or map whose type declares it) reach every task that reads them, on
every profile. A path a stage writes into text, such as JSON, a CSV, an untyped
`map` or a `string`, is not staged: it opens only where the later task sees
the same path. Give the file a file type instead.

A `string` output that another stage's input or a pipeline output reads as a
file is staged by the stage that returns it, while it sees the file. A stage
that passes on such a path from another stage as a `string` sees it only
without a scratch directory; where the path lies in another task's scratch
directory, the stage fails with `another task's scratch dir` (divergence
`path-carried-as-text`). Declare it a file at each stage it passes through.

| Profile | input path in text | stage output path in text |
|---|---|---|
| `standard`, grid | opens | opens |
| `docker` | opens for a remote input, fails for a head-node input | opens |
| `awsbatch` | opens under the S3 mount, fails otherwise | fails |
| `healthomics` | opens | opens |

A pipeline output of type `string` or untyped `map` that the `.mro` binds to a
file is not published, as under `mrp`. `pipeline_outs.json` names the file in the
Nextflow work directory, a path or an object-store URI, so it opens only until
that directory is cleaned or expires, and on `healthomics` only while the run
executes. Give the output a file type to publish the file.

Cell Ranger `count` writes its FASTQ path into JSON; `multi` and `aggr` take a
CSV of paths. They run on `standard`, grid, `healthomics`, and on `awsbatch`
with their inputs under the S3 mount.

### Environment variables in the `.mro`

`mro2nf` expands `$VAR` and `${VAR}` everywhere in the `.mro` it is given, and
an undefined one to nothing, as `mrp` does. Neither expands them in a file it
includes, nor in a launch param. The values are those of the transpile's
environment: they are written into the project in clear text, and a run's own
environment does not change them. Transpile again to change one.

### File names Nextflow cannot stage

Nextflow's stage-in script leaves `*`, `?`, `[`, `]`, `{`, `}`, `$` and control
characters unquoted, so in `run[1]/` a task could stage the files of a `run1/`
beside it. A run fails at its start if the project directory, the work
directory or the `--mro2nf_overrides` path holds one. PLAN refuses a staged
input whose path does. Rename the file, or on `standard` and grid pass an absolute path, which is read in
place and never staged.

## mrp equivalents

Settings marked `-c` go in a config passed with `nextflow run -c <file>`.

| `mrp` | mro2nf and Nextflow |
|---|---|
| pipestance name | `--mro2nf_psid <id>` |
| `--jobmode` | `-profile` |
| `--localcores=N`, `--localmem=GB` | `--mro2nf_localcores N`, `--mro2nf_localmem GB` |
| `--maxjobs=N` | `-c`: `executor.queueSize = N` |
| `--mempercore`, `MRO_ACCOUNT`, a jobmode's template | `-c`: [Coming from an mrp jobmode](#coming-from-an-mrp-jobmode) |
| `--jobinterval` | `-c`: `executor.submitRateLimit = '<n>/1s'` (one second at least) |
| `--overrides` | `--mro2nf_overrides <file>` |
| `--monitor` | `--mro2nf_monitor true` |
| `--autoretry=N` | `-c`: `process.maxRetries = N` |
| `--psdir` | the launch directory, `-work-dir`, `-output-dir` |
| `--onfinish=<exec>` | `-c`: `workflow { onComplete = { ['<exec>', workflow.success.toString()].execute().waitFor() } }`, which also runs when the run fails |
| `--profile=MODE` | `--mro2nf_profile <mode>` |
| `--inspect`, the UI, `mrstat` | the trace file, `-with-report`, `-with-timeline`, `nextflow log` |
| `mro graph` | `nextflow run main.nf -with-dag dag.html` |
| `MRO_FORCE_UUID` | the same, in `nextflow run`'s environment; unset, the uuid is the Nextflow session id, which `-resume` keeps. Fixed for a run: the uuid is an input of every task and the run's identity is its Nextflow session, not a stored uuid, so changing it re-runs every task on `-resume` (`mrp` keeps a pipestance's first uuid) |
| `--vdrmode`, `--zip`, `--strict`, `--auto-adjust-memory`, `--nopreflight` | none |

## Troubleshooting

Nextflow prints the failed process, its exit status ([Retries](#retries)),
the error the stage or `mre` wrote, and the task's work directory, and exits 1.

### A local run that hangs

On `standard` and `docker`, a Nextflow before 26.10 can stop with a task queued
and none running, and wait forever. Its local executor can miscount the
cpus and memory its tasks hold
([nextflow-io/nextflow#7816](https://github.com/nextflow-io/nextflow/issues/7816)),
so a job that needs most of the pool never starts. The run warns of it at launch.
`.nextflow.log` then repeats `tasks in the submission queue` with no task running.
Stop the run and launch it again with `-resume`; use Nextflow 26.10 or later to
avoid it. The same fault can instead run more tasks at once than the pool allows.

### A task's work directory

```
work/ab/cdef…/
├── .command.sh, .command.out, .command.err   the task's script, stdout, stderr
├── chnk0/      the job's metadata: split/, chnk<N>/ or join/; chnk0/ for a
│               stage that does not split
└── journal/    mrjob's journal
```

The metadata directory holds what `mrp` writes for the job: `_args`,
`_jobinfo`, `_outs`, `_stdout`, `_stderr`, `_log`, and `_errors` or `_assert`.
Its `tmp/`, the job's `$TMPDIR`, is removed when a main or join job succeeds, as
`mrp` does before the next stage starts, and kept when the job fails.

On `awsbatch` the work directory is on S3, and Nextflow uploads a task's
outputs only when it succeeds. A failed task keeps `.command.sh`,
`.command.run`, `.command.out`, `.command.err`, `.command.log` (also the job's
CloudWatch log stream), `.command.trace` and `.exitcode`. `mre` copies the
job's stdout and stderr, the text of `_errors` or `_assert`, and a failed
job's last `martian.log_*` lines and progress message into the task's. To
read `_args`, `_jobinfo` or `_outs`, re-run the inputs on the `docker` profile.

### Re-run one failed task by hand

On `standard` and `docker`, a failed task's directory holds its staged inputs,
so you can fix the stage code (on `docker`, rebuild the image under the same
tag) and run just that job again. Move the old
metadata directory away first: the job would report its old `_errors`.

```bash
cd work/ab/cdef…
mv chnk0 chnk0.failed        # or split/, chnk<N>/, join/
bash .command.run
```

Then run the pipeline with `-resume`, which runs the failed task again itself,
with the fixed code. If tasks that succeeded run that code too, leave out
`-resume`: it would keep their old outputs.

### Error messages

| Message | Fix |
|---|---|
| `project transpiled by <build>, mre is <build>` | run the `mre` of the build that transpiled the project (`PATH`, `--mro2nf_mre`, or that release's runtime image), or transpile again |
| `the node compiles to another spec than the run's plan holds` | the `.mro` or the image's code changed since the transpile: transpile again and rebuild the image |
| `this project cannot run with the value of <input>` or `the invocation's call graph is not within the transpiled one` | the launch value, often a null, an empty list or a flag, changes which stages fork: pass one shaped like the value in the call the project was transpiled from |
| `load call graph: read invocation: open <path>: no such file or directory` | the task cannot see the code at its transpile-time path: `COPY` it there in the image |
| `entry override of a non-scalar type cannot be a string` | pass the array, map or struct in a `-params-file` |
| `entry override of a split input must be {"split": [...]} or {"split": {...}}` | pass the split input in Martian's split form |
| `a head-node path is not staged on this profile; pass an s3:// URI` | `awsbatch` and `healthomics` need inputs on S3 |
| `is or holds the run's work dir` | pass a directory outside the work directory, or move `-work-dir` |
| `name its directory in --mro2nf_input_roots` | a stage returned a path no task wrote, or one that names nothing the task sees ([Files a stage names but did not write](#files-a-stage-names-but-did-not-write)) |
| `names a file in another task's scratch dir` | declare the path a file type at every stage it passes through ([Paths written into text](#paths-written-into-text)) |
| `is a link to <path>, which reaches nothing this task sees` | name the directory the link leads into in `--mro2nf_input_roots` too |
| `input root refused: <dir> holds no file a task sees` | mount the directory at that path in every task, or correct it |
| `scheme '<scheme>' is not allowed` | pass a path or `s3://` URI, or `--mro2nf_allow_remote_inputs true` |
| `bucket <bucket> is not mounted at /mnt/s3/<bucket>` | add the bucket to the stack's `mountBuckets`, or pass its `s3://` URI |
| `a container profile runs every task in params.mro2nf_image` | pass `--mro2nf_image` |
| `which Nextflow's task stage-in script leaves unquoted` | rename the directory or file ([File names Nextflow cannot stage](#file-names-nextflow-cannot-stage)) |
| `aws.batch.volumes does not mount <dir>, a value of <parameter>` | pass `--mro2nf_s3_mount` or `--mro2nf_input_roots` on the command line, or set both in the `-c` config |
| `Process requirement exceeds available memory` (or `CPUs`) | set the pool with `--mro2nf_localcores` and `--mro2nf_localmem`, or `process.resourceLimits` no larger than the executor's `cpus` and `memory` |

## Upgrading

1. Install the new release, or `make install` from the new checkout.
2. Transpile the pipeline again. PLAN runs a project only under the `mre` of
   the build that transpiled it. Use a new directory for a project of v0.5.0 or
   earlier, which mro2nf does not recognize as its own.
3. On a container profile, rebuild the pipeline's image `FROM` the new
   runtime image tag. On HealthOmics, run `package.sh` again and register a
   new workflow version.
4. The first `-resume` after an upgrade re-runs every task: each task's cache
   key holds the mro2nf build. Later resumes cache as before.

The [release notes](https://github.com/eunmann/mro2nf/releases) list each
release's changes.

### To v0.7.0

**Process names changed**, once, so rewrite the `withName:` selectors in your
`-c` configs. Nextflow only warns about one that matches nothing, and the stage
then runs with its default resources.

| Before | Now |
|---|---|
| `N12_REPORT` | `REPORT_MAIN` |
| `N12_ALIGN_SP`, `N12_ALIGN_MN`, `N12_ALIGN_JN` | `ALIGN_SPLIT`, `ALIGN_MAIN`, `ALIGN_JOIN` |
| `W3:N12_ALIGN_MN` | `COUNT:ALIGN_MAIN`, by the pipeline calls that hold it |
| `'N[0-9]+_.*'` | `'STAGE.*'` |
| task tag `(P.COUNT.ALIGN 0 chnk3)` | `(fork0 chnk3)` |

`ALIGN_MAIN` selects every call named `ALIGN`; name the path to select one.

Other changes a config or a script may need:

- **Memory on `sge`, `pbs` and `pbspro`** is now the larger of `mem_gb` and
  `vmem_gb`, as `mrp` requests it: 3 GB more for a stage that sets no `vmem_gb`.
  Remove a `memory` selector that added it. Off `standard` and `docker`, every
  request is [rounded up](#how-a-job-is-sized).
- **The local pool** is set by `--mro2nf_localcores` and `--mro2nf_localmem`.
  A `process.resourceLimits` in a `-c` config still caps one task, but not what
  the tasks running at once use, and the run now warns of that.
- **A failed run publishes nothing.** Before, a run whose failed stage the
  pipeline's outputs do not read could publish them.
- **`errorStrategy = 'ignore'`** still runs every stage it can, but
  [the run then fails](#retries) and publishes nothing.
- **A host file a stage names but did not write** keeps its path on `standard`
  and the grid, as under `mrp`; before, the task copied it in. A container task
  that returns one still fails, unless
  [`--mro2nf_input_roots`](#files-a-stage-names-but-did-not-write) holds it.
- **A path a container does not see**, returned as a file, now fails its task;
  before, the output was null and the run succeeded.

### From v0.5.0 or earlier

HealthOmics outputs moved from `<output-uri>/<run-id>/pubdir/` to
`<output-uri>/<run-id>/`.

## Compatibility

| Component | Supported and tested |
|---|---|
| Martian | `github.com/martian-lang/martian` at commit `50ad6c054d30` (pinned in `go.mod`); the differential tests run `mrp` built from the same commit |
| Nextflow | 26.04.0 or later. PR Validation runs the latest stable release; the nightly runs 26.04.0 and the latest stable |
| Java | 17 to 26 (Nextflow 26.04's range). CI runs Temurin 25, and 17 on the nightly's 26.04.0 lane |
| OS | Linux, amd64 and arm64 (release archives and runtime image) |
| Python | 3.12 in the runtime image |

No CI job runs on AWS. The last live runs, on AWS Batch and HealthOmics at
build `e1afb3d` (October 2026), matched local runs of the same fixtures but for
the ones meant to fail, too large for the queue, or granted by the cluster
rules. Cell Ranger 10.1.0 `count` ran on Batch with the same
`metrics_summary.csv` each time.
