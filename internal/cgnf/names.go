package cgnf

import (
	"regexp"
	"slices"
	"strings"
)

// The names of a project's processes and sub-workflows are functions of the
// Martian path alone, never of a node's position or of what else the
// pipeline calls: Nextflow keys a task's -resume on its process's fully
// qualified name, the workflows that call it and its own, and a withName:
// selector matches that name. Each sub-pipeline call is a workflow named by
// the call (scopeName), and each stage call one process per phase it runs
// named by the call and the phase, so A.B.ALIGN of the entry pipeline P is
// A:B:ALIGN_MAIN.
//
// Every stage process has its phase's suffix, a stage that does not split
// too, as its one job is mrp's main: with none, a split ALIGN's join and a
// stage called ALIGN_JOIN would share a name.
const (
	splitPhase = "_SPLIT"
	mainPhase  = "_MAIN"
	joinPhase  = "_JOIN"
)

// callPath is fqid's path below the entry pipeline: the sub-pipeline calls
// that lead to its call, outermost first, and the call.
func callPath(fqid string) ([]string, string) {
	parts := strings.Split(fqid, ".")
	last := len(parts) - 1

	return parts[min(1, last):last], parts[last]
}

// stageProcess is the name of node fqid's processes less their phase.
func stageProcess(fqid string) string {
	_, call := callPath(fqid)

	return call
}

var (
	// ownCase matches the names of call paths that no name the emitter
	// writes in lower case, no Groovy keyword and no class but upperClass
	// matches is.
	ownCase = regexp.MustCompile(`^_?[A-Z][A-Z0-9_]*$`)
	// partName matches the names of the parts of a pipeline (layout.parts).
	partName = regexp.MustCompile(`^W[0-9]+$`)
	// upperClass matches the classes Groovy imports by default whose names
	// are in upper case, which it reads such a name's .out as a member of.
	upperClass = regexp.MustCompile(`^UR[IL]$|^UUID$`)
)

// scopeName is the name of the workflow of a sub-pipeline call: the call's
// own, or, where that could be the name of something else in its module,
// the call's and an underscore. Only the name decides, so a call's workflow
// keeps its name whatever is called beside it, and no two calls share one,
// as a call whose name ends in an underscore gets one too.
func scopeName(call string) string {
	phase := func(suffix string) bool { return strings.HasSuffix(call, suffix) }

	if !ownCase.MatchString(call) || partName.MatchString(call) || upperClass.MatchString(call) ||
		slices.ContainsFunc([]string{"_", splitPhase, mainPhase, joinPhase}, phase) || declared(call) {
		return call + "_"
	}

	return call
}

// declared reports whether main.nf or stage.nf declares name.
func declared(name string) bool {
	return name == "PLAN" || declares("process", name) || declares("workflow", name)
}

// declares reports whether stage.nf declares name, a kind.
func declares(kind, name string) bool {
	return strings.Contains(stageModule, "\n"+kind+" "+name+" {\n")
}
