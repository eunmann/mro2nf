package cgnf

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestEmitTargetsAsProfiles: one project runs on every target, chosen at
// launch with -profile (#309): every profile finds mre on PATH, the host's
// for the local and grid profiles and the image's for the container
// profiles, which name no tool path of their own, and every task of a
// container profile, PLAN and OUTS included, runs in the one image
// params.mro2nf_image names; a container profile without it fails at once.
// A stage task finds the code at the paths the project was transpiled from,
// PLAN and OUTS the project's copy of the .mro files.
func TestEmitTargetsAsProfiles(t *testing.T) {
	tree := readTree(t, emitFixture(t, "diamond_min"))
	cfg, ctr := tree["nextflow.config"], tree["conf/container.config"]

	checkContains(t, tree, "conf/base.config",
		"params.mro2nf_mre = 'mre'\n",
		"params.mro2nf_image = null\nparams.mro2nf_require_image = false\n",
	)
	checkContains(t, tree, "nextflow.config",
		"    docker {\n        process.executor = 'local'\n",
		"        docker.enabled = true\n        process.containerOptions = ",
		"'\n        includeConfig 'conf/container.config'\n",
		"    awsbatch {\n        process.executor = 'awsbatch'\n        includeConfig 'conf/container.config'\n        params.mro2nf_host_inputs = false\n",
		"    healthomics {\n        includeConfig 'conf/healthomics.config'\n",
	)

	if top, _, _ := strings.Cut(cfg, "profiles {"); !strings.Contains(top, "\nincludeConfig 'conf/base.config'\n") || strings.Contains("\n"+cfg, "\nparams.") {
		t.Errorf("nextflow.config does not include conf/base.config before its profiles, or sets a param outside them, which would override theirs:\n%s", cfg)
	}

	checkContains(t, tree, "conf/container.config",
		"params.mro2nf_confine = true\n",
		"params.mro2nf_require_image = true\n",
		"process.container = params.mro2nf_image ?: { params.mro2nf_image }\n",
	)

	if strings.Contains(ctr, "withName") {
		t.Errorf("conf/container.config gives a task an image of its own:\n%s", ctr)
	}

	for _, tool := range []string{"params.mro2nf_mre", "params.mro2nf_mrjob", "params.mro2nf_adapters"} {
		if strings.Contains(ctr, tool) {
			t.Errorf("conf/container.config names %s, where the image's PATH holds mre:\n%s", tool, ctr)
		}
	}

	checkContains(t, tree, "conf/healthomics.config", "includeConfig 'container.config'\n", "params.mro2nf_host_inputs = false\n", "outputDir = '/mnt/workflow/pubdir'\n")

	main := tree["main.nf"]
	if !strings.Contains(main, "if (params.mro2nf_require_image && !params.mro2nf_image) {") || strings.Index(main, "!params.mro2nf_image") > strings.Index(main, "PLAN(") {
		t.Errorf("main.nf does not refuse a container profile without an image before PLAN:\n%s", main)
	}

	for _, want := range []string{"stage -phase ${phase} ${graph(meta, '')}", "outs ${graph(meta, 'mro')}"} {
		if !strings.Contains(stageModule, want) {
			t.Errorf("stage.nf lacks %q", want)
		}
	}
}

// checkContains fails t for each of wants the tree's file name lacks.
func checkContains(t *testing.T, tree map[string]string, name string, wants ...string) {
	t.Helper()

	for _, want := range wants {
		if !strings.Contains(tree[name], want) {
			t.Errorf("%s lacks %q:\n%s", name, want, tree[name])
		}
	}
}

// TestEmitHealthOmicsRoundsMemoryUp: HealthOmics gives a task whole GiB,
// rounding down and refusing 0, so a stage asks for mrp's request rounded up,
// as mrp's cluster job managers write it (TestGridRoundsMemoryAsMrp), and no
// profile's config sets another.
func TestEmitHealthOmicsRoundsMemoryUp(t *testing.T) {
	tree := readTree(t, emitFixture(t, "diamond_min"))

	if want := `return "${Math.ceil(gb) as long} GB"`; !strings.Contains(stageModule, want) {
		t.Errorf("stage.nf's memory request lacks %q", want)
	}

	for _, f := range []string{"nextflow.config", "conf/base.config", "conf/container.config", "conf/healthomics.config"} {
		if strings.Contains(tree[f], "meta.mem_gb") {
			t.Errorf("%s sizes a stage's memory over stage.nf's:\n%s", f, tree[f])
		}
	}
}

// TestEmitMountsS3InputsOnAWSBatch: only the awsbatch profile mounts the
// input buckets, by default at the /mnt/s3 the example stack's instances
// mount them under, into every container, read-only, at the root the param
// names, and names that root to PLAN and every stage task, which take it
// only when the param is set, PLAN then uncached; elsewhere it is null and
// s3:// inputs are staged.
func TestEmitMountsS3InputsOnAWSBatch(t *testing.T) {
	tree := readTree(t, emitFixture(t, "entry_file"))
	cfg, base := tree["nextflow.config"], tree["conf/base.config"]

	checkContains(t, tree, "conf/base.config", "params.mro2nf_s3_mount = null\n")

	if strings.Count(base, "mro2nf_s3_mount = ") != 1 || strings.Contains(base, "aws.batch.volumes") {
		t.Errorf("conf/base.config mounts S3:\n%s", base)
	}

	start := strings.Index(cfg, "    awsbatch {\n")
	end := start + strings.Index(cfg[start:], "\n    }\n")

	if start < 0 || end < start {
		t.Fatalf("nextflow.config has no awsbatch profile:\n%s", cfg)
	}

	for _, want := range []string{"        params.mro2nf_s3_mount = '/mnt/s3'\n", "        aws.batch.volumes = \"${params.mro2nf_s3_mount}:${params.mro2nf_s3_mount}:ro\" + (params.mro2nf_input_roots ?: '').tokenize(':').collect { d -> \",${d}:${d}:ro\" }.join('')\n"} {
		if !strings.Contains(cfg[start:end], want) {
			t.Errorf("the awsbatch profile lacks %q:\n%s", want, cfg[start:end])
		}
	}

	if strings.Count(cfg, "aws.batch.volumes") != 1 || strings.Count(cfg, "mro2nf_s3_mount = ") != 1 {
		t.Errorf("a profile other than awsbatch mounts S3:\n%s", cfg)
	}

	for _, f := range []string{"conf/container.config", "conf/healthomics.config"} {
		if strings.Contains(tree[f], "mro2nf_s3_mount") || strings.Contains(tree[f], "aws.batch.volumes") {
			t.Errorf("%s mounts S3:\n%s", f, tree[f])
		}
	}

	if want := "if (run.s3_mount) {\n        cmd += \" -s3-mount ${shq(run.s3_mount)}\""; !strings.Contains(stageModule, want) {
		t.Errorf("stage.nf lacks %q", want)
	}

	for _, want := range []string{"process PLAN {\n    cache !params.mro2nf_s3_mount\n", "${meta.run.s3_mount ? ' -s3-mount ' + shq(meta.run.s3_mount) : ''}", planRun, stageRun} {
		if !strings.Contains(tree["main.nf"], want) {
			t.Errorf("PLAN lacks %q:\n%s", want, tree["main.nf"])
		}
	}
}

// TestEmitTakesInputRoots: PLAN and every stage task take the launch's input
// roots, which their metas carry for -resume, and only where one is set; the
// run checks them before PLAN; and no profile sets any, so by default a
// container task that names a path outside itself fails.
func TestEmitTakesInputRoots(t *testing.T) {
	tree := readTree(t, emitFixture(t, "entry_file"))
	checkContains(t, tree, "conf/base.config", "params.mro2nf_input_roots = null\n")

	main := tree["main.nf"]
	for _, want := range []string{"${meta.run.input_roots ? ' -input-roots ' + shq(meta.run.input_roots) : ''}", "\n    checkMounts(params.mro2nf_s3_mount, params.mro2nf_input_roots, workflow.workDir)\n"} {
		if !strings.Contains(main, want) {
			t.Errorf("main.nf lacks %q:\n%s", want, main)
		}
	}

	for _, run := range []string{planRun, stageRun} {
		if !strings.Contains(run, "input_roots: params.mro2nf_input_roots,") || !strings.Contains(main, run) {
			t.Errorf("a task's meta does not carry the input roots: %s", run)
		}
	}

	if want := "if (run.input_roots) {\n        cmd += \" -input-roots ${shq(run.input_roots)}\""; !strings.Contains(stageModule, want) {
		t.Errorf("stage.nf lacks %q", want)
	}

	for _, f := range []string{"nextflow.config", "conf/container.config", "conf/healthomics.config"} {
		if strings.Contains(tree[f], "mro2nf_input_roots =") {
			t.Errorf("%s sets input roots:\n%s", f, tree[f])
		}
	}
}

// TestEmitHostInputsInPlaceOffContainers (#543): the local and grid
// profiles read a head-node entry input in place, and the container
// profiles, which all include conf/container.config, stage it; PLAN and
// every stage task take the one param, and PLAN the run's work dir, which no
// input read in place may hold.
func TestEmitHostInputsInPlaceOffContainers(t *testing.T) {
	tree := readTree(t, emitFixture(t, "entry_file"))
	cfg, base, ctr := tree["nextflow.config"], tree["conf/base.config"], tree["conf/container.config"]

	if strings.Contains(cfg, "mro2nf_host_in_place") || strings.Count(base, "mro2nf_host_in_place") != 1 || !strings.Contains(base, "params.mro2nf_host_in_place = true\n") {
		t.Errorf("conf/base.config does not read head-node inputs in place, or a profile other than the container ones sets it:\n%s\n%s", base, cfg)
	}

	if !strings.Contains(ctr, "params.mro2nf_host_in_place = false\n") || strings.Contains(tree["conf/healthomics.config"], "mro2nf_host_in_place") {
		t.Errorf("conf/container.config does not stage head-node inputs, alone:\n%s", ctr)
	}

	for _, want := range []string{" -host-in-place=${meta.run.host_in_place} ", " -run-workdir ${shq(workdir)}", ", workflow.workDir.toUriString(), "} {
		if !strings.Contains(tree["main.nf"], want) {
			t.Errorf("PLAN lacks %q:\n%s", want, tree["main.nf"])
		}
	}

	for _, run := range []string{planRun, stageRun} {
		if !strings.Contains(run, "host_in_place: params.mro2nf_host_in_place,") {
			t.Errorf("%s does not carry params.mro2nf_host_in_place", run)
		}
	}

	if want := "if (run.host_in_place) {\n        cmd += ' -host-in-place'"; !strings.Contains(stageModule, want) {
		t.Errorf("stage.nf lacks %q", want)
	}
}

// TestEmitPassesThePipestanceUUID (#625): every stage task hands its jobs
// the run's pipestance uuid, which mrp sets as MRO_UUID for each job: the
// launch environment's MRO_FORCE_UUID, as mrp honours it, or else the
// run's Nextflow session id, which a -resume keeps, as mrp's restart keeps
// the pipestance's uuid, and which already keys every task.
func TestEmitPassesThePipestanceUUID(t *testing.T) {
	if want := "uuid: env('MRO_FORCE_UUID') ?: workflow.sessionId.toString()"; !strings.Contains(stageRun, want) {
		t.Errorf("stageRun lacks %q: %s", want, stageRun)
	}

	if want := " -uuid ${shq(run.uuid)}"; !strings.Contains(stageModule, want) {
		t.Errorf("stage.nf lacks %q", want)
	}
}

// TestEmitPlanChecksTheBuild (#626): PLAN hands mre plan the mro2nf build
// that transpiled the project, which its meta records, so a run whose mre
// is another build fails before any stage runs.
func TestEmitPlanChecksTheBuild(t *testing.T) {
	main := readTree(t, emitFixture(t, "split_test"))["main.nf"]

	for _, want := range []string{"${shq(meta.run.mre)} plan -build ${shq(meta.build)} ", "build: 'v1.2.3'"} {
		if !strings.Contains(main, want) {
			t.Errorf("main.nf lacks %q:\n%s", want, main)
		}
	}
}

// TestEmitPassesTheRunWorkDir (#625): the pipeline's code is a read-only
// root every task reads at one path, and an include path may hold the run's
// work dir, so every stage task names it, and mre keeps the tasks' files
// out of the roots.
func TestEmitPassesTheRunWorkDir(t *testing.T) {
	if want := "workdir: workflow.workDir.toUriString()]"; !strings.Contains(stageRun, want) {
		t.Errorf("stageRun lacks %q: %s", want, stageRun)
	}

	if want := " -run-workdir ${shq(run.workdir)} "; !strings.Contains(stageModule, want) {
		t.Errorf("stage.nf lacks %q", want)
	}
}

// TestEmitPassesThePipelinesVersion (#625): PLAN finds the pipelines'
// version once, on the include path the stage tasks find the code on, and
// every stage task records it in its jobs' _jobinfo, so a commit during a
// run or across a -resume gives no two tasks different versions.
func TestEmitPassesThePipelinesVersion(t *testing.T) {
	main := readTree(t, emitFixture(t, "split_test"))["main.nf"]

	for _, want := range []string{
		" -code-mropath ${shq(meta.mropath)} ",
		" -pipelines pipelines",
		"eval('cat pipelines', emit: pipelines)",
		".combine(PLAN.out.pipelines).map { c, v -> [entry: ",
		", call: c, pipelines: v, run: [",
		"] }.first()\n",
	} {
		if !strings.Contains(main, want) {
			t.Errorf("main.nf lacks %q:\n%s", want, main)
		}
	}

	if want := " -pipelines-version ${shq(meta.pipelines)}"; !strings.Contains(stageModule, want) {
		t.Errorf("stage.nf lacks %q", want)
	}
}

// TestProcessesReadNoPathGlobal: on Nextflow's v2 parser, the 26.04 floor's
// default, a task's -resume key holds no global its process reads, so a
// changed value, such as another run's work dir, would silently reuse a
// stale task. Each process takes such a path as an input value. The v1
// parser, an opt-in the project does not support, keys every global and a
// Path global on its modification time, which each run changes for the
// work dir, so a process reading one would never resume.
func TestProcessesReadNoPathGlobal(t *testing.T) {
	tree := readTree(t, emitFixture(t, "entry_file"))

	for file, src := range map[string]string{"main.nf": tree["main.nf"], "stage.nf": stageModule} {
		procs := blocks(src, "process ")
		if len(procs) == 0 {
			t.Errorf("%s declares no process", file)
		}

		for _, body := range procs {
			for _, global := range []string{"workflow.", "projectDir", "launchDir", "moduleDir", "baseDir"} {
				if strings.Contains(body, global) {
					t.Errorf("%s: process %s reads %s", file, strings.Fields(body)[0], global)
				}
			}
		}
	}
}

var (
	// paramRead is a read of a launch param: params. after no identifier
	// character and no quote, which opens a message naming a param.
	paramRead = regexp.MustCompile(`(^|[^'\w])params\.`)
	runRead   = regexp.MustCompile(`\brun\.(\w+)`)
	runKey    = regexp.MustCompile(`(\w+): `)
)

// TestScriptsReadParamsFromMeta (#576): a task's -resume key holds its
// inputs, but Nextflow 26.04 keys it on no param read by a function its
// script calls, and 26.04.0-26.04.1 on none its script reads
// (nextflow-io/nextflow#7156), so a changed param would silently reuse a
// stale task. So no process script reads params.,
// nor any function of the stage module, which the scripts call: each reads
// the run entry of its meta, which main.nf builds from the params, PLAN's
// from planRun and every other task's from stageRun, and which carries
// every key they read. A process's script is its block from its script:,
// shell: or exec: label on, a process's last section; the directives and
// inputs above it are not script.
func TestScriptsReadParamsFromMeta(t *testing.T) {
	main := readTree(t, emitFixture(t, "entry_file"))["main.nf"]

	for _, c := range []struct{ file, src, run string }{
		{"main.nf", main, planRun},
		{"stage.nf", stageModule, stageRun},
	} {
		if !strings.Contains(main, c.run) {
			t.Errorf("main.nf passes no %s", c.run)
		}

		carried := map[string]bool{}
		for _, m := range runKey.FindAllStringSubmatch(c.run, -1) {
			carried[m[1]] = true
		}

		code := scripts(t, c.file, c.src)
		for _, fn := range blocks(c.src, "def ") {
			code[strings.Fields(fn)[0]] = fn
		}

		for name, body := range code {
			if paramRead.MatchString(body) {
				t.Errorf("%s: %s reads a param, not its meta's run entry:\n%s", c.file, name, body)
			}

			for _, m := range runRead.FindAllStringSubmatch(body, -1) {
				if !carried[m[1]] {
					t.Errorf("%s: %s reads run.%s, which %s does not carry", c.file, name, m[1], c.run)
				}
			}
		}
	}
}

// blocks is the body of each top-level block of src that opens with
// keyword, from its name to its closing brace.
func blocks(src, keyword string) []string {
	parts := strings.Split(src, "\n"+keyword)[1:]
	out := make([]string, 0, len(parts))

	for _, block := range parts {
		body, _, _ := strings.Cut(block, "\n}\n")
		out = append(out, body)
	}

	return out
}

// scripts maps each process of src to its script.
func scripts(t *testing.T, file, src string) map[string]string {
	t.Helper()

	out := map[string]string{}

	for _, body := range blocks(src, "process ") {
		name := strings.Fields(body)[0]

		for _, label := range []string{"\n    script:\n", "\n    shell:\n", "\n    exec:\n"} {
			if _, script, ok := strings.Cut(body, label); ok {
				out[name] = script
			}
		}

		if out[name] == "" {
			t.Errorf("%s: process %s has no script", file, name)
		}
	}

	if len(out) == 0 {
		t.Errorf("%s declares no process", file)
	}

	return out
}

// TestAWSBatchProfilePollsEveryTwoSeconds: the awsbatch profile checks job
// status every 2 s rather than Nextflow's 10 s Batch default (#537), scoped
// to the awsbatch executor so a local executor keeps its 100 ms.
func TestAWSBatchProfilePollsEveryTwoSeconds(t *testing.T) {
	tree := readTree(t, emitFixture(t, "diamond_min"))
	cfg := tree["nextflow.config"]

	const poll = "        executor.$awsbatch.pollInterval = '2 sec'\n"

	awsbatch := cfg[strings.Index(cfg, "    awsbatch {"):strings.Index(cfg, "    healthomics {")]
	if !strings.Contains(awsbatch, poll) {
		t.Errorf("the awsbatch profile lacks %q:\n%s", poll, awsbatch)
	}

	if strings.Count(cfg, "pollInterval =") != 1 {
		t.Errorf("nextflow.config sets a poll interval outside the awsbatch profile:\n%s", cfg)
	}

	for _, name := range []string{"conf/container.config", "conf/healthomics.config"} {
		if strings.Contains(tree[name], "pollInterval =") {
			t.Errorf("%s sets a poll interval:\n%s", name, tree[name])
		}
	}
}

// TestEmitHealthOmicsTemplate: the HealthOmics parameter template declares
// every entry input and the run's mrp --overrides file, optional, and none
// of the project's other params, which a run then cannot set: the image
// the package pins (#334), and the file values it stages. Its bytes are
// those a registered workflow was created with. The package's own config
// is conf/base.config, the pinned image and the healthomics profile's
// config, without the project's profiles (#571).
func TestEmitHealthOmicsTemplate(t *testing.T) {
	tree := readTree(t, emitFixture(t, "entry_file"))

	const want = `{
  "mro2nf_overrides": {
    "description": "an s3:// URI of mrp's --overrides file, over each stage's resources and profiles",
    "optional": true
  },
  "reads": {
    "description": "pipeline input \"reads\"; the transpiled value when unset; a file value is an s3:// URI, or an s3:// prefix for a directory",
    "optional": true
  },
  "scale": {
    "description": "pipeline input \"scale\"; the transpiled value when unset; a file value is an s3:// URI, or an s3:// prefix for a directory",
    "optional": true
  }
}
`

	if d := cmp.Diff(want, tree["parameter-template.json"]); d != "" {
		t.Errorf("parameter template (-want +got):\n%s", d)
	}

	if strings.Contains(tree["package.sh"], "nextflow_schema.json") {
		t.Error("package.sh packages nextflow_schema.json, from which HealthOmics would detect params the template does not name")
	}

	pkg := tree["package.sh"]

	for _, want := range []string{
		"includeConfig 'conf/base.config'\n",
		`params.mro2nf_image = '$1'`,
		"includeConfig 'conf/healthomics.config'",
		"@sha256:[0-9a-f]{64}$",
		"cp -R main.nf stage.nf conf _assets parameter-template.json \"$pkg\"/\n",
		"cat > \"$pkg/nextflow.config\" <<EOF\n",
		"if [ -d subworkflows ]; then\n    cp -R subworkflows",
	} {
		if !strings.Contains(pkg, want) {
			t.Errorf("package.sh lacks %q:\n%s", want, pkg)
		}
	}

	if strings.Index(pkg, "includeConfig 'conf/base.config'") > strings.Index(pkg, "params.mro2nf_image = '$1'") ||
		strings.Index(pkg, "params.mro2nf_image = '$1'") > strings.Index(pkg, "includeConfig 'conf/healthomics.config'") {
		t.Error("package.sh pins the image before the base config or after the profile that reads it")
	}
}

// TestHealthOmicsDescriptions: a parameter's description ends with the
// .mro's help text, on one line, and no description is longer than the 256
// characters HealthOmics takes.
func TestHealthOmicsDescriptions(t *testing.T) {
	describe := func(help string) string {
		src := strings.Replace(typedEntrySrc, "how many reads to keep", help, 1)

		var tmpl map[string]templateParam
		if err := json.Unmarshal([]byte(emitSource(t, src)["parameter-template.json"]), &tmpl); err != nil {
			t.Fatal(err)
		}

		return tmpl["n"].Description
	}

	if got := describe("how many\treads to keep"); !strings.HasSuffix(got, "; how many reads to keep") {
		t.Errorf("description %q does not end with the help text", got)
	}

	got := []rune(describe(strings.Repeat("é", 300)))
	if len(got) != 256 || string(got[254:]) != "é…" {
		t.Errorf("a long help text gives a description of %d characters: %s", len(got), string(got))
	}
}

// TestDockerProfileRunsAsInvokingUser: the docker profile runs each
// container as the invoking user with a writable HOME so work/ is not
// root-owned (#519), through process.containerOptions so a
// docker.runOptions of any config adds to it, which no profile sets, as it
// would replace one in ~/.nextflow/config. Every process mounts the input
// roots besides whatever container options it has. Only the docker profile
// maps the user, as AWS Batch runs the container on its own instance.
func TestDockerProfileRunsAsInvokingUser(t *testing.T) {
	tree := readTree(t, emitFixture(t, "diamond_min"))
	cfg := tree["nextflow.config"]

	const opts = "process.containerOptions = '-u $(id -u):$(id -g) -e HOME=/tmp'\n"

	docker := cfg[strings.Index(cfg, "    docker {"):strings.Index(cfg, "    awsbatch {")]
	if !strings.Contains(docker, opts) {
		t.Errorf("the docker profile lacks %q:\n%s", opts, docker)
	}

	if strings.Count(cfg, "process.containerOptions =") != 1 || strings.Contains(cfg, "docker.runOptions =") {
		t.Errorf("nextflow.config sets container options outside the docker profile, or replaces the user's docker.runOptions:\n%s", cfg)
	}

	const directive = "\n    containerOptions { containerFlags(task, meta) }\n"
	for _, src := range []string{tree["main.nf"], tree["stage.nf"]} {
		for _, p := range strings.Split(src, "\nprocess ")[1:] {
			if head, _, _ := strings.Cut(p, "    input:"); !strings.Contains(head, directive) {
				t.Errorf("a process does not mount the input roots:\n%s", head)
			}
		}
	}

	for _, name := range []string{"conf/container.config", "conf/healthomics.config"} {
		if strings.Contains(tree[name], "Options") {
			t.Errorf("%s sets container options, which AWS Batch and HealthOmics do not take from a user mapping:\n%s", name, tree[name])
		}
	}
}

// TestLocalProfilesGrantFromThePool: the profiles that run every task on
// one host, standard and docker, grant each job from the pool their
// process.resourceLimits clamp a task to and the running tasks share, mrp's
// --localcores and --localmem, or the host's cpus and 90% of its memory as
// mrp's local job manager defaults to; every other profile grants it as mrp's
// cluster job managers do (#545). PLAN and every stage task hand mre the pool
// of their own task.
func TestLocalProfilesGrantFromThePool(t *testing.T) {
	tree := readTree(t, emitFixture(t, "diamond_min"))
	cfg, base := tree["nextflow.config"], tree["conf/base.config"]

	const (
		cores  = "(params.mro2nf_localcores ?: nextflow.util.SysHelper.getAvailCpus()) as int"
		memory = `params.mro2nf_localmem ? "${params.mro2nf_localmem} GB" : nextflow.util.SysHelper.getAvailMemory() * 0.9`
		limits = "        process.resourceLimits = [ cpus: " + cores + ", memory: " + memory + " ]\n" +
			"        executor.cpus = " + cores + "\n" +
			"        executor.memory = " + memory + "\n" +
			"        params.mro2nf_local_jobs = true\n"
		off = "params.mro2nf_local_jobs = false\n"
	)

	_, profiles, _ := strings.Cut(cfg, "profiles {")
	for _, name := range []string{"standard", "docker"} {
		_, body, _ := strings.Cut(profiles, "    "+name+" {")
		body, _, _ = strings.Cut(body, "\n    }\n")
		body += "\n"

		if !strings.Contains(body, limits) {
			t.Errorf("the %s profile lacks %q:\n%s", name, limits, body)
		}
	}

	if strings.Count(cfg, "params.mro2nf_local_jobs = true") != 2 || !strings.Contains(base, off) {
		t.Errorf("nextflow.config grants from a local pool outside the standard and docker profiles:\n%s\n%s", base, cfg)
	}

	for _, local := range []string{"resourceLimits =", "executor ="} {
		if strings.Contains(base, local) {
			t.Errorf("conf/base.config, which the HealthOmics package includes, sets %q:\n%s", local, base)
		}
	}

	for _, name := range []string{"conf/container.config", "conf/healthomics.config"} {
		if strings.Contains(tree[name], "mro2nf_local_jobs") {
			t.Errorf("%s sets the local pool:\n%s", name, tree[name])
		}
	}

	if !strings.Contains(tree["main.nf"], "${pool(task, meta.run.local_jobs)} -call call ") {
		t.Errorf("PLAN does not hand mre its task's pool:\n%s", tree["main.nf"])
	}

	if !strings.Contains(stageModule, "-work .${pool(task, run.local_jobs)}\"") {
		t.Errorf("mreStage does not hand mre its task's pool:\n%s", stageModule)
	}
}
