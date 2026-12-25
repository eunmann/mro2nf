//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

var (
	// cdkBucketRules matches the lifecycle rules a CDK S3 bucket is made with.
	cdkBucketRules = regexp.MustCompile(`(?s)new s3\.Bucket\(.*?\n    \}\);`)
	// cdkRule matches one lifecycle rule, an object literal of no nested one.
	cdkRule = regexp.MustCompile(`\{[^{}]*\}`)
	// cdkAbortRule matches a rule that only drops orphaned upload parts.
	cdkAbortRule = regexp.MustCompile(`^\{ abortIncompleteMultipartUploadAfter: [^,]*,? \}$`)
)

// expiringRules are the S3 lifecycle rules in the CDK stack src that can
// remove an object, each on one line, whatever keys they name it by.
func expiringRules(src string) []string {
	var out []string

	for _, bucket := range cdkBucketRules.FindAllString(src, -1) {
		_, rules, _ := strings.Cut(bucket, "lifecycleRules: [")

		for _, r := range cdkRule.FindAllString(rules, -1) {
			if r = strings.Join(strings.Fields(r), " "); !cdkAbortRule.MatchString(r) {
				out = append(out, r)
			}
		}
	}

	for line := range strings.SplitSeq(src, "\n") {
		if strings.Contains(line, "addLifecycleRule(") {
			out = append(out, strings.TrimSpace(line))
		}
	}

	return out
}

// TestCDKExpiringRules: a rule of any key order, with no prefix, or added to the
// bucket later is reported, and one that only aborts uploads is not.
func TestCDKExpiringRules(t *testing.T) {
	src := "    const b = new s3.Bucket(this, 'B', {\n      lifecycleRules: [\n" +
		"        { expiration: cdk.Duration.days(1), prefix: 'results/' },\n" +
		"        {\n          expiration: cdk.Duration.days(1),\n        },\n" +
		"        { abortIncompleteMultipartUploadAfter: cdk.Duration.days(3) },\n      ],\n    });\n" +
		"    b.addLifecycleRule({ expiredObjectDeleteMarker: true });\n"

	want := []string{
		"{ expiration: cdk.Duration.days(1), prefix: 'results/' }",
		"{ expiration: cdk.Duration.days(1), }",
		"b.addLifecycleRule({ expiredObjectDeleteMarker: true });",
	}

	if diff := cmp.Diff(want, expiringRules(src)); diff != "" {
		t.Errorf("expiring rules (-want +got):\n%s", diff)
	}
}

// TestCDKExpiresOnlyWorkDir guards #258: the example stack's bucket also holds
// the final outputs (results/ for awsbatch -output-dir, omics-out/ for the
// HealthOmics --output-uri the runbooks pass), so only the intermediate
// Nextflow work dir may expire.
func TestCDKExpiresOnlyWorkDir(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(root, "deploy", "awsbatch-cdk", "lib", "stack.ts"))
	if err != nil {
		t.Fatalf("read stack: %v", err)
	}

	got := expiringRules(string(src))
	if len(got) != 1 || !strings.HasPrefix(got[0], "{ prefix: 'work/', ") {
		t.Errorf("expiring lifecycle rules %q, want one, of the prefix work/", got)
	}
}

var (
	// cdkMountRoot matches the example stack's S3_MOUNT_ROOT.
	cdkMountRoot = regexp.MustCompile(`export const S3_MOUNT_ROOT = '([^']*)';`)
	// profileMountRoot matches the generated awsbatch profile's mount root.
	profileMountRoot = regexp.MustCompile(`\n        params\.mro2nf_s3_mount = '([^']*)'\n        aws\.batch\.volumes = "\$\{params\.mro2nf_s3_mount\}:\$\{params\.mro2nf_s3_mount\}:ro" \+ `)
)

// TestCDKInstallsPinnedMountpoint: every instance of a deployment installs the
// same Mountpoint release, and only after its rpm matches the pinned checksum.
func TestCDKInstallsPinnedMountpoint(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(root, "deploy", "awsbatch-cdk", "lib", "stack.ts"))
	if err != nil {
		t.Fatalf("read stack: %v", err)
	}

	stack := string(src)

	if strings.Contains(stack, "/latest/") {
		t.Error("the stack's user data downloads an unpinned latest/ Mountpoint release")
	}

	pinned := strings.Index(stack, "mountpoint-s3-release/${MOUNTPOINT_VERSION}/")
	checked := strings.Index(stack, "| sha256sum -c -")
	installed := strings.Index(stack, "dnf install -y /tmp/mount-s3.rpm")

	if pinned < 0 || checked < 0 || installed < 0 {
		t.Fatalf("the stack's user data lacks the pinned download (%d), its checksum check (%d) or its install (%d)",
			pinned, checked, installed)
	}

	if checked < pinned || installed < checked {
		t.Errorf("the stack's user data must download, then check, then install Mountpoint; got offsets %d, %d, %d",
			pinned, checked, installed)
	}
}

// TestCDKMountsWhereTheProfileReads: the example stack's instances mount the
// input buckets read-only, readable by every container user, under the root
// the generated awsbatch profile hands its stages and bind-mounts into every
// container, read-only.
func TestCDKMountsWhereTheProfileReads(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(root, "deploy", "awsbatch-cdk", "lib", "stack.ts"))
	if err != nil {
		t.Fatalf("read stack: %v", err)
	}

	m := cdkMountRoot.FindSubmatch(src)
	if m == nil {
		t.Fatal("the stack declares no S3_MOUNT_ROOT")
	}

	stackRoot := string(m[1])

	for _, want := range []string{"mount-s3 --read-only --allow-other ", "${S3_MOUNT_ROOT}/${b}`"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("the stack's user data lacks %q", want)
		}
	}

	cfg, err := os.ReadFile(filepath.Join(transpile(t, "entry_file"), "nextflow.config"))
	if err != nil {
		t.Fatal(err)
	}

	p := profileMountRoot.FindSubmatch(cfg)
	if p == nil {
		t.Fatalf("the awsbatch profile names no S3 mount:\n%s", cfg)
	}

	if got := string(p[1]); got != stackRoot {
		t.Errorf("the awsbatch profile's mount root is %q, want %q", got, stackRoot)
	}
}
