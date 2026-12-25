#!/usr/bin/env python3
"""Collect data-movement metrics for one benchmark run.

Emits a single JSON object combining Nextflow's own reporting with a direct,
backend-agnostic measure of how many times a benchmark's probe file is staged
across the run's work dir:

  tasks       -- number of unique tasks (retried attempts collapsed; see parse_trace)
  stage_tasks -- tasks of a stage-phase process (the --stages list); every
                 other task is plumbing_tasks
  mrp_jobs    -- the jobs real mrp runs for the same invocation, which
                 stage_tasks must equal (bench_report.py gates it)
  processes   -- distinct process names (chunk tags collapsed)
  rchar/wchar -- aggregate characters read/written (trace; copy-volume proxy)
  edges       -- DAG edge count (-with-dag mermaid), the static process wiring
  refs        -- task work dirs into which the probe file is staged/materialized
  multiplier  -- refs / producers: the per-file transfer multiplier (ideal = 1)

The staging probe reads every task work dir (see probe_task_dirs):

  staged_bytes -- bytes of the inputs Nextflow staged into all tasks, the
                 run's call left out: every task gets it, so counting it
                 would hide a run whose staging was not read
  stage_staged_bytes -- bytes of the inputs Nextflow staged into stage tasks,
                 and of the run's call each gets, staged as call.b64 or
                 written by its script: what an object-store backend
                 downloads into them
  stage_staged_bytes_max -- per stage process, the most bytes staged into
                 one of its tasks, the call left out: it is the invocation
                 every mrp job's _jobinfo carries too, which grows with the
                 entry values, not orchestration staging
  stage_call_bytes_max -- per stage process, the most bytes of the run's
                 call one of its tasks gets
  output_bytes -- bytes of the files the stage tasks' declared outputs hold
                 (the patterns each .command.run header lists), each path
                 once: what an object-store backend uploads from them
  job_bytes   -- bytes of the files the stage tasks' jobs wrote into their
                 files dirs: the data the outputs carry. bench_report.py
                 holds output_bytes per byte of it to the same at every
                 width, so no output is written once more per fork
  stage_carried_bytes_max -- per stage process, the most bytes of value
                 records one of its tasks' scripts carries (the values
                 here-document): upstream outs the driver passes by value
                 rather than staged. bench_report.py and the scale tier hold
                 it and stage_staged_bytes_max to the same at every width
                 (#614)
  gathers     -- set by --gathers: the stage calls bench_report.py lets stage
                 more at a wider width
  value_gathers -- set by --value-gathers: the stage calls it lets carry
                 more value records, but stage no more
  uploaded_bytes / plumbing_uploaded_bytes -- bytes of the files all tasks /
                 plumbing tasks wrote into their work dirs, every hard link
                 counted: an upper bound on what an object-store backend
                 uploads, which is the declared outputs
  restaged_bytes -- bytes of the files tasks wrote that are a hard link to,
                 or a byte copy of, a file they staged: data written again
                 rather than referenced. bench_report.py holds it per
                 producer to the same at every width, so a file every fork
                 reads is not copied into each, by a non-split stage (#498)
                 or a split stage's tasks (#507)
  probe_writes -- files in task work dirs that are a copy of the probe file
                 (the ideal is producers: each producer writes it once)
  plumbing_probe_refs -- plumbing task dirs that stage or write a copy of
                 the probe file: a published stage file is published from
                 the task that wrote it, so no plumbing task moves its bytes
                 (bench_report.py holds it to 0, #610)
  max_argv_bytes / max_arg_bytes -- the largest mre command line, and the
                 largest single argument on one, from the .mre-argv files
                 the scale tier's mre wrapper (scale_test.go writeArgvProbe)
                 writes

With --gc-logs the driver JVM's GC logs give driver_heap_bytes (the largest
heap left after a collection) and driver_heap_peak_bytes (the largest before
one); --wall-seconds is recorded as wall_seconds.

`refs` is the portable stand-in for the true S3-object metric: on a shared FS
each staging is a cheap link, on S3 each is a transfer, but the count is the
same generated pipeline's shape either way. A file written once and carried
through k stages should trend toward multiplier 1 as the epic's data-plane work
lands; a regression that reintroduces per-hop re-transfer pushes it back up.
"""
import argparse
import glob
import hashlib
import json
import os
import re
import shlex
import stat
import subprocess

# Nextflow renders trace sizes with binary (1024) unit steps (KB/MB/GB); the
# absolute scale is irrelevant to the before/after comparison, only consistency.
_UNITS = {"B": 1, "KB": 1024, "MB": 1024**2, "GB": 1024**3, "TB": 1024**4}


def parse_size(s):
    s = (s or "").strip()
    if not s or s == "-":
        return 0.0
    parts = s.split()
    if len(parts) == 2:
        return float(parts[0]) * _UNITS.get(parts[1], 1)
    try:
        return float(s)
    except ValueError:
        return 0.0


def parse_trace(path, stages):
    """Aggregate the trace by unique task identity, not by row.

    The trace holds one row per ATTEMPT: under `errorStrategy retry` a
    transient failure adds a FAILED row and then a fresh row for the retry.
    The e2e harness fails such a run (#269), but a trace read outside it must
    still count each task once.

    The fully qualified task name (`WF:PROC (n)`; the generated
    stage processes' `tag`, or the index of one with none, makes each task's
    name unique) is the
    stable task identity, and every attempt of one task repeats it. Keying
    rows by that name and letting the last attempt win therefore counts each
    task once, retried or not, and reads rchar/wchar from the attempt that
    actually completed.

    A task is plumbing unless its process is in `stages`, the stage-phase
    process names of the lane's program: an allowlist of plumbing names would
    count any new helper process as stage work.
    """
    by_name = {}
    with open(path) as h:
        header = h.readline().rstrip("\n").split("\t")
        idx = {c: i for i, c in enumerate(header)}
        for line in h:
            cols = line.rstrip("\n").split("\t")
            if len(cols) < len(header):
                continue
            by_name[cols[idx["name"]]] = cols  # last attempt wins
    tasks, plumb_tasks, procs, rchar, wchar = 0, 0, set(), 0.0, 0.0
    for name, cols in by_name.items():
        tasks += 1
        # Strip the chunk tag " (n)", then the workflow path (A:B:PROC), whose
        # calls may each hold a process of one name.
        proc = name.split(" (")[0]
        procs.add(proc)
        if proc.split(":")[-1] not in stages:
            plumb_tasks += 1
        if "rchar" in idx:
            rchar += parse_size(cols[idx["rchar"]])
        if "wchar" in idx:
            wchar += parse_size(cols[idx["wchar"]])
    plumbing = sorted(p for p in procs if p.split(":")[-1] not in stages)
    return tasks, plumb_tasks, len(procs), int(rchar), int(wchar), plumbing


def count_edges(dag):
    if not dag or not os.path.exists(dag):
        return 0
    with open(dag) as h:
        return sum(1 for line in h if "-->" in line)


def count_refs(workdir, probe):
    """Count task work dirs that stage or materialize the probe file.

    Each immediate task dir (work/<xx>/<hash>) is searched once, following
    symlinks (grep -R), so a chunk that stages a shared bundle via a symlinked
    input dir is counted — that is exactly the per-task transfer S3 would incur.
    """
    root = os.path.join(workdir, "work")
    if not os.path.isdir(root):
        return 0
    refs = 0
    for two in sorted(os.listdir(root)):
        p2 = os.path.join(root, two)
        if not os.path.isdir(p2):
            continue
        for h in sorted(os.listdir(p2)):
            d = os.path.join(p2, h)
            if not os.path.isdir(d):
                continue
            r = subprocess.run(
                ["grep", "-RIsq", "-m1", "-e", probe, d],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            if r.returncode == 0:
                refs += 1
    return refs


# The task name Nextflow writes into each .command.run header: a YAML
# double-quoted string from 26.10.3, single-quoted in the YAML header before
# it, or the comment line of older releases.
_TASK_NAME = re.compile(
    r"^(?:### name: (?P<quoted>\".*\")|### name: '(?P<yaml>.*)'|# NEXTFLOW TASK: (?P<old>.*))$"
)

# The files Nextflow itself writes into a task dir, which carry no task data.
_NEXTFLOW_FILES = re.compile(r"^\.command\.\w+$|^\.exitcode$")

# The argv probe file the -mre wrapper (scale_test.go writeArgvProbe) appends to.
ARGV_PROBE = ".mre-argv"


def task_dirs(workdir):
    root = os.path.join(workdir, "work")
    if not os.path.isdir(root):
        return
    for two in sorted(os.listdir(root)):
        p2 = os.path.join(root, two)
        if not os.path.isdir(p2):
            continue
        for h in sorted(os.listdir(p2)):
            d = os.path.join(p2, h)
            if os.path.isfile(os.path.join(d, ".command.run")):
                yield d


def task_name(m):
    """The task name of a _TASK_NAME match.

    Nextflow escapes a double-quoted name only with the escapes JSON shares
    (BashWrapperBuilder.yamlString), so JSON decodes it.
    """
    if m.group("quoted"):
        return json.loads(m.group("quoted"))
    return m.group("yaml") or m.group("old")


def read_command_run(d):
    """Return the task's process base name, the sources its staging links
    in, and the source of the call.b64 it stages, or None.

    Nextflow writes the links into nxf_stage, or, once they reach
    NXF_WRAPPER_STAGE_FILE_THRESHOLD (1 MB), into .command.stage, which
    nxf_stage runs instead.
    """
    name, staging, in_stage = "", [], False
    with open(os.path.join(d, ".command.run")) as h:
        for line in h:
            line = line.rstrip("\n")
            m = _TASK_NAME.match(line)
            if m and not name:
                name = task_name(m)
            if line.startswith("nxf_stage()"):
                in_stage = True
            elif in_stage and line == "}":
                break
            elif in_stage:
                staging.append(line)
    stage_file = os.path.join(d, ".command.stage")
    if os.path.exists(stage_file):
        with open(stage_file) as h:
            staging.extend(h)
    links = [s for s in map(link_source, staging) if s]
    sources = [src for src, at in links if at != CALL_FILE]
    call = next((src for src, at in links if at == CALL_FILE), None)
    return name.split(" (")[0].split(":")[-1], sources, call


def link_source(line):
    """The (source, name) of the symlink a staging line makes, or None.

    Nextflow links with `ln -s` up to 26.04 and `ln -sfn` from 26.10, after
    a `mkdir -p <dir> &&` when the target is nested.
    """
    argv = shlex.split(line.split("&& ")[-1])
    if len(argv) == 4 and argv[0] == "ln" and argv[1].startswith("-") and "s" in argv[1]:
        return argv[2], argv[3]
    return None


# CALL_FILE is the name a task stages the run's call under (stage.nf's
# STAGE processes, stageAs: 'call.b64').
CALL_FILE = "call.b64"

CALL_DOC = ("cat > call.b64 <<'MRO2NF_CALL'", "MRO2NF_CALL")


def heredoc_bytes(d, doc):
    """Bytes of the lines of the here-document doc in the task's script."""
    path = os.path.join(d, ".command.sh")
    if not os.path.exists(path):
        return 0
    total, inside = 0, False
    with open(path, "rb") as h:
        for raw in h:
            line = raw.decode().rstrip("\n")
            if not inside and line.strip() == doc[0]:
                inside = True
            elif inside and line == doc[1]:
                inside = False
            elif inside:
                total += len(raw)
    return total


def call_bytes(d, staged_call):
    """Bytes of the run's call the task gets: the call.b64 it staged, or the
    call its script writes (stage.nf callScript)."""
    if staged_call:
        return tree_bytes(staged_call)
    return heredoc_bytes(d, CALL_DOC)


# The YAML header line of each output pattern a task declares, single- or
# double-quoted, below its `### outputs:` line.
_OUTPUT = re.compile(r"^### - (?P<quoted>'(?:[^']|'')*'|\".*\")$")


def declared_outputs(d):
    """The output patterns the task's .command.run header declares."""
    patterns, inside = [], False
    with open(os.path.join(d, ".command.run")) as h:
        for line in h:
            line = line.rstrip("\n")
            if line == "### outputs:":
                inside = True
                continue
            m = _OUTPUT.match(line) if inside else None
            if not m:
                if inside:
                    break
                continue
            q = m.group("quoted")
            patterns.append(json.loads(q) if q.startswith('"') else q[1:-1].replace("''", "'"))
    return patterns


def regular_files(path):
    """Yield (path, size) of the regular file at path, or under it, links
    not followed."""
    st = os.lstat(path)
    if stat.S_ISREG(st.st_mode):
        yield path, st.st_size
    elif stat.S_ISDIR(st.st_mode):
        for parent, dirs, files in os.walk(path):
            for f in files:
                p = os.path.join(parent, f)
                fst = os.lstat(p)
                if stat.S_ISREG(fst.st_mode):
                    yield p, fst.st_size
            dirs[:] = [x for x in dirs if not os.path.islink(os.path.join(parent, x))]


def output_bytes(d):
    """Bytes of the files the task's declared outputs hold, each path once:
    what an object-store work dir uploads from the task."""
    seen = {}
    for pattern in declared_outputs(d):
        for match in glob.glob(os.path.join(glob.escape(d), pattern)):
            seen.update(regular_files(match))
    return sum(seen.values())


def job_bytes(d):
    """Bytes of the files the task's stage jobs wrote into their files dirs."""
    total = 0
    for info in glob.glob(os.path.join(glob.escape(d), "*", "_jobinfo")):
        files = os.path.join(os.path.dirname(info), "files")
        if os.path.isdir(files):
            total += sum(size for _, size in regular_files(files))
    return total


def tree_files(path):
    """Yield the file at path, or every file under it, links followed."""
    if not os.path.isdir(path):
        yield path
        return
    for parent, _, files in os.walk(path, followlinks=True):
        for f in files:
            yield os.path.join(parent, f)


def tree_bytes(path):
    """Bytes of the file at path, or of every file under it, links followed."""
    return sum(os.stat(p).st_size for p in tree_files(path))


def digest(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.digest()


def restaged_bytes(written, sources):
    """Bytes of the written (path, size) files that are a hard link to, or a
    byte copy of, a file the task staged from sources.

    Only staged files of a size some written file has are hashed, so a task
    that copies nothing reads little.
    """
    ids, by_size = set(), {}
    for p in (p for s in sources for p in tree_files(s)):
        st = os.stat(p)
        ids.add((st.st_dev, st.st_ino))
        by_size.setdefault(st.st_size, []).append(p)
    sizes = {size for _, size in written if size in by_size}
    copies = {(size, digest(p)) for size in sizes for p in by_size[size]}
    total = 0
    for path, size in written:
        st = os.stat(path)
        if (st.st_dev, st.st_ino) in ids or (size in sizes and (size, digest(path)) in copies):
            total += size
    return total


def written_files(d):
    """Yield (path, size) of each regular file the task wrote under d.

    Symlinks are not followed: they are staged inputs, or outputs that point at
    them, and neither is a byte the task uploads. Each hard link is a separate
    file, as it is a separate object once uploaded.
    """
    for parent, dirs, files in os.walk(d):
        for f in files:
            if parent == d and (_NEXTFLOW_FILES.match(f) or f == ARGV_PROBE):
                continue
            p = os.path.join(parent, f)
            st = os.lstat(p)
            if stat.S_ISREG(st.st_mode):
                yield p, st.st_size
        dirs[:] = [x for x in dirs if not os.path.islink(os.path.join(parent, x))]


def is_probe_copy(path, probe):
    with open(path, "rb") as h:
        return h.read(len(probe)) == probe


# The here-document of the value records a task's script carries (stage.nf
# valuesFile).
VALUES_DOC = ("cat > values <<'MRO2NF_VALUES'", "MRO2NF_VALUES")


def read_argv_probe(d):
    """Return the largest (argv, single argument) byte counts the wrapper logged."""
    path = os.path.join(d, ARGV_PROBE)
    if not os.path.exists(path):
        return 0, 0
    argv, arg = 0, 0
    with open(path) as h:
        for line in h:
            total, longest = (int(x) for x in line.split())
            argv, arg = max(argv, total), max(arg, longest)
    return argv, arg


def probe_task_dirs(workdir, probe, stages):
    """Aggregate the staging probe over every task dir of the run."""
    m = dict.fromkeys(
        (
            "staged_bytes",
            "stage_staged_bytes",
            "uploaded_bytes",
            "plumbing_uploaded_bytes",
            "restaged_bytes",
            "probe_writes",
            "plumbing_probe_refs",
            "max_argv_bytes",
            "max_arg_bytes",
            "output_bytes",
            "job_bytes",
        ),
        0,
    )
    for k in ("stage_staged_bytes_max", "stage_call_bytes_max", "stage_carried_bytes_max"):
        m[k] = {}
    marker = probe.encode()
    for d in task_dirs(workdir):
        name, sources, staged_call = read_command_run(d)
        staged = sum(tree_bytes(s) for s in sources)
        call = call_bytes(d, staged_call)
        written = list(written_files(d))
        uploaded = sum(size for _, size in written)
        writes = sum(is_probe_copy(path, marker) for path, _ in written)
        m["probe_writes"] += writes
        m["restaged_bytes"] += restaged_bytes(written, sources)
        m["staged_bytes"] += staged
        m["uploaded_bytes"] += uploaded
        if name in stages:
            m["stage_staged_bytes"] += staged + call
            m["output_bytes"] += output_bytes(d)
            m["job_bytes"] += job_bytes(d)
            for k, v in (
                ("stage_staged_bytes_max", staged),
                ("stage_call_bytes_max", call),
                ("stage_carried_bytes_max", heredoc_bytes(d, VALUES_DOC)),
            ):
                m[k][name] = max(m[k].get(name, 0), v)
        else:
            m["plumbing_uploaded_bytes"] += uploaded
            if writes or any(is_probe_copy(p, marker) for s in sources for p in tree_files(s)):
                m["plumbing_probe_refs"] += 1
        argv, arg = read_argv_probe(d)
        m["max_argv_bytes"] = max(m["max_argv_bytes"], argv)
        m["max_arg_bytes"] = max(m["max_arg_bytes"], arg)
    return m


# One HotSpot unified-logging GC line: "... 35M->12M(123M) 4.5ms".
_GC_PAUSE = re.compile(r"(\d+)([KMG])->(\d+)([KMG])\((\d+)[KMG]\)")
_GC_UNITS = {"K": 1024, "M": 1024**2, "G": 1024**3}


def driver_heap(gc_dir):
    """Return the largest heap after and before any GC across the driver's logs."""
    after, before = 0, 0
    for path in glob.glob(os.path.join(gc_dir, "*")):
        with open(path) as h:
            for m in _GC_PAUSE.finditer(h.read()):
                before = max(before, int(m.group(1)) * _GC_UNITS[m.group(2)])
                after = max(after, int(m.group(3)) * _GC_UNITS[m.group(4)])
    return after, before


def parse_args():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("--name", required=True, help="lane (baseline key)")
    p.add_argument("--trace", required=True, help="-with-trace TSV")
    p.add_argument("--workdir", required=True, help="dir holding the run's work/")
    p.add_argument("--probe", required=True, help="probe file marker string")
    p.add_argument("--producers", required=True, type=int, help="probe files the stages write")
    p.add_argument("--stages", required=True, help="JSON array of stage-phase process names")
    p.add_argument("--dag", default="", help="-with-dag mermaid file")
    p.add_argument("--mrp-jobs", required=True, type=int, help="jobs mrp runs for this invocation")
    p.add_argument(
        "--gathers",
        default="",
        help="comma-separated stage calls whose jobs each read one input per unit of width",
    )
    p.add_argument(
        "--value-gathers",
        default="",
        help="comma-separated stage calls whose jobs each read one value per unit of width",
    )
    p.add_argument("--gc-logs", default="", help="dir of the driver JVM's -Xlog:gc files")
    p.add_argument("--wall-seconds", type=float, default=0, help="the run's wall time")
    return p.parse_args()


def main():
    a = parse_args()
    with open(a.stages) as h:
        stages = frozenset(json.load(h))

    tasks, plumb_tasks, procs, rchar, wchar, plumbing = parse_trace(a.trace, stages)
    refs = count_refs(a.workdir, a.probe)
    mult = round(refs / a.producers, 3) if a.producers else float(refs)

    m = {
        "name": a.name,
        "tasks": tasks,
        # plumbing = tasks that run no Martian stage phase — the data-plane
        # machinery Nextflow adds beyond Martian's DAG.
        "plumbing_tasks": plumb_tasks,
        "stage_tasks": tasks - plumb_tasks,
        "mrp_jobs": a.mrp_jobs,
        "processes": procs,
        "stage_processes": procs - len(plumbing),
        "plumbing_processes": len(plumbing),
        "plumbing": plumbing,
        "edges": count_edges(a.dag),
        "rchar_bytes": rchar,
        "wchar_bytes": wchar,
        "refs": refs,
        "producers": a.producers,
        "multiplier": mult,
    }
    m.update(probe_task_dirs(a.workdir, a.probe, stages))
    if a.gc_logs:
        m["driver_heap_bytes"], m["driver_heap_peak_bytes"] = driver_heap(a.gc_logs)
    if a.wall_seconds:
        m["wall_seconds"] = round(a.wall_seconds, 1)
    if a.gathers:
        m["gathers"] = a.gathers.split(",")
    if a.value_gathers:
        m["value_gathers"] = a.value_gathers.split(",")
    print(json.dumps(m))


if __name__ == "__main__":
    main()
