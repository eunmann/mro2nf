// The stage processes every call-graph node runs through, each node
// including them under its call's name and its phase's, in the workflow of
// the pipeline that calls it, so a withName: selector names the node, and
// the sub-workflows that wire a node's instances to them. meta
// carries the node's identity, the cache key of its spec (digest), the
// run's call as CALL carries it (call), the launch params its script reads
// (run), the resources it is scheduled with,
// and its own overrides file (overrides), which PLAN resolved; its GPU
// request is the config's, which reads meta.special per task. Each task
// runs one `mre stage` call: the instance's args, which it builds from the
// inputs it staged, its phase's job as mrp runs it, and the post after it
// that the phase has, each step handing the next what it needs in memory.
// A split's chunks and join stage the split's inputs and build its args
// again, so no task outputs args: each links the files they name where
// Nextflow staged them, which an object-store work dir would otherwise
// receive as one copy per fork.

// shq quotes s for the shell: every value a script names goes through it.
def shq(s) {
    return "'" + s.toString().replace("'", "'\\''") + "'"
}

// changed is each of values unequal to its entry in defaults by Java's
// equals, which tells an int from a float of the same value, as Groovy's ==
// does not.
def changed(Map values, Map defaults) {
    return values.findAll { k, v -> !java.util.Objects.equals(v, defaults[k]) }
}

// ordered is the items of [fork key, item] pairs by key, ordinal by
// ordinal, then by the output each holds. A task stages such a gather as
// one list, whose order is part of its -resume key and would otherwise be
// the order the tasks producing it completed in.
def ordered(List pairs) {
    return pairs.sort(false) { a, b -> keyOrder(a[0], b[0]) ?: itemName(a[1]) <=> itemName(b[1]) }.collect { p -> p[1] }
}

// An item is one thing an instance posted for its readers: an output, a
// fork element or a partner element. It is a dir a reader stages, or a
// value record a reader gets as a value, which leads with the path of the
// dir it stands in for below the post's outs or forks dir and a colon (mre
// stage -field-values, -fork-values): <output>, or <root>/<element>. A dir
// that names a file by reference, one its task staged from where its
// producer wrote it, comes as a list of the dir and the ordinal dir of
// each such file where it lies (referred), which a reader stages with it.
// itemName is the name of an item's dir, the output an outs item holds,
// and itemParent the name of the dir above it, the root or partner a fork
// item is of; bundlesOf are the dirs of a list of items, refsOf the
// ordinal dirs they name that lie in none of those dirs (unstaged), and
// recordsOf its value records.
def itemPath(e) {
    if (e instanceof List) {
        return itemPath(e[0])
    }
    return (e instanceof Path) ? [e.parent.name, e.name] : e.substring(0, e.indexOf(':')).tokenize('/')
}

def itemName(e) {
    return itemPath(e)[-1]
}

def itemParent(e) {
    return itemPath(e)[-2]
}

def bundlesOf(List items) {
    return items.findAll { e -> e instanceof Path || e instanceof List }.collect { e -> (e instanceof List) ? e[0] : e }
}

def refsOf(List items) {
    return unstaged(items.findAll { e -> e instanceof List }.collectMany { e -> e.drop(1) }, bundlesOf(items))
}

// unstaged is the ordinal dirs rs a task stages by reference, each once,
// but those that lie in a dir it stages whole, ds: mre resolves a
// reference among the files of every item the task stages, so such a file
// would otherwise be staged twice.
def unstaged(List rs, List ds) {
    def whole = ds.toSet()
    def seen = [] as Set
    return rs.findAll { r -> !whole.contains(r.parent.parent) && seen.add(r) }
}

def recordsOf(List items) {
    return items.findAll { e -> !(e instanceof Path || e instanceof List) }
}

// sources maps each item a task staged, by the path the task staged it at,
// to where it lies: an outs or element bundle (in/u<i>), the bundle of a
// file staged by reference (refs/<i>), and a split's chunk and its outs
// (chunks/<name>, chunkouts/<name>). Nextflow replaces a stageAs pattern's
// ? with the position, from 1, of the path in the list it stages.
def sources(List us, List rs, List cs, List os) {
    def m = [:]
    us.eachWithIndex { p, i -> m['in/u' + (i + 1)] = p }
    rs.eachWithIndex { p, i -> m['refs/' + (i + 1)] = p.parent.parent }
    cs.each { p -> m['chunks/' + p.name] = p }
    os.each { p -> m['chunkouts/' + p.name] = p }
    return m
}

// written maps each dir a task wrote, ds, by the path it wrote it at, below
// under: outs/<output> and chunks/<name> as they lie, and forks/<root>/<fork>
// (postFlags: -fields outs, -forks forks).
def written(List ds, String under) {
    return ds.collectEntries { d -> [(under + itemPath(d).join('/')): d] }
}

// referred is the dirs a task wrote, each with the ordinal dir of every
// file it names by reference (mre stage -field-refs, -fork-refs,
// -out-refs: one line of space-separated records, each of the dir's last
// two path components, the path the task staged the item the file lies in
// at, and its ordinal dir there), where src, the items the task staged
// (sources) and those it wrote (written), holds it.
def referred(List ds, String refs, Map src) {
    def by = refs.tokenize(' ').collect { r -> r.split('\t') }.groupBy { f -> f[0] }
    return ds.collect { d ->
        def rs = by[itemPath(d).join('/')]
        rs ? [d] + rs.collect { f ->
            if (src[f[1]] == null) {
                error("${d} names a file in ${f[1]}, which its task neither staged nor wrote")
            }
            src[f[1]].resolve(f[2])
        } : d
    }
}

def keyOrder(List a, List b) {
    def c = [a, b].transpose().collect { x, y -> x <=> y }.find { v -> v != 0 }
    return c ?: a.size() <=> b.size()
}

// code names the entry .mro and the include path of the run's invocation
// below root: '' for a stage task, which finds the code at the paths the
// project was transpiled from, on the host or in the image, or the
// project's copy of its .mro files a task staged. Martian resolves the
// entry's includes and stage code beside it, and the _jobinfo invocation
// records its include.
def code(Map meta, String root) {
    return "-entry ${shq(root + meta.entry)} -mropath ${shq(meta.mropath.tokenize(':').collect { p -> root + p }.join(':'))}"
}

// graph names the invocation an mre call-graph subcommand compiles: the
// run's call in call.b64, which the task wrote (callScript) or staged
// (callStaged), over the entry's declarations. It names the project's build
// too, as -resume may reuse a PLAN that checked another mre.
def graph(Map meta, String root) {
    return "-build ${shq(meta.build)} ${code(meta, root)} -call call.b64"
}

// callScript writes the run's call into call.b64 when CALL carries it
// inline, and nothing when the task stages it. The here-document's lines
// start their own lines, where the script's indent does not reach.
def callScript(Map meta) {
    return (meta.call instanceof Path) ? '' : "cat > call.b64 <<'MRO2NF_CALL'\n${meta.call}\nMRO2NF_CALL"
}

// callStaged is the call file a task stages as call.b64: the one CALL
// staged, or none.
def callStaged(Map meta) {
    return (meta.call instanceof Path) ? [meta.call] : []
}

// args is what a task builds the instance's args from: what it
// staged, the files it staged by reference, the value records it wrote
// into values, its entry fork records, which are base64 and need no
// quoting, and the entry files it staged below entry/, by their indices
// among the run's, which it wrote into leaves. The driver ran the instance
// because its gates hold it enabled; mre must agree, and the node must
// compile to the spec PLAN planned.
def args(Map meta, List forks, List values, List leaves) {
    def cmd = "-digest ${meta.digest} -in in -refs refs"
    if (values) {
        cmd += ' -values values'
    }
    forks.each { f -> cmd += " -fork ${f}" }
    if (leaves) {
        cmd += ' -leaves leaves'
    }
    return cmd
}

// recordsFile writes records into the file name, a line each: a task's
// value records, base64 after an item's path, or its entry file indices,
// none of which need quoting. As arguments, a gather's records or a wide
// instance's indices could pass the kernel's limit on a command line. The
// here-document's lines start their own lines, where the script's indent
// does not reach.
def recordsFile(String name, List records) {
    def end = "MRO2NF_${name.toUpperCase()}"
    return records ? "cat > ${name} <<'${end}'\n${records.join('\n')}\n${end}" : ''
}

// pool names the pool mrp's local job manager grants a job from, its
// --localcores and --localmem, where local, params.mro2nf_local_jobs as the
// task's meta carries it, holds: the cpus and whole GB of memory
// process.resourceLimits clamps the task to, so a job granted the whole
// pool requests no more than its task is given.
def pool(task, Boolean local) {
    if (!local) {
        return ''
    }
    def lim = task.resourceLimits ?: [:]
    if (!lim.cpus || !lim.memory) {
        error('params.mro2nf_local_jobs grants each job from process.resourceLimits, which sets no cpus or memory')
    }
    return " -local-cores ${lim.cpus as int} -local-mem-gb ${Math.max(1L, memoryOf(lim.memory).toGiga())}"
}

// memoryOf is a memory setting, a MemoryUnit or its text, as a MemoryUnit.
def memoryOf(setting) {
    return (setting instanceof nextflow.util.MemoryUnit) ? setting : nextflow.util.MemoryUnit.of(setting.toString())
}

// checkPool compares, for a run whose jobs are granted from a local pool,
// what one task is clamped to, process.resourceLimits, with what the tasks
// running at once share, the local executor's cpus and memory. A -c config
// is read after the profile that sets both, so one that sets the clamp
// leaves the pool the host's, which the run warns of; and one that sets the
// params cores and mem sets neither, which fails the run. Before 26.10 the
// local executor can miscount the cpus and memory its tasks hold
// (nextflow-io/nextflow#7816): too few free, and a job that needs them waits
// forever; too many, and more tasks run at once than the pool allows. No
// setting avoids it while tasks share a pool, so the run warns.
def checkPool(Boolean local, cores, mem) {
    if (local && nextflow.version.matches('<26.10.0')) {
        log.warn("Nextflow ${nextflow.version} can hang a local run, with a task queued and none running, or run more tasks at once than the pool allows (nextflow-io/nextflow#7816): use 26.10 or later, or stop a hung run and -resume it")
    }
    def conf = nextflow.Global.session.config
    def lim = conf.navigate('process.resourceLimits')
    if (!local || !(lim instanceof Map) || !lim.cpus || !lim.memory) {
        return
    }
    def cpus = [lim.cpus as int, (conf.navigate('executor.$local.cpus') ?: conf.navigate('executor.cpus') ?: nextflow.util.SysHelper.getAvailCpus()) as int]
    def memory = [memoryOf(lim.memory), memoryOf(conf.navigate('executor.$local.memory') ?: conf.navigate('executor.memory') ?: nextflow.util.SysHelper.getAvailMemory())]
    if ((cores && !((cores as int) in cpus)) || (mem && !(memoryOf("${mem} GB") in memory))) {
        error('mro2nf_localcores or mro2nf_localmem is set in a -c config, which is read after the profile that uses it: set it on the command line or in a -params-file')
    }
    if (cpus[0] != cpus[1] || memory[0] != memory[1]) {
        log.warn("process.resourceLimits caps one task at ${cpus[0]} cpus and ${memory[0]}, and executor.cpus and executor.memory let the tasks running at once use ${cpus[1]} cpus and ${memory[1]}: mrp's --localcores and --localmem set both, as --mro2nf_localcores and --mro2nf_localmem do")
    }
}

// mreStage runs the task's phase through mre stage, under the launch
// params its meta carries (run), which key the task's -resume.
def mreStage(task, Map meta, phase, rest) {
    def run = meta.run
    def cmd = "${shq(run.mre)} stage -phase ${phase} ${graph(meta, '')} -node ${shq(meta.node)} -psid ${shq(run.psid)} -uuid ${shq(run.uuid)} -pipelines-version ${shq(meta.pipelines)} -run-workdir ${shq(run.workdir)} -work .${pool(task, run.local_jobs)}"
    if (run.adapters) {
        cmd += " -adapters ${shq(run.adapters)}"
    }
    if (run.mrjob) {
        cmd += " -mrjob ${shq(run.mrjob)}"
    }
    if (run.monitor) {
        cmd += ' -monitor'
    }
    if (run.profile) {
        cmd += " -profile ${shq(run.profile)}"
    }
    if (run.confine) {
        cmd += ' -confine'
    }
    if (run.s3_mount) {
        cmd += " -s3-mount ${shq(run.s3_mount)}"
    }
    if (run.input_roots) {
        cmd += " -input-roots ${shq(run.input_roots)}"
    }
    if (run.host_in_place) {
        cmd += ' -host-in-place'
    }
    if (meta.overrides) {
        cmd = "printf '%s\\n' ${shq(meta.overrides)} > overrides.json\n${cmd} -overrides overrides.json"
    }
    return cmd + ' ' + rest
}

// postFlags name where a task that posts its instance's outs writes them,
// one bundle per output, or member of one, a reader reads, and the fork and
// partner elements they set, one dir per element, or for each with no file
// leaf and small JSON a value record; the files those dirs name by
// reference; and the gates they set.
// The task emits them as one tuple, posted: [key, outs dirs, outs value
// records, outs refs, fork dirs, fork value records, fork refs, gates]. An
// output a node's readers do not consume still costs Nextflow's DAG an
// edge, so each posting process has the one.
def postFlags() {
    return '-fields outs -field-values outs_values -field-refs outs_refs -forks forks -fork-values fork_values -fork-refs fork_refs -gates gates'
}

// captured sets a shell variable to the content of each file a task emits
// as a value, of the file's name, which an env output reads. An eval output
// reads a file as well, but Nextflow 26.04 numbers a run's eval outputs by
// the modules it loaded before and keys a task on the number, so a
// sub-pipeline call added to the .mro would re-run every task of those after
// it (nextflow-io/nextflow#7572, fixed by 26.10).
def captured(List files) {
    return files.collect { f -> "${f}=\$(cat ${f})" }.join('\n')
}

// resources reads the table a split writes (mre stage -phase split): per
// chunk, by its name, and for the join, the cpus, memory, vmem and special its
// job is scheduled with, those its _jobinfo records. The table is a file
// the driver reads, not an eval output, which Nextflow joins line by line
// in time quadratic in the chunks.
def resources(Path table) {
    return table.readLines().collectEntries { l ->
        def f = l.split('\t', 5)
        [(f[0]): [cpus: f[1] as int, mem_gb: f[2] as double, vmem_gb: f[3] as double, special: f[4]]]
    }
}

// requested is the memory a stage task asks its executor for. A job granted
// from a local pool takes its grant, whole MB, as Groovy prints a small
// number of GB with an exponent, which Nextflow refuses. Elsewhere it is what
// mrp's cluster job managers put in a job's template
// (core/jobmanager_remote.go:197, :237): whole GB, rounded up, of vmem_gb
// where the jobmode sets mem_is_vmem and it is the larger
// (jobmanagers/config.json), and on LSF whole MB. HealthOmics gives a task
// whole GiB too, but rounds a fraction down, and refuses 0. The job sees what
// it was granted, whatever its task asks for.
def requested(task, Map meta) {
    if (meta.run.local_jobs || task.executor == 'lsf') {
        return "${Math.ceil(meta.mem_gb * 1024) as long} MB"
    }
    def gb = (task.executor in ['sge', 'pbs', 'pbspro']) ? Math.max(meta.mem_gb, meta.vmem_gb) : meta.mem_gb
    return "${Math.ceil(gb) as long} GB"
}

// checkPath fails the run if path, what tasks stage files from, holds a
// character Nextflow's stage-in script leaves for bash to expand: in
// run[1]/, a task would stage the files of a run1/ beside it.
def checkPath(String what, path) {
    def unsafe = path.toString().find('[*?\\[\\]{}$\\x00-\\x1f\\x7f]')
    if (unsafe) {
        error("the ${what} ${path} holds '${unsafe}', which Nextflow's task stage-in script leaves unquoted, so bash could stage another file: rename it")
    }
}

// checkMount fails the run if dir, a value of the param name, is no dir a
// container can mount where every task finds it, or aws.batch.volumes, which
// the awsbatch profile derives from the param, does not mount it: a -c
// config, read after the profile, changes the param alone.
def checkMount(String name, String dir) {
    if (!(dir ==~ '/[^,:\'"`$\\\\*?\\[\\]{}\\x00-\\x1f\\x7f]+') || dir.tokenize('/').any { p -> p in ['.', '..'] } || !dir.tokenize('/')) {
        error("${name} names '${dir}': pass an absolute directory below /, without a comma, colon, quote, backslash or character a shell expands")
    }
    def volumes = nextflow.Global.session.config.navigate('aws.batch.volumes')
    if (!volumes || runsDocker()) {
        return
    }
    def paths = ((volumes instanceof List) ? volumes : volumes.toString().tokenize(',')).collect { v -> v.toString().trim().tokenize(':') }.collect { v -> v.size() > 1 ? v[1] : v[0] }
    if (!paths.any { p -> dir == p || dir.startsWith(p + '/') }) {
        error("aws.batch.volumes does not mount ${dir}, a value of ${name}: pass --${name} or a -params-file, or set both in the -c config")
    }
}

// checkMounts fails the run unless checkMount passes the S3 mount and each
// dir of roots, the value of mro2nf_input_roots, and if one of those leads
// to a dir that is or holds workDir, whose tasks' files no root may hold:
// inside a container PLAN sees the path it is mounted at, not where it
// leads. PLAN checks that a task sees each root.
def checkMounts(s3Mount, roots, java.nio.file.Path workDir) {
    if (s3Mount) {
        checkMount('mro2nf_s3_mount', s3Mount.toString())
    }
    (roots ? roots.toString().split(':', -1).toList() : []).each { d ->
        checkMount('mro2nf_input_roots', d)
        def root = java.nio.file.Paths.get(d)
        if (workDir.fileSystem == root.fileSystem && java.nio.file.Files.exists(root) && workDir.toRealPath().startsWith(root.toRealPath())) {
            error("mro2nf_input_roots names '${d}', which is or holds the run's work directory, ${workDir.toRealPath()}")
        }
    }
}

// runsDocker is whether Nextflow itself runs the tasks' containers, under
// Docker, so takes mounts as container options, not as AWS Batch's volumes.
def runsDocker() {
    def config = nextflow.Global.session.config
    return config.navigate('docker.enabled') && config.navigate('process.executor') != 'awsbatch'
}

// containerFlags are the containerOptions of a process: those the run's
// config sets every process, which the process's own directive would
// otherwise replace, then, under Docker, a read-only mount of each input
// root at its own path. As the task's directive they read the root a -c
// config sets, and leave docker.runOptions as the run's configs have it.
// AWS Batch mounts the roots as volumes.
def containerFlags(task, Map meta) {
    def conf = nextflow.Global.session.config.navigate('process.containerOptions')
    def own = (conf instanceof Closure) ? conf.cloneWith([task: task, meta: meta]).call() : conf
    if (!meta.run.input_roots || !runsDocker()) {
        return own
    }
    def mounts = meta.run.input_roots.toString().tokenize(':').collect { d -> "--mount ${shq("type=bind,source=${d},target=${d},readonly")}" }
    return ([own] + mounts).findAll().join(' ')
}

// schedulerOptions are the clusterOptions of a stage task: those the run's
// config sets every process, which a stage process's own directive would
// otherwise replace, then mapped, those job_resources maps the job's special
// value to. Two strings join into one, as Nextflow's PBS executors look
// for the -l of a string, not of a list's items, which they quote.
def schedulerOptions(task, Map meta, mapped) {
    def conf = nextflow.Global.session.config.navigate('process.clusterOptions')
    def own = (conf instanceof Closure) ? conf.cloneWith([task: task, meta: meta]).call() : conf
    if (!own || !mapped) {
        return own ?: mapped ?: ''
    }
    return (own instanceof List) ? own + [mapped] : "${own} ${mapped}"
}

// forkTag names an instance in its tasks' names, beside its process, whose
// fully qualified name is its node's Martian path: its ordinal of each of
// the node's roots, from 0 in mrp's fork order.
def forkTag(List key) {
    return "fork${key.join('.') ?: 0}"
}

process STAGE {
    tag "${forkTag(key)}"
    cpus { meta.cpus }
    memory { requested(task, meta) }
    clusterOptions { schedulerOptions(task, meta, params.job_resources[meta.special]) }
    containerOptions { containerFlags(task, meta) }

    input:
    tuple val(meta), val(key), val(forks), val(values), path(ups, stageAs: 'in/u?', arity: '0..*'), path(refs, stageAs: 'refs/?/f/*', arity: '0..*'), val(leaves), path(entry, stageAs: 'entry/?/*', arity: '0..*'), path(cf, stageAs: 'call.b64', arity: '0..*')

    output:
    tuple val(key), path('outs/*', type: 'dir', arity: '0..*'), env('outs_values'), env('outs_refs'), path('forks/*/*', type: 'dir', arity: '0..*'), env('fork_values'), env('fork_refs'), env('gates'), emit: posted

    script:
    """
    ${callScript(meta)}
    ${recordsFile('values', values)}
    ${recordsFile('leaves', leaves)}
    mkdir -p in refs
    ${mreStage(task, meta, 'main', "${args(meta, forks, values, leaves)} -args args ${postFlags()}")}
    ${captured(['outs_values', 'outs_refs', 'fork_values', 'fork_refs', 'gates'])}
    """
}

process STAGE_SPLIT {
    tag "${forkTag(key)}"
    cpus { meta.cpus }
    memory { requested(task, meta) }
    clusterOptions { schedulerOptions(task, meta, params.job_resources[meta.special]) }
    containerOptions { containerFlags(task, meta) }

    input:
    tuple val(meta), val(key), val(forks), val(values), path(ups, stageAs: 'in/u?', arity: '0..*'), path(refs, stageAs: 'refs/?/f/*', arity: '0..*'), val(leaves), path(entry, stageAs: 'entry/?/*', arity: '0..*'), path(cf, stageAs: 'call.b64', arity: '0..*')

    output:
    tuple val(meta), val(key), path('chunks/chnk*', type: 'dir', arity: '0..*'), path('chunks/join.json'), path('chunks/resources.tsv'), path('chunk_refs'), emit: split

    script:
    """
    ${callScript(meta)}
    ${recordsFile('values', values)}
    ${recordsFile('leaves', leaves)}
    mkdir -p in refs
    ${mreStage(task, meta, 'split', "${args(meta, forks, values, leaves)} -args args -o chunks -out-refs chunk_refs")}
    """
}

process STAGE_MAIN {
    tag "${forkTag(key)} ${name}"
    cpus { meta.cpus }
    memory { requested(task, meta) }
    clusterOptions { schedulerOptions(task, meta, params.job_resources[meta.special]) }
    containerOptions { containerFlags(task, meta) }

    // The chunk is staged below chunk/: the job's metadata dir is named as
    // the chunk, and must not write through the link into the split's.
    input:
    tuple val(meta), val(key), val(forks), val(values), path(ups, stageAs: 'in/u?', arity: '0..*'), path(refs, stageAs: 'refs/?/f/*', arity: '0..*'), val(leaves), path(entry, stageAs: 'entry/?/*', arity: '0..*'), val(name), path(chunk, stageAs: 'chunk/*'), path(cf, stageAs: 'call.b64', arity: '0..*')

    output:
    tuple val(meta), val(key), path('chunkout/*', type: 'dir'), env('chunkout_refs'), emit: chunk

    script:
    """
    ${callScript(meta)}
    ${recordsFile('values', values)}
    ${recordsFile('leaves', leaves)}
    mkdir -p in refs
    ${mreStage(task, meta, 'main', "${args(meta, forks, values, leaves)} -args args -chunk ${shq(chunk)} -o ${shq('chunkout/' + name)} -out-refs chunkout_refs")}
    ${captured(['chunkout_refs'])}
    """
}

process STAGE_JOIN {
    tag "${forkTag(key)}"
    cpus { meta.cpus }
    memory { requested(task, meta) }
    clusterOptions { schedulerOptions(task, meta, params.job_resources[meta.special]) }
    containerOptions { containerFlags(task, meta) }

    input:
    tuple val(meta), val(key), val(forks), val(values), path(ups, stageAs: 'in/u?', arity: '0..*'), path(refs, stageAs: 'refs/?/f/*', arity: '0..*'), val(leaves), path(entry, stageAs: 'entry/?/*', arity: '0..*'), path(chunks, stageAs: 'chunks/*', arity: '0..*'), path('chunks/join.json'), path(couts, stageAs: 'chunkouts/*', arity: '0..*'), path(cf, stageAs: 'call.b64', arity: '0..*')

    output:
    tuple val(key), path('outs/*', type: 'dir', arity: '0..*'), env('outs_values'), env('outs_refs'), path('forks/*/*', type: 'dir', arity: '0..*'), env('fork_values'), env('fork_refs'), env('gates'), emit: posted

    script:
    """
    ${callScript(meta)}
    ${recordsFile('values', values)}
    ${recordsFile('leaves', leaves)}
    mkdir -p in refs
    ${mreStage(task, meta, 'join', "${args(meta, forks, values, leaves)} -args args -chunks chunks -chunkouts chunkouts ${postFlags()}")}
    ${captured(['outs_values', 'outs_refs', 'fork_values', 'fork_refs', 'gates'])}
    """
}

// locations writes the file mre outs names an unpublished file by: each
// item OUTS staged, and the bundle of each file it staged by reference,
// refs/<i>, and where its producing task's work dir keeps it, which no
// task sees of itself. The here-document's lines start their own lines,
// where the script's indent does not reach.
def locations(ups, List locs, List refLocs) {
    def lines = [ups, locs].transpose().collect { u, l -> "${u}\t${l}\n" } + refLocs.withIndex().collect { l, i -> "refs/${i + 1}\t${l}\n" }
    return "cat > locations <<'MRO2NF_LOCATIONS'\n${lines.join('')}MRO2NF_LOCATIONS"
}

// skeletons are the skeletons of the bundle dirs ds (mre's
// shim.SkeletonFile): their paths and records, none of their files' bytes,
// which OUTS stages in their place.
def skeletons(List ds) {
    return ds.collect { d -> d.resolve('.mre-skeleton.json') }
}

// bundleLocations are where the producing task's work dir keeps the bundle
// of each of the skeletons ss.
def bundleLocations(List ss) {
    return ss.collect { s -> s.parent.toUriString() }
}

// refBundles are the bundles holding the files items name by reference
// that no item holds (refsOf), each once, in the order they come: a set
// keeps them in time linear in them, where List.unique compares each with
// every one it kept.
def refBundles(List items) {
    return new LinkedHashSet(refsOf(items).collect { r -> r.parent.parent }).toList()
}

// published is the published tree the manifest in OUTS's publish dir p
// lists: each entry's source and its path in the tree. A source lies in
// the work dir of the task that wrote it, OUTS's own below p for a file no
// stage task wrote, as Nextflow publishes no other file. A stage chooses
// its files' names, so the driver globs none.
def published(Path p) {
    return new groovy.json.JsonSlurper().parseText(p.resolve('publish.json').text).withIndex().collect { e, i -> [publishedSource(p, e, p.parent.resolve("links/${i}")), e.path] }
}

// publishedSource is the source of the manifest entry e, whose link, if it
// needs one (publishable), lies at link: in OUTS's task dir, which the driver
// made, not below p, which a container's user may own. An empty dir
// (e.dir) OUTS made below p the driver makes again, as an upload to an
// object store creates no object for an empty dir, and nf-amazon makes a
// dir as an empty `<key>/` object.
def publishedSource(Path p, Map e, Path link) {
    if (!e.local) {
        return publishable(pathOf(e.source), link)
    }
    def src = p.resolve(e.source)
    if (e.dir) {
        src.mkdirs()
    }
    return src
}

// endsBlank is whether Nextflow refuses to read a path from the text at
// (FileHelper.asPath), as it ends in a blank by Java's regular expressions:
// a space, a tab, a line break, a form feed or a vertical tab, or one of
// those before a Unicode line end.
def endsBlank(String at) {
    return at.find('\\s$') != null
}

// publishable is src, a file or dir a task wrote, by a path the run's
// Nextflow publishes from. Before 26.10 the publisher reads each source's
// path back from its text (PublishDir.dedupPaths), which fails on one that
// ends in a blank (endsBlank), and publishes nothing after it. So such a dir
// goes by its own entry `.`, and such a file by a link to it at link, whose
// target is what a copy copies. An object store holds no link: there src goes
// as it is, and the run fails, naming it (failUnpublished).
def publishable(Path src, Path link) {
    if (!endsBlank(src.toString()) || !nextflow.version.matches('<26.10.0') || src.fileSystem != java.nio.file.FileSystems.default) {
        return src
    }
    if (src.isDirectory()) {
        return src.resolve('.')
    }
    if (!java.nio.file.Files.isSymbolicLink(link)) {
        link.parent.mkdirs()
        java.nio.file.Files.createSymbolicLink(link, src)
    }
    return link
}

// pathOf is the path at names, a glob's characters its own. file() refuses
// one that ends in a blank (endsBlank), as a stage's file name may, so each
// such name is resolved from its dir.
def pathOf(String at) {
    if (!endsBlank(at)) {
        return file(at, glob: false)
    }
    def cut = at.lastIndexOf('/')
    return pathOf(at.substring(0, cut)).resolve(at.substring(cut + 1))
}

// failUnpublished fails a run that Nextflow before 26.10 ends with exit 0
// though it did not publish an output. There an exception while publishing
// ends the output it is in (PublishOp.safeExecute), and is raised again only
// where the run's completion prints the outputs (OutputDsl.apply), whose
// caller logs it and goes on (WorkflowMetadata.invokeOnComplete). This reads
// the outputs as that does, and aborts the run on what they raise, before
// every other completion handler, so each sees a failed run. From 26.10
// publishing aborts the run itself.
def failUnpublished() {
    if (!nextflow.version.matches('<26.10.0')) {
        return
    }
    def session = nextflow.Global.session
    def metadata = session.workflowMetadata
    metadata.onCompleteActions.add(0) {
        if (!session.isSuccess()) {
            return
        }
        try {
            metadata.onCompleteActions.collect { a -> a.owner }.find { o -> o instanceof nextflow.script.OutputDsl }.getOutput()
        } catch (Throwable e) {
            log.error("the run did not publish all of its outputs: ${e.message}", e)
            session.abort(e)
        }
    }
}

// OUTS resolves the pipeline outs from the stage outs and the entry files
// they read and lays out what the run publishes with mrp's own
// post-processing, from the skeletons of the outs, none of the bytes of
// the files a stage task wrote: the outs JSON (json) and the manifest of
// the outs tree (manifest, publish/publish.json), each entry where the task
// that wrote it keeps it, which main.nf's workflow outputs publish from
// there. A published file no stage task wrote, an entry file or a host
// path, it copies into publish/external/, which the manifest names. One
// output dir holds both, as each output is an edge of the run's DAG. It
// runs no stage, so it compiles the project's copy of the .mro files it
// stages.
process OUTS {
    containerOptions { containerFlags(task, meta) }

    input:
    val meta
    path cf, stageAs: 'call.b64', arity: '0..*'
    path ups, stageAs: 'in/u*', arity: '0..*'
    val locs
    path refs, stageAs: 'refs/?', arity: '0..*'
    val refLocs
    val values
    tuple val(leaves), path(entry, stageAs: 'entry/?/*', arity: '0..*')
    path 'mro'

    output:
    path 'pipeline_outs.json', emit: json
    path 'publish', emit: manifest

    script:
    """
    ${callScript(meta)}
    ${recordsFile('values', values)}
    ${recordsFile('leaves', leaves)}
    mkdir -p in refs
    ${locations(ups, locs, refLocs)}
    ${shq(meta.run.mre)} outs ${graph(meta, 'mro')} -in in -refs refs${values ? ' -values values' : ''} -locations locations${leaves ? ' -leaves leaves' : ''} -manifest publish/publish.json -json pipeline_outs.json
    """
}

// CALL is the run's call, base64 of its gzip, as every task gets it:
// inline, a value its script writes (callScript), when it is at most bound
// bytes, or else a file the driver writes once per run and each task
// stages (callStaged).
// The call grows with the entry values; inline, a large one would grow
// every task's script, and the -resume key Nextflow hashes from it, while
// a staged file costs each task on an object store a download. collectFile
// names the file's dir by the call and the run's session, which a -resume
// keeps, so a -resume that re-runs PLAN to the same call keeps the -resume
// key of every task staging it.
workflow CALL {
    take:
    call
    bound

    main:
    c = call.branch { v ->
        inline: v.size() <= bound
        staged: true
    }
    out = c.inline.mix(c.staged.collectFile(name: 'call.b64')).first()
    emit:
    out
}

// PLAN's records, as the driver reads them. NODES maps each node to its
// digest, its off flag, the set of its statically disabled fork keys, the
// cpus and memory its first task is scheduled with, its own overrides, the
// positions of its collapsed roots, the positions of the roots its disabled
// keys are over, the vmem of its first task and the dirs of the elements it
// takes (taken), paired with the meta every task shares, so a node reads both
// from one channel.
workflow NODES {
    take:
    nodes
    shared

    main:
    out = nodes.combine(shared).map { s, c -> [s.readLines().collectEntries { l -> def f = l.tokenize(' '); [(f[0]): [f[1], f[2], f[3].tokenize(',').toSet()] + f.subList(4, 8) + [f[8] == '-' ? [] : f[8].tokenize(',').collect { x -> x as int }, f[9], f[10] == '-' ? [:] : f[10].tokenize(',').collate(2).collectEntries()]] }, c] }
    emit:
    out
}

// ENTRY maps each node and fork of the roots PLAN writes to the entry files
// staged there, and each of those to its file(), which globs no name.
workflow ENTRY {
    take:
    files
    leaves

    main:
    out = files.combine(leaves).map { fl, ll ->
        [
            files: fl.readLines().collectEntries { l -> def f = l.tokenize(' '); [(f[0] + ' ' + f[1]): f[2] == '-' ? [] : f[2].tokenize(',')] },
            leaves: ll.readLines().collectEntries { l -> def f = l.tokenize(' '); [(f[0]): file(new String(f[1].decodeBase64(), 'UTF-8'), glob: false)] }
        ]
    }
    emit:
    out
}

// ENTRY_FORKS maps each entry-fed root to its forks, as FORK takes them.
workflow ENTRY_FORKS {
    take:
    roots

    main:
    out = roots.map { s ->
        s.readLines().collect { l -> l.tokenize(' ') }.groupBy { f -> f[0] }.collectEntries { r, fs ->
            [(r): fs.collect { f ->
                def k = f[1].tokenize('.').collect { t -> t as int }
                [k.take(k.size() - 1), k[-1], f[2], f[3]]
            }]
        }
    }
    emit:
    out
}

// ENTRY_ROOT is one entry-fed root's forks of ENTRY_FORKS, a lookup, so
// splitting the one record among the roots is linear in it.
workflow ENTRY_ROOT {
    take:
    records
    root

    main:
    out = records.flatMap { m -> (m[root] ?: []).collect { f -> f + [true] } }
    emit:
    out
}

// PUBLISHED is the outs items of a node the pipeline outs read, each keyed
// by the node and its instance's key, which order OUTS's inputs.
workflow PUBLISHED {
    take:
    outs
    node
    fields

    main:
    out = outs.flatMap { k, ds -> selected(ds, fields).collect { e -> [[node] + k, e] } }
    emit:
    out
}

// HELD is OUTS's items once every node is done, so a run that fails
// publishes nothing, whichever stage fails and when. runs holds each
// instance a node's first task took, which leads with its meta, and each its
// posting task posted, which leads with its key; it ends once every task
// has, and a disabled instance is in neither. A failed task ends its
// channels too, so an instance taken and not posted holds the items for
// good: of a run that is ending, whose failure Nextflow reports, or of one
// told to ignore failures (errorStrategy 'ignore'), which fails here. It is
// a value, as OUTS's other inputs are, so the one task is named OUTS.
workflow HELD {
    take:
    items
    runs

    main:
    lost = runs.reduce(0) { n, v -> v[0] instanceof Map ? n + 1 : n - 1 }
    out = items.map { xs -> [xs] }.combine(lost).first { v -> finished(v[1]) }.map { xs, _n -> xs }
    emit:
    out
}

// finished is whether every instance a run took posted, n being how many
// did not. A run that Nextflow does not end for it fails here.
def finished(Integer n) {
    if (n != 0 && !ending()) {
        error("${n} stage instances failed and their failures were ignored, so the run publishes nothing: fix them and run again with -resume")
    }
    return n == 0
}

// ending is whether Nextflow is ending the run for a failed task. It ends
// the task's channels just before it says so, so this waits a moment.
def ending() {
    def session = nextflow.Global.session
    return (0..50).any { i ->
        sleep(i ? 100 : 0)
        session.isAborted() || session.isCancelled()
    }
}

// The node wiring. main.nf runs each node's instances through these, one
// call per step with the node's static data, so its own lines stay few and
// no generated method grows with the node's wiring. An instance is [key,
// fork records, element items, index tokens]: its ordinal of each of the
// node's roots, the fork records of its entry-fed roots and the fork
// elements of its stage-fed ones, and the index token of its fork of each
// root a zip of the node splits over. A list of positions picks those
// entries of a key (k[at]).
//
// From GATE on, an instance is [join key, key, fork records, element items,
// meta, state, additions...]: the ordinals of the roots its next join is on,
// then what it was before GATE with its tokens replaced by its tasks' meta,
// then its state when it was last keyed, then one addition per join since.
// Through GATED the state is whether it is disabled and each addition a gating
// stage's gate set (disabled); from ENABLED on, the state is the outs items it
// has read and each addition a node's outs (readItems). GATE, REGATE, ENABLED
// and REKEY key it again, keeping v.subList(1, 5) and folding the additions
// into the state.

// FORK extends each instance by one of its node's roots: it joins every
// fork of the root under its own ordinals of the root's outer roots, at
// positions outer. A fork is [outer key, own ordinal, record or element
// item, index token, whether a record]: an entry-fed root's record from
// PLAN (ENTRY_ROOT), a stage-fed root's element its producer posted
// (ELEMENTS), or its record from PLAN where the invocation's entry fixes
// its forks.
workflow FORK {
    take:
    inst
    forks
    outer
    zipped

    main:
    out = inst.map { k, fs, es, tk -> [k[outer], k, fs, es, tk] }.combine(forks, by: 0).map { _o, k, fs, es, tk, own, x, t, rec ->
        [k + [own], rec ? fs + [x] : fs, rec ? es : es + [x], zipped ? tk + [t] : tk]
    }
    emit:
    out
}

// outerOf is the ordinals of a root's outer roots that a fork item named
// name, posted by the producer's instance kp, is under, and the item's own:
// per outer root, at its position in at, the producer's ordinal of it, or, at
// -1, where the producer is not forked on it, the ordinal the item's name
// carries before its own. A fork posted by row carries index tokens there,
// and ROWS keyed it by every outer root, so none is read.
def outerOf(List kp, String name, List at) {
    def t = name.tokenize('@')[0].tokenize('.')
    def named = t.iterator()
    return [at.collect { a -> a >= 0 ? kp[a] : (named.next() as int) }, t[-1] as int]
}

// taken is the dir of the elements named dir, a root's or a partner's, that
// node takes, by its PLAN record in ns: each names the members the run's
// invocation has it read, which its producer's post, of that invocation,
// writes. It is null where node takes none.
def taken(Map ns, String node, String dir) {
    return ns[node]?.get(9)?.get(dir)
}

// rootItem reports whether e is a fork item of root: its fork alone, or with
// its element, of whichever members.
def rootItem(e, String root) {
    def dir = itemParent(e)
    return dir == root || dir == root + '@fork' || dir.startsWith(root + '@of-')
}

// ROWS is the forks of a root its producer posted by row, each row's items,
// keyed by each fork of the root's outer roots that takes it: outer are
// those forks, as FORK extends them, their index tokens naming the row
// among the root's items (rootItem), its counts' too, of the producer's
// instance, at positions at of their key. Another stage's outs fix the outer
// forks, so the producer may hold rows none takes, which are dropped, or
// lack one, where the run fails, as mrp's does. An instance that posted
// nothing was disabled, and its rows have no fork.
workflow ROWS {
    take:
    outer
    forks
    at
    root

    main:
    out = outer.map { k, _fs, _es, tk -> [k[at], k, tk] }.combine(forks.map { kp, ds ->
        [kp, ds.findAll { e -> rootItem(e, root) || itemParent(e) == root + '@count' }.groupBy { e -> itemName(e).tokenize('@')[0].tokenize('.').init().join('.') }]
    }, by: 0).flatMap { _p, k, tk, rows ->
        def row = tk.join('.')
        if (rows && !rows.containsKey(row)) {
            error("no row ${row} for a fork of ${root}: the outputs its map calls zip differ in length or keys")
        }
        rows ? [[k, rows[row]]] : []
    }
    emit:
    out
}

// ELEMENTS is the forks of a stage-fed root its producer posted, one item
// (rootItem) per fork: that with the element node takes, or, where it takes
// none, the fork without it, but none loses a fork the producer posted
// another way alone. A map key's token follows an item's ordinals after an @;
// an array fork's is its ordinal.
workflow ELEMENTS {
    take:
    forks
    nodes
    node
    root
    at
    keyed

    main:
    out = forks.combine(nodes).flatMap { kp, ds, ns, _c ->
        def by = ds.findAll { e -> rootItem(e, root) }.groupBy { e -> itemParent(e) }
        def once = [:]
        ([taken(ns, node, root), root + '@fork', root] + by.keySet().sort()).each { d -> by[d]?.each { e -> once.putIfAbsent(itemName(e), e) } }
        once.values().collect { e ->
            def name = itemName(e)
            def (outer, own) = outerOf(kp, name, at)
            [outer, own, e, keyed ? name.tokenize('@')[1] : own.toString(), false]
        }
    }
    emit:
    out
}

// COUNTS is the count records of a stage-fed root its producer posted, the
// items of forks/<dir>/, its forks' indices under each fork of its outer
// roots, keyed as a node's outs are: [outer key, [record]].
workflow COUNTS {
    take:
    forks
    dir
    at

    main:
    out = forks.flatMap { kp, ds ->
        ds.findAll { e -> itemParent(e) == dir }.collect { e -> [outerOf(kp, itemName(e), at)[0], [e]] }
    }
    emit:
    out
}

// partnerAt is the partner element of m, an instance's by name, at the index
// tokens path, the outermost collection's first: or, where it has none, the
// absent record of the innermost collection there on the way to it.
def partnerAt(Map m, List path, String absent) {
    return m[path.join('.')] ?: (path.size() - 1..0).findResult { n -> m[(path.take(n) + [absent]).join('.')] }
}

// ZIP adds to each instance, whose forks of the roots the zipped rows are
// split over have the index tokens tk[tokens], the partner element of a
// stage's output there, posted by the instance of that stage agreeing with
// it on the stage's roots, at positions at, or, where it has none, an
// absent record, which reads null or a missing element as mrp reads the
// output's element there (partnerAt). The elements are those named partner
// that node takes. With limits, only an instance that meets one gets it
// (within).
workflow ZIP {
    take:
    inst
    forks
    nodes
    at
    node
    partner
    tokens
    absent
    limits

    main:
    out = inst.map { k, fs, es, tk -> [k[at], k, fs, es, tk] }.combine(forks.combine(nodes).map { kq, ds, ns, _c ->
        def dir = taken(ns, node, partner)
        [kq, ds.findAll { e -> itemParent(e) == dir }.collectEntries { e -> [(itemName(e)): e] }]
    }, by: 0).map { _q, k, fs, es, tk, m ->
        def mine = !limits || limits.any { l -> within(k, l) }
        [k, fs, mine ? es + ([partnerAt(m, tk[tokens], absent)] - [null]) : es, tk]
    }
    emit:
    out
}

// AFTER holds PLAN's node records until a preflight is done: each node
// waiting for it gates its instances (GATE) on the records it holds.
workflow AFTER {
    take:
    nodes
    done

    main:
    out = nodes.combine(done).map { ns, c, _d -> [ns, c] }
    emit:
    out
}

// GATE gives each instance the meta of its node's tasks, planned from its
// node's PLAN record and its own meta, which it carries on as its d, and
// whether that record disables it: the whole node, or the instance's fork,
// by its ordinals of the roots the record's disabled keys are over (r[7]).
// It keys each by its ordinals, at positions next, of the roots of the
// gating stage its node's first GATED joins on.
workflow GATE {
    take:
    inst
    nodes
    meta
    next

    main:
    out = inst.combine(nodes).flatMap { k, fs, es, _tk, ns, c ->
        def r = ns[meta.node]
        representative(k, r) != null ? [] : [[k[next], k, fs, es, planned(c, meta, r), r[1] == '1' || r[2].contains(k[r[7]].join('.'))]]
    }
    emit:
    out
}

// representative is, of instance key k of a node whose PLAN record is r,
// the key of the instance that runs its job, where the invocation's node is
// not forked on some of the roots k has ordinals of (r[6], positions in
// k): its job is the same at every fork of them, which runs at ordinal 0
// of each and serves the rest. It is null for an instance that runs its own.
def representative(List k, List r) {
    def collapse = r[6] == '-' ? [] : r[6].tokenize(',').collect { x -> x as int }
    if (!collapse.any { x -> k[x] != 0 }) {
        return null
    }
    return (0..<k.size()).collect { x -> x in collapse ? 0 : k[x] }
}

// ALIASES pairs each instance of a node that runs no job of its own, by its
// key, with its representative's, whose posted items serve it (ALIASED).
workflow ALIASES {
    take:
    inst
    nodes
    meta

    main:
    out = inst.combine(nodes).flatMap { k, _fs, _es, _tk, ns, _c ->
        def rep = representative(k, ns[meta.node])
        rep == null ? [] : [[rep, k]]
    }
    emit:
    out
}

// ALIASED is a collapsible node's posted items, by key, each instance's own
// and, for each instance that runs no job of its own, its representative's.
workflow ALIASED {
    take:
    items
    aliases

    main:
    out = items.mix(aliases.combine(items, by: 0).map { _r, k, x -> [k, x] })
    emit:
    out
}

// GATES is a gating stage's posted gates, each instance's as a set, built
// once however many nodes it gates; a disabled instance posts none.
workflow GATES {
    take:
    posted
    skip

    main:
    out = posted.map { v -> [v[0], v[7].tokenize(' ').toSet()] }.mix(skip.map { v -> [v[1], [].toSet()] })
    emit:
    out
}

// disabled is whether instance v, in the wiring's layout from GATE on, is
// disabled: as it was when it was last keyed, its state v[5], or by the gate
// sets of each gating stage it was joined to since, its additions, each
// gate's of gates, [ext, token], naming it by the token and its ordinals of
// the gate's own roots, at positions ext.
def disabled(List v, List gates) {
    def gss = v.drop(6)
    if (gss.size() != gates.size()) {
        error("an instance was joined to ${gss.size()} gating stages since it was keyed, which ${gates.size()} gates name")
    }
    return v[5] || [gss, gates].transpose().any { gs, g -> gs.contains(g[1] + v[1][g[0]].join('.')) }
}

// GATED adds to each instance, which leads with its ordinals of a gating
// stage's roots, the gates that stage's GATES posted there. A run of gates
// joining on the same roots is a combine each: REGATE keys an instance
// again only between gates joining on other roots, and it and ENABLED
// decide it from the gates of each (disabled). A map per gate cost
// CellRanger an edge of Nextflow's DAG per gate.
workflow GATED {
    take:
    gated
    gates

    main:
    out = gated.combine(gates, by: 0)
    emit:
    out
}

// REGATE keys each instance by its ordinals, at positions next, of the
// roots of the gating stage its node's next GATED joins on, with whether
// it is disabled so far, by the gates it was joined to since it was last
// keyed.
workflow REGATE {
    take:
    gated
    gates
    next

    main:
    out = gated.map { v -> [v[1][next]] + v.subList(1, 5) + [disabled(v, gates)] }
    emit:
    out
}

// ENABLED splits the instances the driver runs, which go on to stage what
// they read, from those it disables (disabled, by the gates it was joined
// to since it was last keyed), which run no task and lead with the key the
// gates left them. An instance it runs leads with its ordinals, at
// positions at, of the roots its node's first READ joins on.
workflow ENABLED {
    take:
    gated
    gates
    at

    main:
    b = gated.branch { v ->
        skip: disabled(v, gates)
        run: true
    }
    emit:
    run = b.run.map { v -> [v[1][at]] + v.subList(1, 5) + [[]] }
    skip = b.skip
}

// selected is the items of ds of the outputs a reader reads, fields, or
// all of them where fields is null.
def selected(List ds, List fields) {
    return fields == null ? ds : ds.findAll { e -> itemName(e) in fields }
}

// readItems is the outs items instance v, in the wiring's layout from GATE
// on, read: those it was last keyed with, its state v[5], then, of the outs
// of each node it read since, its additions, the outputs fields gives that
// read.
def readItems(List v, List fields) {
    def dss = v.drop(6)
    if (dss.size() != fields.size()) {
        error("an instance read ${dss.size()} nodes since it was keyed, which ${fields.size()} reads name")
    }
    return v[5] + [dss, fields].transpose().collectMany { ds, f -> selected(ds, f) }
}

// READ adds to each instance, which leads with its ordinals of the roots
// it shares with one node, that node's outs, keyed as ups keys them. A
// node's outs are keyed by its whole key, which a reader sharing every
// root of it holds, so the reader combines them as they come, and a run of
// reads joining on the same roots is a combine each: REKEY keys an
// instance again only between reads joining on other roots, and it and
// INPUT pick the outputs each read reads. Each step per read cost
// CellRanger an edge of Nextflow's DAG per read.
workflow READ {
    take:
    inst
    ups

    main:
    out = inst.combine(ups, by: 0)
    emit:
    out
}

// REKEY keys each instance by its ordinals, at positions next, of the
// roots its node's next READ joins on, with the outs items it read so far,
// of the outputs fields gives each read since it was last keyed.
workflow REKEY {
    take:
    inst
    fields
    next

    main:
    out = inst.map { v -> [v[1][next]] + v.subList(1, 5) + [readItems(v, fields)] }
    emit:
    out
}

// GATHER keys, for each enabled instance, the outs of every instance under
// it of a node forked on roots it is not, once all are in, ordered by the
// upstream's key, not by completion; an instance under which there are none
// gathers none.
workflow GATHER {
    take:
    run
    outs
    mine
    theirs
    fields

    main:
    seeds = run.map { v -> [v[1][mine], null] }.unique()
    out = seeds.mix(outs.map { ku, ds -> [ku[theirs], selected(ds, fields).collect { e -> [ku, e] }] }).groupTuple().map { c, dss ->
        [c, ordered(dss.findAll { x -> x != null }.collectMany { x -> x })]
    }
    emit:
    out
}

// NEEDS keys, for each enabled instance, by its whole key, the outs of the
// instances of a node it reads that one of the read's patterns gives it,
// once all are in, ordered by the upstream's key: each instance stages only
// the upstream instances its bindings read. A pattern is [limits, mine,
// theirs]: it gives the instances whose ordinals, at positions theirs, are
// the instance's at positions mine, to an instance whose ordinal at each
// limit's position is one of its ordinals (needed). An instance no pattern
// gives anything gathers none.
workflow NEEDS {
    take:
    run
    outs
    patterns
    fields

    main:
    seeds = run.map { v -> [v[1], null] }
    picks = run.flatMap { v -> needed(v[1], patterns).collect { q -> [q, v[1]] } }
    ups = outs.flatMap { ku, ds ->
        def es = selected(ds, fields)
        (0..<patterns.size()).collect { x -> [[x] + ku[patterns[x][2]], [ku, es]] }
    }
    out = seeds.mix(picks.combine(ups, by: 0).map { _q, k, u -> [k, u] }).groupTuple().map { k, us ->
        [k, ordered(readOnce(us))]
    }
    emit:
    out
}

// readOnce is the items of the upstream instances an instance's group us
// holds, [key, items] each or a null seed, each paired with its instance's
// key. Two patterns can give it one instance, which a map keyed by the
// instance's key keeps once, the first, in time linear in the group, where
// List.unique compares each with every one it kept: a group one pattern
// gives every upstream instance and another its own holds N + 1.
def readOnce(List us) {
    def first = [:]
    us.each { u ->
        if (u != null) {
            first.putIfAbsent(u[0], u[1])
        }
    }
    return first.collectMany { ku, es -> es.collect { e -> [ku, e] } }
}

// within is whether instance key k meets a pattern's limits.
def within(List k, List limits) {
    return limits.every { g -> k[g[0]] in g[1] }
}

// needed is, of each pattern whose limits instance key k meets, the key it
// joins k to the upstream's instances by: the pattern's index, then k's
// ordinals at the pattern's positions mine.
def needed(List k, List patterns) {
    return (0..<patterns.size()).findAll { x -> within(k, patterns[x][0]) }.collect { x -> [x] + k[patterns[x][1]] }
}

// planned is the meta of a node's tasks: the one every task shares, with
// the run's call, then the node's identity and resources and its digest.
// Its PLAN record d gives the cpus and memory its first task is scheduled
// with and the overrides file of its own its jobs resolve theirs under,
// both under the run's overrides.
def planned(Map shared, Map meta, List d) {
    return shared + [node: meta.node, cpus: d[3] as int, mem_gb: d[4] as double, vmem_gb: d[8] as double, overrides: d[5] == '-' ? '' : d[5], special: meta.special, digest: d[0]]
}

// inputOf is instance v as a stage process takes it, with the meta GATE
// planned for it, the value records of its elements and of the outs it
// read (readItems, of the outputs fields gives each read since it was last
// keyed) apart from the dirs it stages and the files those name by
// reference, the entry files it stages and their indices, and the call
// file it stages, if any.
def inputOf(List v, List fields, List ids, List entries) {
    def items = v[3] + readItems(v, fields)
    return [v[4], v[1], v[2], recordsOf(items), bundlesOf(items), refsOf(items), ids, entries, callStaged(v[4])]
}

// INPUT is each enabled instance as a stage process takes it, staging no
// entry file.
workflow INPUT {
    take:
    inst
    fields

    main:
    out = inst.map { v -> inputOf(v, fields, [], []) }
    emit:
    out
}

// INPUT_ENTRY is INPUT staging the entry files PLAN lists for the
// instance's fork of the roots at the first positions of at it lists any
// for, and their indices, which mre stage maps back to the run's values.
workflow INPUT_ENTRY {
    take:
    inst
    entry
    at
    fields

    main:
    out = inst.combine(entry).map { ve ->
        def v = ve.dropRight(1)
        def ef = ve[-1]
        def ids = at.findResult([]) { ps -> ef.files[v[4].node + ' ' + (v[1][ps].join('.') ?: '-')] }
        inputOf(v, fields, ids, ids.collect { x -> ef.leaves[x] })
    }
    emit:
    out
}

// SOURCES is each instance a non-split stage's process takes, input, by
// its key, with its sources, which POSTED resolves the files its post
// names by reference against.
workflow SOURCES {
    take:
    input

    main:
    out = input.map { v -> [v[1], sources(v[4], v[5], [], [])] }
    emit:
    out
}

// JOIN_SOURCES is SOURCES of a split's join, input, whose sources hold the
// split's chunks and their outs too.
workflow JOIN_SOURCES {
    take:
    input

    main:
    out = input.map { v -> [v[1], sources(v[4], v[5], v[8], v[10])] }
    emit:
    out
}

// chunked is each chunk a split wrote, cs, with the ordinal dirs its task
// stages by reference: the instance's, rs, and those of the files its def
// names by reference (mre stage -out-refs, the split's records in table),
// where the split task's sources, us and rs, or another of its chunks, for a
// file several defs name, hold them, but those in the instance's items, us,
// which the chunk's task stages too.
def chunked(List us, List rs, List cs, Path table) {
    return referred(cs, table.text, sources(us, rs, [], []) + written(cs, '')).collect { e -> [bundlesOf([e])[0], unstaged(rs + refsOf([e]), us)] }
}

// joinRefs are the ordinal dirs a split's join stages by reference: the
// instance's, rs, those each chunk of chunked stages, and those of the
// files each chunk's outs of os, [outs dir, its records], name by reference
// (mre stage -out-refs), where that chunk's task's sources hold them, but
// those in the items, chunks and chunk outs the join stages.
def joinRefs(List us, List rs, List chunked, List os) {
    def by = chunked.collectEntries { c, crs -> [(c.name): [c, crs]] }
    def outs = os.collectMany { o, recs ->
        def c = by[o.name]
        refsOf(referred([o], recs, sources(us, c[1], [], []) + [('chunk/' + o.name): c[0]]))
    }
    return unstaged(rs + chunked.collectMany { e -> e[1] } + outs, us + chunked.collect { e -> e[0] } + os.collect { o -> o[0] })
}

// SPLITS joins what each instance's split returned, split, to what its
// split task staged, input, both by the instance's key at position 1:
// [key, meta, chunk defs, join def, resources table, chunk refs, then the
// input past its key], which its chunks and its join each read, so the
// join is made once for both.
workflow SPLITS {
    take:
    split
    input

    main:
    out = split.join(input, by: 1)
    emit:
    out
}

// CHUNKS is a main per chunk a split returned, each scheduled with the
// resources its job gets, from the split's resources table, and staging
// the split's inputs and the files its def names by reference.
workflow CHUNKS {
    take:
    splits

    main:
    out = splits.flatMap { k, m, cs, _j, res, t, _d, fs, vs, us, rs, ids, ef, _cf ->
        def r = resources(res)
        chunked(us, rs, cs, t).collect { c, crs -> [m + r[c.name] + [chunks: cs.size()], k, fs, vs, us, crs, ids, ef, c.name, c, callStaged(m)] }
    }
    emit:
    out
}

// chunkOuts is the chunk outs os of the split gk keys, by chunk name, not
// by completion. groupTuple emits a split's chunk outs once they number its
// chunks, and, when every chunk is done, any group that does not; such a
// group fails the run here, where the join would otherwise run short or
// never. Chunk outs that number a multiple of the chunks come as full
// groups, which JOIN's join fails as duplicates. groupBy checks the count
// itself, but in time quadratic in it.
def chunkOuts(gk, List os) {
    if (os.size() != gk.getGroupSize()) {
        error("split ${gk.getGroupTarget()} has ${gk.getGroupSize()} chunks, but its chunk outs came in a group of ${os.size()}")
    }
    return os.sort(false) { a, b -> a[0].name <=> b[0].name }
}

// JOIN is a split's join over every chunk's outs once all are in, scheduled
// with the resources the split gave it, and staging the split's inputs and
// the files its chunks' defs and outs name by reference.
workflow JOIN {
    take:
    splits
    chunk

    main:
    outs = chunk.map { m, k, o, recs -> [groupKey(k, m.chunks), [o, recs]] }.groupTuple(remainder: true).map { gk, os -> [gk.getGroupTarget(), chunkOuts(gk, os)] }
    none = splits.filter { v -> v[2].isEmpty() }.map { v -> [v[0], []] }
    out = splits.join(outs.mix(none), failOnDuplicate: true).map { k, m, cs, j, res, t, _d, fs, vs, us, rs, ids, ef, _cf, os ->
        [m + resources(res).join, k, fs, vs, us, joinRefs(us, rs, chunked(us, rs, cs, t), os), ids, ef, cs, j, os.collect { o -> o[0] }, callStaged(m)]
    }
    emit:
    out
}

// DONE signals once every instance of a node is done: its tasks have all
// completed, and a disabled instance runs none.
workflow DONE {
    take:
    outs

    main:
    out = outs.toList().map { _xs -> true }
    emit:
    out
}

// POSTED is a node's outs, or its forks, each instance's dirs and value
// records as one list of items, a disabled instance standing in with none:
// the dirs, value records and refs at positions at to at + 2 of what its
// task posted. A dir names a file by reference where its producer wrote
// it, which POSTED finds among the sources of the instance's posting task
// (SOURCES), by its key, or among what the task wrote itself: its outs, or
// other forks of its own.
workflow POSTED {
    take:
    posted
    skip
    sources
    at

    main:
    all = posted.join(sources).map { v -> [v[0], referred(v[at], v[at + 2], v[-1] + written(v[1], '') + written(v[at], 'forks/')) + v[at + 1].tokenize(' ')] }.mix(skip.map { v -> [v[1], []] })
    emit:
    all
}
