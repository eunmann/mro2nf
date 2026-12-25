# Divergences from `mrp`

Every known difference between a transpiled run and `mrp`. Each one but
[the last](#a-binding-mrp-cannot-resolve) is an entry of the allowlist
[`test/e2e/divergences.json`](../test/e2e/divergences.json), and the table and
details below are generated from it (`make docs-divergences`).

## How the allowlist works

The differential tests (`TestMrpDiff`, `TestMrpDiffFailureParity` and the
golden suites) excuse a difference only through an entry's matcher. So a
difference no entry matches fails a test, and removing an entry fails the case
it matched.

| Kind | Excuses |
|---|---|
| **abi** | a difference in a stage's `_args` or `_outs` |
| **published-tree** | a difference in the published `results/` tree or `pipeline_outs.json` |
| **outcome** | a difference in how a run ends |
| **mechanism** | nothing: it records a difference in *how* mro2nf reaches `mrp`'s outputs that leaves them identical, so it has no matcher and cites the tests that prove the outputs match |

An entry with an issue lasts until the issue is fixed. Unless its matcher is an
outcome, which fails its case once mro2nf matches `mrp`, it is scoped to the
fixtures where it must excuse a difference, applies only there, and fails each
of them where it no longer does. A permanent entry is intentional and applies
on every fixture.

## The divergences

<!-- BEGIN GENERATED DIVERGENCES: `make docs-divergences` writes this table from test/e2e/divergences.json; edit that file, not the table. -->
| Feature | Status | Divergence |
|---|---|---|
| file paths in the pipeline outs JSON | ⚠️ published-tree, permanent | [`outs-json-relative-paths`](#outs-json-relative-paths) |
| a published output that is a symlink | ⚠️ published-tree, permanent | [`published-symlinks-copied`](#published-symlinks-copied) |
| metadata files at the root of the published tree | ⚠️ published-tree, permanent | [`results-metadata-files`](#results-metadata-files) |
| a file below an array of two or more dimensions in a pipeline output, or bound to a `string` or untyped `map` one | ⚠️ published-tree, permanent | [`unpublished-file-paths`](#unpublished-file-paths) |
| pipeline outs publishing a directory and a file inside it | ⚠️ outcome, permanent | [`dir-and-inner-file`](#dir-and-inner-file) |
| pipeline outs publishing a directory holding a link that reaches nothing, or a directory that holds the link | ⚠️ outcome, permanent | [`dir-dangling-link`](#dir-dangling-link) |
| pipeline outs publishing a named pipe, a socket or a device | ⚠️ outcome, permanent | [`dir-pipe`](#dir-pipe) |
| failure messages and where a failure is recorded | ⚠️ outcome, permanent | [`failure-report-details`](#failure-report-details) |
| a map call over what a disabled sub-pipeline returns, whose outs a pipeline other than the top one returns | ⚠️ outcome, permanent | [`gated-sub-source`](#gated-sub-source) |
| a stage opening files beside a file input | ⚠️ outcome, permanent | [`input-file-siblings`](#input-file-siblings) |
| an entry input named with a Groovy or Nextflow keyword | ⚠️ outcome, permanent | [`keyword-input`](#keyword-input) |
| a nested map call over an outer split whose elements are all empty | ⚠️ outcome, permanent | [`nested-empty-forks`](#nested-empty-forks) |
| an int beyond int64, or `-0.0`, in a JSON `-params-file` | ⚠️ outcome, permanent | [`params-json-int-wrap`](#params-json-int-wrap) |
| a file's path a stage passes on as a string | ⚠️ outcome, permanent | [`path-carried-as-text`](#path-carried-as-text) |
| a map call whose forks vary with an outer map call its source's producer is not forked on | ⚠️ outcome, permanent | [`post-outer-fork`](#post-outer-fork) |
| a retried stage that deleted its file input | ⚠️ outcome, permanent | [`stage-deletes-input`](#stage-deletes-input) |
| a stage output string that is not Unicode text | ⚠️ outcome, permanent | [`unpaired-surrogate`](#unpaired-surrogate) |
| a file output that names nothing the task sees, on a container profile or under `--mro2nf_confine` | ⚠️ outcome, permanent | [`unseen-output-path`](#unseen-output-path) |
| an adaptive (negative) `mem_gb` request on the local profiles | ⚠️ mechanism, permanent | [`adaptive-memory-pool`](#adaptive-memory-pool) |
| `(local)` | ⚠️ mechanism, permanent | [`local-modifier-ignored`](#local-modifier-ignored) |
| `outs/` move+symlink layout | ⚠️ mechanism, permanent | [`outs-files-copied`](#outs-files-copied) |
| `-resume` ≈ restart-without-rerun | ⚠️ mechanism, permanent | [`resume-content-cache`](#resume-content-cache) |
| stage / pipeline `retain` | ⚠️ mechanism, permanent | [`retain-no-vdr`](#retain-no-vdr) |
| file and directory paths in a stage's `_args` | ⚠️ mechanism, permanent | [`staged-input-paths`](#staged-input-paths) |
| `(volatile)` / `volatile = strict` | ⚠️ mechanism, permanent | [`volatile-no-vdr`](#volatile-no-vdr) |

### `outs-json-relative-paths`

`pipeline_outs.json` names each published file by its path relative to `results/`, where mrp's `_outs` names it by its absolute path in the pipestance's `outs/`.

`results/` may be a local dir, an S3 prefix or a HealthOmics output dir, so mro2nf writes paths that hold wherever the tree is published. The comparisons strip mrp's `outs/` prefix.

Tests: `TestMrpDiff/file_min`, `TestRemovingAPublishedTreeEntryFailsTheComparison`, `TestNormcmpAppliesTheAllowlist`.

### `published-symlinks-copied`

Where mrp publishes a symlink in `outs/`, mro2nf publishes a copy of its target. For a stage output that was itself a symlink or lies outside the pipestance, mrp's `_outs` names the link target where `pipeline_outs.json` names the published copy; mrp links such a file at each output that reaches it, so each output names its own copy (#485). For a stage's own file that a second output also reaches, mrp links the second output's path to the file it already moved into `outs/`, and both outs JSONs name that first path.

mrp links `outs/` to the target and reports the target (`martian/core/post_process.go` `moveOutFile`, `copyOutSymlink`). A publish dir may be an object store with no symlinks, and a host target is unreachable from an isolated worker, so mro2nf stages and publishes the content (#332, #431). The comparison reads an mrp-published symlink by its target's content, and maps a target outside `outs/` in mrp's `_outs` to the link's path; a target that several outputs reach, each through its own link, maps for each output to the link its `pipeline_outs.json` value names, each link for one output only.

Tests: `TestMrpDiff/symlink_escape`, `TestMrpDiff/shared_out_file`, `TestWriteOutsPublishesAsMrp`, `TestStageOutputLinkOutsideWorkCopiedLocally`, `TestRemovingAPublishedTreeEntryFailsTheComparison`.

### `results-metadata-files`

mro2nf publishes `pipeline_outs.json` at the root of `results/`; mrp's `outs/` holds no outs JSON, since mrp writes it to `<pipestance>/<PIPELINE>/fork0/_outs`.

A Nextflow run has no pipestance to hold the outs JSON, so it is published beside the outputs. The tree comparisons drop it at the root only, so a stage output of that name deeper in the tree still compares.

Tests: `TestMrpDiff`, `TestGolden`, `TestRemovingAPublishedTreeEntryFailsTheComparison`.

### `unpublished-file-paths`

Both runtimes leave such a file unpublished, unless another output publishes it, and name it in its producer's directory: mrp's `_outs` by its absolute path in the stage's directory of the pipestance, `pipeline_outs.json` by the copy its producing task's Nextflow work dir keeps, a path or an object-store URI, also for a task that ran in a scratch dir (#457). A file the stage never wrote keeps, in both, the path it was declared at, in the producing task's work dir for mro2nf.

mrp descends an array of two or more dimensions one level as if its elements had the base type, so each element fails to move and is written as the stage wrote it, and mrp prints `Could not move output files` (`martian/core/post_process.go` `moveOutArrayDir`, `moveOutFile`, `moveOutDir`; `martian/core/node.go` `postProcess`). It writes a `string` or an untyped `map` as it is, whatever was bound to it. The two names cannot match: mrp's holds the pipestance's own chunk id (`chnk0-u<id>`) and mro2nf's the task's work hash, both new on every run. `mre outs` publishes through the same post-processing, so it prints the same message. The comparison reads a path in mrp's `_outs` that lies in the pipestance outside `outs/`, and a path in `pipeline_outs.json` below a task's work dir, by the file's name and content.

Tests: `TestMrpDiff/nested_path_unpublished`, `TestMrpDiff/nested_path_unpublished/cloud`, `TestMrpDiff/string_outs`, `TestMrpDiff/string_outs/cloud`, `TestWriteOutsPublishesAsMrp`, `TestWriteOutsNamesAFileBoundToAString`, `TestRemovingAPublishedTreeEntryFailsTheComparison`.

### `dir-and-inner-file`

When the outs reach both a directory output and a file inside it, mrp publishes the file at its own name and leaves a dangling relative symlink where it sat in the directory, and the run succeeds; mro2nf fails the run loudly while delivering the published tree.

mro2nf builds the tree with Martian's PostProcess, as mrp does, but a results dir, possibly an object store, cannot hold a dangling link, and delivering the file in both places or dropping the link would change the published tree silently. The failure names the directory and the link.

Tests: `TestMrpDiffFailureParity/dir_and_inner_file`, `TestWriteOutsHoldsOneTree`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `dir-dangling-link`

When the outs publish a directory holding a link that reaches nothing, or that reaches a directory holding it, written by its stage or given to the run, mrp publishes the link as it is, and the run succeeds; mro2nf fails the run loudly, naming the link. A stage reading the directory sees the link under both, with the target the stage gave it.

The run publishes copies (Nextflow's `mode 'copy'`), and Nextflow 26.04 fails the copy of a link that reaches nothing with `NoSuchFileException`; a copy through a link to a directory that holds it has no end; an object store such as S3 holds no link (`aws s3 cp` skips it, exiting 2). Recreating the link only where `results/` is a filesystem would make the outcome depend on the profile, so every profile fails alike; publishing the directory without the link would change the published tree silently.

Tests: `TestMrpDiffFailureParity/dir_dangling_link_out`, `TestWriteOutsRefusesAStageDanglingLink`, `TestWriteOutsRefusesAGivenDanglingLink`, `TestMrpDiff/dir_dangling_link`, `TestMrpDiff/dir_odd_links`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `dir-pipe`

When the outs publish a named pipe, a socket or a device, or a directory holding one, written by a stage or given to the run, mrp publishes it as it is, and the run succeeds; mro2nf fails the run loudly, naming its path in the outs. A stage reading a directory another stage wrote sees its pipes and sockets under both, and a run that publishes none of them succeeds. A stage whose own output reaches a device through a link fails, naming the link. The null device is the exception: it passes between stages and is published as an empty file.

The run publishes copies, and a copy of a pipe nobody writes to never ends: Nextflow waited on it for ever. An object store holds none of them, so a bundle records a pipe or a socket beside the leaf and each reader makes it again; making a device needs root, and a copy of its bytes may have no end.

Tests: `TestMrpDiffFailureParity/dir_pipe_out`, `TestWriteOutsRefusesAStagePipe`, `TestWriteOutsRefusesAGivenPipe`, `TestWriteOutsPublishesTheNullDevice`, `TestReaderRestoresPipes`, `TestOnlyTheNullDeviceIsCopied`, `TestMrpDiffHostWrites`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `failure-report-details`

A failed run's messages differ: mre words its own errors and Nextflow adds context, and mro2nf records an output-validation failure in the task that ran the phase, where mrp records it at the fork.

The failure contract is whether the run fails, which stages it blames and whether each failure is an ASSERT or an error, so the outcome comparison reads only those.

Tests: `TestMrpDiffFailureParity`, `TestOutcomeRulesNeedTheirEntries`.

### `gated-sub-source`

When a stage's flag disables a sub-pipeline, a map call (`B`) runs over the collection it returns, and an inner pipeline returns what `B` gathers, mrp runs every stage, then fails resolving that pipeline's outs. mro2nf passes null for what `B` gathers, as mrp does to a stage that reads it, and publishes the outs. Where the flag is off, both fail: mrp panics with `invalid fork mode unknown`, and mro2nf fails the task that returns the collection, naming `B`. Where the top pipeline returns what `B` gathers, no run finishes under either, and PLAN refuses it.

Martian records no kind, an array's or a map's, for such a collection (`RefExp.CallMode`), so it can neither fork a call over it nor gather one. mro2nf resolves only the outs of the top pipeline, as no stage reads an inner pipeline's as such, so what mrp fails on is never read.

Tests: `TestMrpDiffFailureParity/gated_sub_source`, `TestKindlessSource`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `input-file-siblings`

A stage that opens a companion file beside a file input, such as an index beside a BAM, finds it under mrp, which passes a stage output's path in its producer's job dir, beside every file the producer wrote, and an entry input's path in the invocation, and the run succeeds. Under mro2nf a stage finds nothing beside a stage output and fails, because its task stages only the files the producer's outs name. Beside an entry input it finds what mrp finds where the run reads the input in place: on `standard` and the grid profiles, whose tasks read a head-node path where it is, and on `awsbatch` for an `s3://` input read through the S3 mount of its bucket. Beside an input Nextflow stages, a head-node path on the container profiles and a URI on any profile, it finds nothing, as the file arrives alone. A host file a stage names by its path and did not write stays at that path on `standard` and the grid, with the files beside it; it is copied, and so arrives alone, where it was changed less than two seconds before the stage began, or where another program wrote, linked or changed the mode of it while the stage ran.

A task sees only the files its inputs name: on an isolated worker or an object-store work dir a producer passes on only its outs, not its task's directory, and a container task sees only what it stages, not the host's paths; staging either directory would copy files no input names. A file's change time is all that tells whether the stage wrote it, and it does not name who changed it; a copy holds the same bytes. A stage that needs a companion file gets it as its own input, which a producing stage declares as its own output, or as a file in a directory input ([Companion files](usage.md#companion-files)).

Tests: `TestMrpDiffFailureParity/output_file_sibling`, `TestMrpDiff/entry_file_sibling`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `keyword-input`

mrp runs a pipeline whose entry input is named `def`, `new`, `class` or another Groovy or Nextflow keyword; mro2nf refuses the transpile, naming the input and the word, and writes no project.

Every entry input is a launch param, which main.nf's params block declares by name, and Nextflow's v2 script grammar accepts no such name there, quoted or not: `paramDeclaration` takes an `identifier`, which excludes the words its lexer reads as keywords, such as `def` and `new`, and `checkInvalidVarName` refuses the Groovy keywords it does lex as names, such as `class` (nf-lang `ScriptParser.g4`, `ScriptLexer.g4`, `ScriptAstBuilder.java`, v26.04.0 to v26.04.7). Renaming the param would change the name a launch sets it by.

Tests: `TestMrpDiffFailureParity/keyword_input`, `TestEmitRefusesKeywordInput`, `TestNextflowKeyword`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `nested-empty-forks`

When the inner map call of a map call over a sub-pipeline splits the outer split's element, and every element is empty and known at run start, as with `xss = [[]]` or `[[], []]`, mrp panics with `index out of range` while it makes the pipestance, before any stage runs. mro2nf runs the pipeline's other stages, which read an empty collection at each outer fork, and publishes what they return. A null element is as an empty one.

The panic is a Martian bug: `ForkIdSet.expandStaticForks` (`martian/core/fork.go`) indexes the first fork of the empty fork set. mro2nf resolves forks without Martian's pipestance, and publishes with Martian's PostProcess on one of the top-level pipeline alone, so nothing panics, and the outs are those the same rows give beside a non-empty one. One non-empty element, as in `[[], [5]]`, runs under both. So do an inner split of a bound empty literal (`ys = []`, `fork_indep_call`'s ENT), which Martian makes a null map call, and an inner split of a stage output that is empty in every outer fork (`fork_indep_call`'s QRT), whose length is unknown: `makeForkIdParts` gives both a placeholder fork.

Tests: `TestMrpDiffFailureParity/nested_empty_forks`, `TestStandInRunOfEveryFixture/nested_empty_forks`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `params-json-int-wrap`

mrp refuses an int literal outside int64 before it makes a pipestance. Given in a JSON `-params-file`, such an int reaches mro2nf's run wrapped into int64, `9223372036854775808` as `-9223372036854775808`, and the run succeeds with that value. A JSON `-0.0` likewise reaches the run as `0.0`, so the stage gets `0` where mrp passes `-0`.

Nextflow changes both numbers before any mro2nf code sees them: it reads a JSON params file with Groovy's `JsonSlurper` (`CmdRun.groovy` `readJsonFile`, v26.04.7:839-842), whose `CharScanner.parseLongFromTo` has no overflow check and which reads `-0.0` as `0.0`. A YAML params file, a command-line value and an `.mro` literal keep both: an out-of-range int is refused naming the input, and `-0.0` reaches the stage as `-0` ([Pipeline inputs](usage.md#pipeline-inputs)).

Tests: `TestMrpDiffFailureParity/params_json_int_wrap`, `TestOutOfRangeLaunchValues/yaml_int`, `TestOutOfRangeLaunchValues/cli_int`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `path-carried-as-text`

A stage that was given another stage's file path as a `string` and returns it as one, for a third stage or the pipeline outs to read as a file, works under mrp, whose pipestance keeps the file at that path. Under mro2nf it works where the first stage's work dir outlives it, and fails the stage that passes the path on, naming it, where the first ran in a scratch dir, as tasks do on isolated executors.

The first stage's output is a string that no reader takes as a file, so nothing stages the file, and the scratch dir ends with its task. The transpiler cannot tell such a string from any other, as the stage in between is code that may return anything, and staging every string that names a file would upload files no reader opens. Declaring the output a file type at each stage carries the file ([Paths written into text](usage.md#paths-written-into-text)).

Tests: `TestMrpDiffFailureParity/path_carried_as_text`, `TestMrpDiffPathCarriedAsText`, `TestUnwrittenLeaves`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `post-outer-fork`

When a map call's split source is a stage's outs gathered over one map call and split again by another, as `post_outer_fork`'s USE splits OUTER's element, which is SRC's outs gathered over INNER, and INNER maps over two or more elements, mrp fails resolving USE's forks (`matched 2 out of 2 forks of ID.mrp.TOP.INNER.SRC, need exactly 1`) before it runs USE; mro2nf fails SRC's post, which writes USE's forks, at the first fork of OUTER whose element another instance of SRC holds.

Martian compiles OUTER's elements to references to SRC's outs that name no fork of INNER (`split(OUTER) [ID.mrp.TOP.INNER.SRC.xs,ID.mrp.TOP.INNER.SRC.xs]` in mrp's error), so each matches every fork of SRC, and mrp's fork resolution needs exactly one. Both runs fail before USE runs. An instance of SRC stages only its own outs, so its post fails rather than write USE's forks under every fork of OUTER from every instance of SRC. Over one element (`rt_gate_split_nested`) both runs succeed, so mro2nf cannot refuse the shape when it transpiles.

Tests: `TestMrpDiffFailureParity/post_outer_fork`, `TestPostFailsUnderAnOuterForkItDoesNotHold`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `stage-deletes-input`

Martian's retry tests have a stage delete its file input, then fail transiently. mrp's retry (`--autoretry`) passes the stage the deleted file's path again, and the stage, finding nothing to delete, succeeds. Under mro2nf (`process.maxRetries`) the input may link to the file in its producer's task dir, which the deletion then removes, so the retry fails loudly before the stage runs, naming the missing staged leaf.

Martian's docs say stages should never alter their inputs and must behave correctly if re-run (martian-docs `content/writing-stages/index.md`), and the tests' stage code says it breaks that rule. Giving each retry fresh copies of what it stages would copy every staged input on every retry.

Tests: `TestMrpDiffFailureParity/retry_test`, `TestMrpDiffFailureParity/retry_map_call_map_test`, `TestNextflowOutcomeCountsLastAttempts`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `unpaired-surrogate`

A stage can write a string that is not Unicode text into its outs, such as a file name that is not UTF-8, which Python writes to JSON with an unpaired surrogate (`caf\udce9.txt`). mrp passes the string on as the stage wrote it, and the run succeeds; mro2nf fails the stage, naming the surrogate.

mro2nf decodes a stage's outs to find the files they name, and Go's `encoding/json` replaces what it cannot hold with U+FFFD, so the next stage would get another string, and a path that names no file. The failure is loud where the replacement was silent.

Tests: `TestMrpDiffFailureParity/unpaired_surrogate`, `TestDecodeJSONRefusesWhatIsNotText`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `unseen-output-path`

mrp publishes null for a file output that names nothing. So does mro2nf where the task sees that no file is there: in its own work dir, below a root of `--mro2nf_input_roots` or the S3 mount, in what an input holds, or at a path an upstream stage declared and never wrote. Any other absolute path that names nothing, a file the stage deleted from `/tmp` included, fails the task on the container profiles and under `--mro2nf_confine`, naming the param.

A container sees only what its task stages and what is mounted, so the path may name a file of the host, such as one read from a config CSV. mro2nf cannot tell that from a file never written, and publishing null for it would lose the file while the run reports success ([Files a stage names but did not write](usage.md#files-a-stage-names-but-did-not-write)).

Tests: `TestMrpDiffFailureParity/unseen_output_path`, `TestUnwrittenLeaves`, `TestDockerInputRoots`, `TestRemovingAnOutcomeEntryFailsItsCase`.

### `adaptive-memory-pool`

mro2nf grants an adaptive memory request the whole pool, the memory of `process.resourceLimits`, where mrp's local job manager grants the part of the pool the host has free when the job starts, or the request's magnitude where that is larger: the whole pool only while the host has it free. Both cap the grant at the pool, so a request of at least the pool's size is granted the pool by both.

mrp's grant reads its memory semaphore's current size, which tracks the host's free memory (`martian/core/jobmanager_local.go` `GetSystemReqs`, `refreshResources`), so mrp grants one request differently run to run. mro2nf sizes the task to the pool, the memory the job is given, and grants that every run. `res_pool` compares requests of at least the pool's size with mrp. The cluster jobmodes grant the request's magnitude under both.

Tests: `TestMrpDiff/res_pool`, `TestLocalGrant`, `TestPlanGrantsFromThePool`.

### `local-modifier-ignored`

mro2nf ignores `local` and schedules the stage on the configured executor like any other task, whose job is granted its resources as the profile grants every job's; in a cluster jobmode mrp runs it through its local job manager on the head node, granted from a pool of one thread and 1 GB unless `--localcores` and `--localmem` set another (`martian/core/jobmanager_local.go` `setMaxCores`, `setMaxMem`).

Scheduling only: the stage runs the same code on the same `_args`. Under `--jobmode=local`, which the differential uses, the local job manager is mrp's only one (`martian/core/node.go`, `stage.go`), so `kitchen_sink`'s local SUM_SQUARES matches mrp; cluster jobmodes are not compared with mrp.

Tests: `TestMrpDiff/kitchen_sink`.

### `outs-files-copied`

mrp moves each output file into `outs/` and leaves a symlink to it in the stage's files dir; mro2nf copies each output into `results/` and leaves the task's work dir as it was.

Both publish regular files with the same paths and bytes: the tree comparison, which tells a symlink from a file, proves it on every `TestMrpDiff` fixture. Where mrp publishes a symlink instead, `published-symlinks-copied` applies.

Tests: `TestMrpDiff/file_min`, `TestMrpDiff/dir_out`, `TestMrpDiff/map_file`.

### `resume-content-cache`

mro2nf resumes through Nextflow's `-resume`, which reuses each task whose script and inputs hash the same, where mrp restarts a pipestance from the stages it recorded as complete.

A cache hit replays the task's recorded outputs: an unchanged rerun re-executes no task and leaves the published tree and `pipeline_outs.json` unchanged, and a fresh run matches mrp. Every script names the mro2nf build, so a project re-transpiled by another build re-runs every task. After a stage fails, a rerun publishes what mrp's restart of the failed pipestance does, as Martian's own fork_test retry case checks.

Tests: `TestResumeCachesEverything`, `TestFreshRunsAreIdentical`, `TestResumeKeysOnTheBuild`, `TestMrpDiff`, `TestMrpDiffFailfile/retry`.

### `retain-no-vdr`

`retain` has nothing to do under mro2nf, which deletes no file, so every file is kept.

`retain` only exempts a file from VDR. `vdr_volatile` retains a volatile stage's file and publishes what mro2nf does under mrp's rolling and strict VDR, and Martian's `retain_test` retains two stage files, one through a sub-pipeline's output, and publishes what mro2nf does under strict VDR.

Tests: `TestMrpDiffVDR/vdr_volatile/rolling`, `TestMrpDiffVDR/vdr_volatile/strict`, `TestMrpDiffVDR/retain_test/strict`.

### `staged-input-paths`

mro2nf's `_args` names each file or directory a stage receives from another stage by its copy staged in the task's work dir, `args/f/L0000/<name>` and on, with the basename and content mrp gives it, where mrp's names it by its path in the producer's job dir in the pipestance; so it names an entry input Nextflow stages, a URI on any profile and a head-node path on `docker`, where mrp names it by the value in the invocation. An entry input given as an absolute path is named by that path, as mrp names it, on the `standard` and grid profiles, whose tasks read it in place; so is an `s3://` input the `awsbatch` profile reads through the S3 mount of its bucket, by its path there, `/mnt/s3/<bucket>/<key>`, the same in every task.

A stage output's path in mrp's pipestance does not exist under Nextflow, and a task on an isolated executor reads only what Nextflow stages into its work dir and what every task sees at one path, which on `docker` holds no head-node path. A stage reading its inputs by the paths it is given reads the same bytes under the same names, which the stage-ABI comparison checks: it compares each existing path by its content and basename, not its directory. A stage that opens files beside an input, which only the input's directory holds, is the outcome divergence `input-file-siblings`. A stage that writes the path of a staged entry input into an output for another task to open names a path that task lacks on an isolated executor or under copy-staging, and the run fails; an entry input read in place is named by one path in every task.

Tests: `TestMrpDiff/basename_echo`, `TestMrpDiff/file_min`, `TestABINormalizeSameContentAcrossHosts`, `TestMrpDiffHostEntryPaths`, `TestDockerEntryOverrides`, `TestDockerMountedS3Inputs/staged`, `TestDockerMountedS3Inputs/mounted`, `TestDockerMountedS3Inputs/awsbatch`.

### `volatile-no-vdr`

mro2nf ignores `volatile` and deletes no file mid-run, so `work/` keeps every intermediate file mrp's volatile data removal (VDR) deletes once its consumers finish (higher peak disk).

VDR deletes only files no later stage reads and never a published output: `vdr_volatile` publishes what mro2nf does under mrp's rolling and strict VDR, while mrp deletes the volatile file its consumer has read.

Tests: `TestMrpDiffVDR/vdr_volatile/rolling`, `TestMrpDiffVDR/vdr_volatile/strict`, `TestMrpDiff/kitchen_sink`.
<!-- END GENERATED DIVERGENCES -->

## A binding `mrp` cannot resolve

When `mrp` fails to resolve a reference into another instance of the same
sub-pipeline, it logs `Error resolving input argument bindings` and runs the
stage with that parameter `null`. mro2nf fails the run, as `mrp --strict=error`
does ([#606](https://github.com/eunmann/mro2nf/issues/606)). No entry covers
it: the generative differential skips such a run.

An element a mapped sub-pipeline hands on, itself an element of a mapped
stage's outs, `mrp` logs the same error for but passes to a stage that gathers
it, and mro2nf does too (`gathered_elements`).
