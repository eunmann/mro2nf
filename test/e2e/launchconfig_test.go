//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeDocker stands in for docker: it runs the command of a container of
// site/pipeline:1 on the host and marks its work dir, and fails any other.
const fakeDocker = `#!/bin/bash
while [ $# -gt 0 ] && [ "$1" != site/pipeline:1 ]; do shift; done
[ $# -gt 0 ] || exit 125
shift
touch .in-container
exec "$@"
`

// TestConfigFileSetsTheImage: params.mro2nf_image set in a -c config, which
// Nextflow reads after the project's own, is the image every task of a
// container profile runs in, as --mro2nf_image is, not only the value the
// launch check passes.
func TestConfigFileSetsTheImage(t *testing.T) {
	requireTools(t, "nextflow", "java", "python3")
	shardSkip(t)

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	proj := transpile(t, "diamond_min")
	overlay := writeOverlay(t, proj, "params.mro2nf_image = 'site/pipeline:1'\n")

	if err := runNextflow(t, proj, "-profile", "docker", "-c", overlay, "-with-trace", "trace.txt"); err != nil {
		t.Fatal(err)
	}

	for _, row := range readTraceColumns(t, filepath.Join(proj, "trace.txt"), "name", "workdir") {
		if !fileExists(filepath.Join(row[1], ".in-container")) {
			t.Errorf("%s ran outside a container", row[0])
		}
	}
}

// TestConfigFileMountNeedsItsVolume: params.mro2nf_s3_mount set in a -c
// config comes too late for the awsbatch profile's aws.batch.volumes, which
// mounts the root the param names, so the run fails before any task instead
// of staging inputs the config says are mounted.
func TestConfigFileMountNeedsItsVolume(t *testing.T) {
	requireTools(t, "nextflow", "java", "python3")

	proj := transpile(t, "diamond_min")
	overlay := writeOverlay(t, proj, "aws.batch.volumes = '/mnt/s3:/mnt/s3:ro'\nparams.mro2nf_s3_mount = '/data/s3'\n")

	if err := runNextflowAllowingFailedAttempts(t, proj, "-c", overlay); err == nil {
		t.Fatal("the run started with a mount no container has")
	}

	raw, err := os.ReadFile(filepath.Join(proj, "run.log"))
	if err != nil {
		t.Fatal(err)
	}

	if want := "aws.batch.volumes does not mount /data/s3, the value of mro2nf_s3_mount"; !strings.Contains(string(raw), want) || strings.Contains(string(raw), "PLAN") {
		t.Errorf("run.log lacks %q, or PLAN started:\n%s", want, raw)
	}
}
