//go:build e2e

package e2e

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	javaPin      = "${{ env.JAVA_VERSION }}"
	floorJavaPin = "${{ matrix.nextflow == 'latest-stable' && env.JAVA_VERSION || env.FLOOR_JAVA_VERSION }}"

	// floorJavaMax is the newest Java Nextflow 26.04.0 supports (Nextflow's
	// own docs/install.md at v26.04.0: "Java 17 (or later, up to 26)").
	floorJavaMax = 26
	// nextflowJavaMin is the oldest Java Nextflow 26.04 supports.
	nextflowJavaMin = 17
)

// checkJobJava requires a job's setup-java steps to install the job's pinned
// Java, and each setup-nextflow step to follow one and keep its Java: the
// action installs one of its own, 17 by default, unless told not to. It
// reports whether the job sets up either.
func checkJobJava(t *testing.T, where string, job *yamlNode) bool {
	t.Helper()

	want := javaPin
	if job.get("strategy").get("matrix").get("nextflow") != nil {
		want = floorJavaPin
	}

	java, nextflow := false, false

	for _, step := range job.get("steps").items {
		uses, with := scalarOf(step.get("uses")), step.get("with")

		switch {
		case strings.HasPrefix(uses, "actions/setup-java@"):
			java = true

			if got := scalarOf(with.get("java-version")); got != want {
				t.Errorf("%s setup-java java-version = %q, want %q", where, got, want)
			}
		case strings.HasPrefix(uses, "nf-core/setup-nextflow@"):
			nextflow = true

			if !java {
				t.Errorf("%s: setup-nextflow has no setup-java before it", where)
			}

			if scalarOf(with.get("install-java")) != "false" {
				t.Errorf("%s: setup-nextflow replaces setup-java's Java; set install-java: \"false\"", where)
			}
		}
	}

	return java || nextflow
}

// TestWorkflowJavaVersions holds every setup-java step of every workflow to
// its workflow's one JAVA_VERSION (#237), so the copies cannot drift, and
// every job whose matrix includes the Nextflow floor to FLOOR_JAVA_VERSION on
// that lane, the oldest Java the floor supports, so the nightly spans the
// supported range.
func TestWorkflowJavaVersions(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(workflowsDir, "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}

	var withJava []string

	for _, path := range files {
		file := filepath.Base(path)
		doc := readWorkflow(t, file)
		jobs := doc.get("jobs")
		found := false

		for _, id := range jobs.keys {
			found = checkJobJava(t, file+" "+id, jobs.get(id)) || found
		}

		if !found {
			continue
		}

		withJava = append(withJava, file)

		if got := scalarOf(doc.get("env").get("JAVA_VERSION")); got != "25" {
			t.Errorf("%s env JAVA_VERSION = %q, want the Temurin LTS \"25\"", file, got)
		}
	}

	for _, file := range []string{gateWorkflow, nightlyWorkflow} {
		if !slices.Contains(withJava, file) {
			t.Errorf("%s: no setup-java step found", file)
		}
	}

	floor := scalarOf(readWorkflow(t, nightlyWorkflow).get("env").get("FLOOR_JAVA_VERSION"))
	if n, err := strconv.Atoi(floor); err != nil || n < nextflowJavaMin || n > floorJavaMax {
		t.Errorf("%s env FLOOR_JAVA_VERSION = %q, want %d..%d", nightlyWorkflow, floor, nextflowJavaMin, floorJavaMax)
	}
}
