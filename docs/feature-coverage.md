# Martian feature coverage

Which Martian features a transpiled pipeline supports. "Supported" means the
e2e suite runs a fixture under both `mrp` and Nextflow and the outputs and
every stage's `_args` and `_outs` match. "Differs" means supported, with a
listed [divergence](divergences.md). "Configured" means the setting is there
and no test compares its effect with `mrp`. "Refused" means it fails the
transpile or the run's PLAN, before any stage starts.

## Language

| Feature | Status | Notes |
|---|---|---|
| stages, pipelines, a top-level call of a pipeline or a bare stage | Supported | |
| top-level `map call` | Supported | a launch value in `{"split": v}` form forks by `v` |
| entry inputs as launch parameters | Supported | PLAN recompiles the call with them, so they change forks and gates as literals would |
| entry input named with a Groovy or Nextflow keyword | Refused | Nextflow's `params` block cannot declare it (`keyword-input`) |
| `@include`, `MROPATH`, `-mropath` | Supported | |
| `filetype`, `struct`, `T[]`, `T[][]`, `map<T>`, all scalar types | Supported | |
| literals, bindings, projection through arrays and maps, `* = self` | Supported | resolved by Martian's own functions |
| struct narrowing, key order, null propagation | Supported | |
| number literal outside int64 or float64 | Refused | `mrp` panics on it; a JSON `-params-file` wraps such an int instead (`params-json-int-wrap`) |

## Calls and modifiers

| Feature | Status | Notes |
|---|---|---|
| aliased calls, nested pipelines, diamond DAGs | Supported | |
| `disabled` (static, runtime, per fork) | Supported | decided per instance as `mrp`'s `Fork.disabled`; a fork's flag may come from the same index of another map call, or from a literal of several stages' flags |
| a per-fork flag zipped with a collection another stage returns | Refused | return the flags from the stage that returns the collection |
| within a map call over rows (`int[][]`) of one length, a map call gated by the flags of another over the same row | Refused | `mrp` runs it, but fails on rows of different lengths |
| `preflight` | Supported | every other call waits for it; a failure ends the run first |
| `local` | Differs | scheduled like any stage (`local-modifier-ignored`) |
| `volatile`, `retain` | Differs | no file is deleted mid-run, so `work/` keeps every intermediate (`volatile-no-vdr`, `retain-no-vdr`) |

## Map calls

| Feature | Status | Notes |
|---|---|---|
| `map call` over an array or a map | Supported | forks in `mrp`'s order |
| zipped multi-`split` | Supported | |
| map over a split stage, a sub-pipeline, another map call's outputs | Supported | fork *i* reads only upstream fork *i* |
| nested map calls | Supported | an all-empty inner split known at start runs, where `mrp` panics (`nested-empty-forks`) |
| split of a runtime-gated output | Supported | |
| map call within a map call over a literal of several stages' collections (`split [A.xs, B.xs]`) | Supported | each stage fixes the inner forks of its own elements; zipped with another such literal, or with rows of a stage's nested output (`split M.xss`), a fork stages only its own element of each, as it does of a literal of nested outputs (`split [A.xss, B.xss]`) mapped over row by row |
| such a map call zipped with rows another map call gathers (`split [A.xs, B.xs]` with `split EACH.xs`) | Refused | each fork would stage its whole row; zip a literal of the stages' outputs, or return the rows from one stage |
| map call over the rows of several stages' nested outputs (`split A.xss` with `split B.xss`), and a map call within it over the row of any | Supported | no stage waits for another; a row the second output lacks fails the run, as under `mrp` |
| calls that take different members of one element of a mapped struct array or map | Supported | each stages the files of its own members, those the launch values leave it (`fewer_members`) |
| map call over the outs of a map call another stage disables (`map call B(x = split A.y)`, `A` over `S.xs` and disabled by `G.off`) | Supported | no stage waits for another; with the gate on, `B` runs no job and gathers as an empty array or map |
| one fork's collection decided by several stages in any other way: a sub-pipeline's own input returned through a gate, the rows of a gated map call mapped over again (`split self.row`), or a gate about one element of a literal of collections | Refused | map over a collection one stage returns; `mrp` fails on the first two unless the gate is on |
| within a map call over rows (`int[][]`) of a stage, or of the launch values where they differ in length, a map call over what another returns for the same row (`map call A(x = split self.xs)`, `map call B(x = split A.y)`) | Refused | `mrp` runs `B` but logs `circular fork sources` and passes on nothing it returns; call `A` and `B` in one sub-pipeline and map that. Where a gate can disable the row's call, which `mrp` runs, the refusal comes once a fork of `B` would run; where an entry flag disables `B`, only launch values that enable it are refused, also over a stage's rows that turn out to be none, which PLAN cannot know and for which `mrp` returns `[]` |
| such a pair of map calls over the outs of a gated map call, themselves in a sub-pipeline (`split self.xs`, then `split A.y`) | Refused | `mrp` loses what the second returns, or fails; map over a collection one stage returns |
| a map call over a collection a stage or a sub-pipeline returns, which another stage's output disables (`map call B(x = split A.xs)`) | Differs | runs where `A` is disabled, or the launch values disable `B`. Once `A` runs, `mrp` panics, and the task that returns the collection fails, naming `B`. Where the top pipeline returns what `B` gathers, neither finishes with `A` disabled either, and PLAN refuses it. Call both in one sub-pipeline and disable that, or pass the collection through a stage and map over what that returns (divergence `gated-sub-source`) |
| a map call over such a collection zipped with one another flag disables (`map call PAIR(x = split A.xs, z = split B.xs)`) | Differs | where `A` runs and the flag disables `B`, `mrp` finishes with no fork of `PAIR`, and the task that returns `A.xs` fails, naming `PAIR` |
| launch values that fork a stage on other map calls than the transpile foresees, such as a null for a list another is zipped with, or a list of flags of one element | Refused | PLAN fails, and names the inputs whose values are the cause; `mrp` runs some of them. Most launches of other lengths, nulls and flags run |
| within a map call, a map call `W` over what a stage returns, whose rows another zips with an empty list (`map call ROW(xs = split W.xs, off = split self.offs)`) and whose outs something else reads | Refused | at the transpile or by PLAN, wherever the list is known to be empty: `W` would get no fork, and `mrp` panics on it. With the list bound first (`off` before `xs`) `mrp` and mro2nf both run `W` |
| a literal of stages' collections and of values | Supported | the values' forks run though the stages are disabled |
| such a literal within a map call a stage's output forks, one of whose stages is called outside that map call | Refused | call the stage within the map call, or return the literal from one |
| empty or null split collection | Supported | typed empty result, as Martian 50ad6c0 |
| within a map call over rows of the launch values of different lengths or keys, a map call over what a mapped sub-pipeline returns for the row (`map call SUB(x = split self.xs)`, `map call B(x = split SUB.y)`), where the launch values disable the stage in `SUB` that returns it | Refused | PLAN fails; `mrp` panics on arrays, and on maps logs `Error resolving input argument bindings` and runs `B` on nulls |
| a split source gathered over one map call and split by another | Differs | both fail; mro2nf fails at another stage (`post-outer-fork`); where a gate disables the call, both run |

## Stages and resources

| Feature | Status | Notes |
|---|---|---|
| split, main, join | Supported | one task per job, chunk outputs in chunk order |
| `py`, `exec`, `comp` adapters | Supported | `py` and `comp` run under `mrjob` with `mrp`'s argv |
| `threads`, `mem_gb`, `vmem_gb`, split-returned `__*` resources | Supported | granted as the profile's `mrp` jobmode grants them |
| adaptive (negative) memory on the local profiles | Differs | the whole pool, where `mrp` grants what is free (`adaptive-memory-pool`) |
| `special`, GPUs | Supported | `params.job_resources` and `accelerator` |
| `martian` Python API | Supported | the real adapter runs |
| `martian.alarm` | Supported | written to the task's stderr; no run-level summary |
| output validation, `ASSERT` vs retryable errors | Supported | exit 42 is never retried, 75 is |
| `--overrides`, `--monitor` | Supported | `--mro2nf_overrides` (resources and `*.profile`), `--mro2nf_monitor` |
| `--profile` | Configured | `--mro2nf_profile`; PLAN refuses a mode no profile names, as `mrp` does |
| `--auto-adjust-memory`, `--strict` | Not supported | a `-c` config can raise memory per retry |

## Files and outputs

| Feature | Status | Notes |
|---|---|---|
| file outputs, `outs/` layout, `GetOutFilename` naming | Supported | through Martian's `PostProcess` |
| file passing between stages, files in structs, arrays, maps | Supported | typed leaves only |
| directory outputs with dotfiles and empty directories | Supported | |
| file inputs | Differs | a staged input's path is in the task's directory (`staged-input-paths`); a file beside it is not staged (`input-file-siblings`) |
| file names that are not UTF-8, in a directory output | Differs | published with U+FFFD for the invalid bytes; two names that differ only there collide, so one file is lost and the run exits with an error |
| published symlinks, `pipeline_outs.json` paths | Differs | copies, and paths relative to `results/` (`published-symlinks-copied`, `outs-json-relative-paths`) |
| a path written into text (JSON, CSV, `string`, untyped `map`) that a later stage opens | Out of scope | needs `mrp`'s shared filesystem; see [Paths written into text](usage.md#paths-written-into-text) |

## Running and inspecting

| Feature | Status | Notes |
|---|---|---|
| local jobmode | Supported | `standard` profile |
| grid jobmodes | Configured | `slurm`, `sge`, `lsf`, `pbs`, `pbspro` profiles |
| restart | Differs | Nextflow's `-resume` caches by content (`resume-content-cache`) |
| `--localcores`, `--localmem` | Supported | `--mro2nf_localcores`, `--mro2nf_localmem` ([How a job is sized](usage.md#how-a-job-is-sized)) |
| `--maxjobs`, `--jobinterval` | Configured | in a `-c` config |
| `--inspect`, web UI, `mrstat`, `mro graph` | Out of scope | Nextflow's trace, reports, `nextflow log`, `-with-dag` |
| `--onfinish` | Out of scope | an `onComplete` handler in a `-c` config ([`mrp` equivalents](usage.md#mrp-equivalents)) |
| VDR | Out of scope | no mid-run deletion |
