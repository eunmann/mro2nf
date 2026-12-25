package cgnf

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/syntax"
)

// launchParam is one param a run is launched with: main.nf's params block
// declares it, conf/base.config sets the value of each of the project's own,
// nextflow_schema.json describes it, and parameter-template.json lists it
// where a HealthOmics run may set it.
type launchParam struct {
	id     string
	schema *types.Schema
	// nfType is the Nextflow type the params block declares it with, which
	// Nextflow converts a launch value to or refuses it at launch; empty for
	// none, a value mre plan types.
	nfType string
	// value is the param's value when the launch leaves it unset, nil for
	// none: conf/base.config sets a project param's, a string, a bool or a
	// map of strings; the params block gives an entry input's, the call's
	// value as types.DecodeJSON decodes it, as its default.
	value any
	// defaultFunc names the function main.nf declares to return an entry
	// input's value, which the params block declares as its default and
	// PLAN's values compare the launch's value to; empty for a project
	// param or an input with no value.
	defaultFunc string
	// nullable marks a param a launch may set to null: an entry input, whose
	// null is the null literal mrp's invocation takes.
	nullable bool
	// def is the JSON value a run takes when the param is unset, nil for none.
	def json.RawMessage
	// group is the id of the param's schema group (schemaGroups), empty for
	// the schema's root.
	group string
	desc  string
	// hidden marks a param a profile sets, not the user, which the schema
	// gives no default: a launch form writing the default into a params file
	// would override the profile's value.
	hidden bool
	// configured marks a param a -c config sets, for which the schema gives no
	// default either: a params file holding it would override the config's.
	configured bool
	// omics is the param's description in the HealthOmics template, empty
	// where a HealthOmics run cannot set it.
	omics string
}

// paramGroup is a group of nextflow_schema.json. The schema's root holds
// the entry inputs and every other param whose value is an array or an
// object: nf-schema's meta-schema admits only a string, a boolean, an
// integer or a number in a group.
type paramGroup struct {
	id, title, desc string
}

const mro2nfGroup = "mro2nf_options"

// null is the null literal of Groovy and of JSON.
const null = "null"

func schemaGroups() []paramGroup {
	return []paramGroup{
		{
			id: mro2nfGroup, title: "mro2nf options",
			desc: "The generated project's runtime: the tools every task runs, how it reads entry files and how jobs are granted resources. A profile sets those marked hidden.",
		},
	}
}

// paramBlock is a run of the project's own params conf/base.config sets
// below one comment.
type paramBlock struct {
	comment string
	params  []launchParam
}

// The Nextflow types the params block declares.
const (
	nfString  = "String"
	nfBoolean = "Boolean"
	nfInteger = "Integer"
	nfMap     = "Map"
)

func stringParam(id string, value any, format, desc string) launchParam {
	return launchParam{id: id, value: value, nfType: nfString, schema: &types.Schema{Type: types.JSONString, Format: format}, group: mro2nfGroup, desc: desc}
}

func boolParam(id string, value bool, desc string) launchParam {
	return launchParam{id: id, value: value, nfType: nfBoolean, schema: &types.Schema{Type: types.JSONBoolean}, group: mro2nfGroup, desc: desc}
}

// intParam is a param of an integer, unset by default.
func intParam(id, desc string) launchParam {
	return launchParam{id: id, nfType: nfInteger, schema: &types.Schema{Type: types.JSONInteger}, group: mro2nfGroup, desc: desc}
}

// projectParams are the params the generated project defines itself, in
// the blocks conf/base.config sets them in; psid is the call's name, the
// pipestance id a run takes by default.
func projectParams(psid string) []paramBlock {
	return slices.Concat(runParams(), toolParams(psid), inputParams())
}

func runParams() []paramBlock {
	return []paramBlock{
		{
			comment: `// Martian 'special' scheduler-resource map (the MRO_JOBRESOURCES analog):
// a stage's special key to the clusterOptions of a grid executor.`,
			params: []launchParam{{
				id: "job_resources", value: map[string]string{}, nfType: nfMap, configured: true,
				schema: &types.Schema{Type: types.JSONObject, AdditionalProperties: &types.Schema{Type: types.JSONString}},
				desc:   "a stage's special value to the clusterOptions of its tasks on a grid executor, as mrp's MRO_JOBRESOURCES",
			}},
		},
	}
}

func toolParams(psid string) []paramBlock {
	return []paramBlock{
		{
			comment: `// The mre every task runs, a PATH command by default: the host's on the
// local and grid profiles, the image's on the container profiles. mre runs
// py and comp stages under the mrjob beside it and py stages with the
// Martian adapters it embeds; set these to run another Martian runtime's,
// such as a pipeline bundle's own.`,
			params: []launchParam{
				stringParam("mro2nf_mre", "mre", "", "the mre the tasks run"),
				stringParam("mro2nf_mrjob", nil, "file-path", "the mrjob that runs py and comp stages; unset, the one beside mre"),
				stringParam("mro2nf_adapters", nil, "directory-path", "Martian's adapters directory, holding python/martian_shell.py; unset, the adapters mre embeds"),
			},
		},
		{
			comment: "// mrp's --monitor: mrjob enforces each job's memory and thread limits.",
			params:  []launchParam{boolParam("mro2nf_monitor", false, "mrp's --monitor: mrjob kills a job that exceeds its memory request")},
		},
		{
			comment: `// mrp's --profile: the profile mode of each job no overrides key sets one
// for, unset disable; PLAN refuses a mode no profile names.`,
			params: []launchParam{stringParam("mro2nf_profile", nil, "", "mrp's --profile: cpu, line, mem, perf, pyflame or pyspy profiles each job an overrides key does not; unset, disable")},
		},
		{
			comment: `// Fail a stage task whose output resolves outside its work dir instead of
// passing on a host file's path, or copying one the stage wrote, for a run
// under an isolating executor such as docker.`,
			params: []launchParam{profileSet(boolParam("mro2nf_confine", false, "fail a stage task whose output resolves outside its work directory, instead of passing on the path of a host file or copying one the stage wrote"))},
		},
		{params: []launchParam{stringParam("mro2nf_psid", psid, "", "the pipestance ID mrp takes as its second argument; it names each job in _jobinfo")}},
	}
}

func inputParams() []paramBlock {
	return []paramBlock{
		{
			comment: `// The entry file values a run reads: a head-node path where the profile
// sees the head node's files, an s3:// URI always, and a URI of any other
// scheme only when whoever supplies the run's params is trusted to fetch it.`,
			params: []launchParam{
				profileSet(boolParam("mro2nf_host_inputs", true, "accept a head-node path as a file input")),
				boolParam("mro2nf_allow_remote_inputs", false, "accept file inputs with URI schemes other than s3://"),
			},
		},
		{
			comment: `// Every task reads a head-node path in place, the path mrp passes, on the
// profiles whose tasks run on the host's filesystem; a container profile's
// tasks see only what they stage, so there Nextflow stages it.`,
			params: []launchParam{profileSet(boolParam("mro2nf_host_in_place", true, "every task reads a head-node file input in place instead of staging it"))},
		},
		{
			comment: `// Each job's resources are granted as mrp's local job manager grants them,
// from the pool process.resourceLimits sets, on the profiles that run every
// task on one host; elsewhere as mrp's cluster job managers grant them.
// mro2nf_localcores and mro2nf_localmem are mrp's --localcores and
// --localmem, which those profiles read: a -c config is read after them, so
// set them on the command line or in a -params-file.`,
			params: []launchParam{
				profileSet(boolParam("mro2nf_local_jobs", false, "grant each job's resources as mrp's local job manager does")),
				intParam("mro2nf_localcores", "mrp's --localcores: the cpus the tasks of the standard and docker profiles share; unset, the host's"),
				intParam("mro2nf_localmem", "mrp's --localmem: the GB of memory the tasks of the standard and docker profiles share; unset, 90% of the host's"),
			},
		},
		{
			comment: `// The root under which every task's host mounts the input buckets read-only,
// <root>/<bucket>, which the awsbatch profile sets: a stage receives an
// s3:// entry input as its path there, as mrp passes the path it was given,
// so a path one stage writes out names the same file in every task, and no
// task downloads it.`,
			params: []launchParam{profileSet(stringParam("mro2nf_s3_mount", nil, "directory-path", "the directory every task's host mounts input buckets under, read-only, one directory per bucket"))},
		},
		{
			comment: `// The read-only directories, separated by ':', every task sees at the same
// path: a file below one that an input or a stage output names is passed as
// its path, never staged or copied. The docker profile mounts each from the
// launch host, and awsbatch from each instance. Unset, a container task that
// returns a path outside itself fails.`,
			params: []launchParam{stringParam("mro2nf_input_roots", nil, "", "read-only directories, separated by ':', every task sees at the same path; files below them are passed by path, never staged or copied")},
		},
		{
			comment: `// The image every task of a container profile runs in, which those
// profiles require: one built FROM mro2nf's runtime image that holds the
// pipeline's code at the paths it was transpiled from, or the runtime image
// itself where a -c config mounts the code there.`,
			params: []launchParam{
				stringParam("mro2nf_image", nil, "", "the image every task runs in; required by the container profiles"),
				profileSet(boolParam("mro2nf_require_image", false, "fail the run unless mro2nf_image names an image")),
			},
		},
		{
			comment: `// mrp's --overrides file, over each stage's resources and profiles; PLAN
// reads it as mrp does.`,
			params: []launchParam{overridesParam()},
		},
	}
}

func overridesParam() launchParam {
	p := stringParam("mro2nf_overrides", nil, "file-path", "mrp's --overrides file, over each stage's resources and profiles")
	p.omics = "an s3:// URI of mrp's --overrides file, over each stage's resources and profiles"

	return p
}

func profileSet(p launchParam) launchParam {
	p.hidden = true

	return p
}

// entryInputs are the entry inputs as run params, each with the value of
// the .mro's call as its default in main.nf's params block and the schema.
func (p *project) entryInputs() ([]launchParam, error) {
	params, tbl, err := p.src.InParams(p.src.Invocation.Call, p.opts.MroPaths)
	if err != nil {
		return nil, fmt.Errorf("emit: entry params: %w", err)
	}

	ids := slices.Sorted(maps.Keys(p.src.Invocation.Args))
	out := make([]launchParam, len(ids))

	for i, id := range ids {
		j := slices.IndexFunc(params, func(m *syntax.StructMember) bool { return m.Id == id })
		if j < 0 {
			return nil, fmt.Errorf("emit: %w: %s", errUndeclaredInput, id)
		}

		if out[i], err = p.entryInput(params[j], tbl); err != nil {
			return nil, fmt.Errorf("emit: entry input %s: %w", id, err)
		}
	}

	return out, nil
}

// entryInput is the run param of the entry input m. One the top-level map
// call splits takes Martian's invocation form of a split, {"split": v},
// as mre plan reads it.
func (p *project) entryInput(m *syntax.StructMember, tbl *types.Table) (launchParam, error) {
	s, err := tbl.Schema(m.Tname)
	if err != nil {
		return launchParam{}, fmt.Errorf("schema: %w", err)
	}

	t, err := tbl.Type(m.Tname)
	if err != nil {
		return launchParam{}, fmt.Errorf("type: %w", err)
	}

	lp := launchParam{
		id: m.Id, schema: s, nfType: entryType(t), nullable: true, desc: cmp.Or(m.Help, fmt.Sprintf("input %s of pipeline %s", m.Id, p.src.Invocation.Call)),
		omics: fmt.Sprintf("pipeline input %q; the transpiled value when unset; a file value is an s3:// URI, or an s3:// prefix for a directory", m.Id),
	}

	def := p.src.Invocation.Args[m.Id]
	if string(def) == null {
		def = nil
	}

	if slices.Contains(p.src.Invocation.SplitArgs, m.Id) {
		lp.schema = types.Split(s)
		lp.nfType = ""
		lp.omics = fmt.Sprintf(`pipeline input %q, split per fork as {"split": [...]} or {"split": {...}}; the transpiled value when unset; a file value is an s3:// URI, or an s3:// prefix for a directory`, m.Id)

		if def, err = splitValue(def); err != nil {
			return launchParam{}, err
		}
	}

	if m.Help != "" {
		lp.omics += "; " + m.Help
	}

	lp.def = def

	if def != nil {
		if lp.value, err = types.DecodeJSON(def); err != nil {
			return launchParam{}, fmt.Errorf("value: %w", err)
		}

		lp.defaultFunc = "default_" + m.Id
	}

	return lp, nil
}

// entryType is the Nextflow type of an entry input of Martian type t: a
// string's, and none for any other, which mre plan types (typeOverrides).
// On 26.04 an Integer refuses a params file's whole-number float, which
// Martian takes as an int, a Float narrows a command-line value to 32 bits,
// an unset Boolean becomes false where the run would take the .mro's value,
// a Path checks an s3:// value exists on the head node and changes the
// value's type, and a List or a Map checks only its shape.
func entryType(t syntax.Type) string {
	if b, ok := t.(*syntax.BuiltinType); ok && b.Id == syntax.KindString {
		return nfString
	}

	return ""
}

// declaration is lp's entry in main.nf's params block: its type, an
// untyped param's Object, which takes any value, nullable where a launch
// may set it to null or it has no value, and its value as the default.
// Nextflow takes the default only for a param no launch, params file or
// config sets, and a params file's null over it, so an unset entry input
// keeps the call's value and a null one is null.
func (lp launchParam) declaration() string {
	decl := lp.id + ": " + cmp.Or(lp.nfType, "Object")
	if lp.nullable || lp.value == nil {
		decl += "?"
	}

	switch {
	case lp.value == nil:
		return decl
	case lp.defaultFunc != "":
		return decl + " = " + lp.defaultFunc + "()"
	default:
		return decl + " = " + groovy(lp.value)
	}
}

// defaultFuncs declares the function of each entry input that has a
// value, returning it, so the params block and PLAN's values read one
// literal of it.
func (p *project) defaultFuncs() string {
	var b strings.Builder

	for _, lp := range p.inputs {
		if lp.defaultFunc != "" {
			fmt.Fprintf(&b, "def %s() {\n    return %s\n}\n\n", lp.defaultFunc, groovy(lp.value))
		}
	}

	return b.String()
}

// paramsBlock is main.nf's params block, which declares every launch
// param, so Nextflow fails a launch that sets an undeclared one, which it
// would otherwise ignore.
func (p *project) paramsBlock() string {
	var b strings.Builder

	b.WriteString(`// Every launch param: a launch setting another fails. An entry input
// defaults to the .mro call's value; conf/base.config and the profiles set
// the project's own. PLAN types each untyped entry input as its .mro
// declares it.
params {
`)

	for _, lp := range p.launchParams() {
		b.WriteString("    " + lp.declaration() + "\n")
	}

	b.WriteString("}\n\n")

	return b.String()
}

// splitValue is the invocation data of a split, which carries the split's
// call and mode beside its value, as the {"split": v} a launch value gives.
func splitValue(raw json.RawMessage) (json.RawMessage, error) {
	if raw == nil {
		return nil, nil
	}

	var data struct {
		Split json.RawMessage `json:"split"`
	}

	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("split value: %w", err)
	}

	out, err := json.Marshal(map[string]json.RawMessage{"split": data.Split})
	if err != nil {
		return nil, fmt.Errorf("split value: %w", err)
	}

	return out, nil
}

// launchParams are every param of the run: the entry inputs, then the
// project's own.
func (p *project) launchParams() []launchParam {
	out := slices.Clone(p.inputs)

	for _, b := range projectParams(p.src.Invocation.Call) {
		out = append(out, b.params...)
	}

	return out
}

// groovy is v, a value types.DecodeJSON decodes or a map of strings, as a
// Groovy literal of the same value. PLAN's values leave out an entry input
// whose launch value equals it by Java's equals (changed), so no launch
// value of another Martian value may equal it. A number with a fraction or
// an exponent is a Double, and Martian's -0, a float's negative zero
// (FloatExp.EncodeJSON), is the Double -0.0: Groovy's literal -0 is the
// int 0, and a BigDecimal has no negative zero.
func groovy(v any) string {
	switch x := v.(type) {
	case string:
		return gstr(x)
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		if x == "-0" {
			return "-0.0d"
		}

		if strings.ContainsAny(string(x), ".eE") {
			return string(x) + "d"
		}

		return string(x)
	case []any:
		items := make([]string, len(x))
		for i, e := range x {
			items[i] = groovy(e)
		}

		return "[" + strings.Join(items, ", ") + "]"
	case types.Object:
		entries := make([]string, len(x))
		for i, m := range x {
			entries[i] = gstr(m.Key) + ": " + groovy(m.Value)
		}

		return gmap(entries)
	case map[string]string:
		entries := make([]string, 0, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			entries = append(entries, gstr(k)+": "+gstr(x[k]))
		}

		return gmap(entries)
	default:
		return null
	}
}

// gmap is the Groovy map literal of entries, each `key: value`.
func gmap(entries []string) string {
	if len(entries) == 0 {
		return "[:]"
	}

	return "[" + strings.Join(entries, ", ") + "]"
}
