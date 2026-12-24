//go:build e2e

package e2e

// The suite's drivers start from one AOT cache (JEP 514): a training run
// records the classes a Nextflow driver loads and links, and every later
// driver maps them instead of loading each from Nextflow's jar again. It
// only saves time, so a run without it tests the same: a JVM older than 25
// or a failed training leaves the suite without one, saying so.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	// aotTrainAt is the driver launch that starts the training run, beside
	// it: a few tests run alone would spend more on the cache than it saves.
	aotTrainAt = 10
	// aotTrainFixture is the pipeline the training run runs: forks, a split
	// and plain stages, so it loads most of what any driver does.
	aotTrainFixture = "kitchen_sink"
	aotTrainTimeout = 5 * time.Minute
)

// aotCache is the AOT cache of a suite's drivers.
type aotCache struct {
	launches atomic.Int64
	// flags holds the JVM flags that use the cache, once it is trained.
	flags atomic.Value
	// train starts training it in the background.
	train func()
}

var driverAOT aotCache

// enable lets the cache be trained, and returns what stops a training still
// running and deletes the cache, once no driver runs.
func (c *aotCache) enable() func() {
	ctx, cancel := context.WithCancel(context.Background())

	var (
		wg  sync.WaitGroup
		dir string
	)

	c.train = func() {
		wg.Go(func() {
			var err error
			if dir, err = os.MkdirTemp("", "mro2nf-aot-"); err != nil {
				fmt.Fprintln(os.Stderr, "Nextflow runs without an AOT cache:", err)

				return
			}

			flags, err := trainAOTCache(ctx, dir)
			if err != nil {
				fmt.Fprintln(os.Stderr, "Nextflow runs without an AOT cache:", err)

				return
			}

			c.flags.Store(flags)
		})
	}

	return func() {
		cancel()
		wg.Wait()

		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}
}

// launchJVMArgs is the environment setting that gives the driver about to
// launch the cache, if it is trained.
func (c *aotCache) launchJVMArgs() string {
	if c.launches.Add(1) == aotTrainAt {
		c.train()
	}

	flags, _ := c.flags.Load().(string)

	return jvmArgsEnv(flags)
}

// jvmArgsEnv sets NXF_JVM_ARGS to the caller's own and flags. It is not
// NXF_OPTS, which the launcher also gives the `java -version` it reads the
// output of.
func jvmArgsEnv(flags string) string {
	return "NXF_JVM_ARGS=" + strings.TrimSpace(os.Getenv("NXF_JVM_ARGS")+" "+flags)
}

// errNoAOTCache reports a training run that succeeded and wrote no cache.
var errNoAOTCache = errors.New("the training run wrote no AOT cache")

// trainAOTCache writes a cache into dir from a run of aotTrainFixture and
// returns the JVM flags that use it, once a driver has started from it.
func trainAOTCache(ctx context.Context, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, aotTrainTimeout)
	defer cancel()

	proj, cache := filepath.Join(dir, "proj"), filepath.Join(dir, "nextflow.aot")
	if err := transpileInto(repoTools(), filepath.Join(root, "testdata", aotTrainFixture), "pipeline.mro", proj); err != nil {
		return "", err
	}

	if err := runForAOT(ctx, proj, "-XX:AOTCacheOutput="+cache, "run", "main.nf"); err != nil {
		return "", err
	}

	if !fileExists(cache) {
		return "", errNoAOTCache
	}

	use := "-XX:AOTCache=" + cache

	// AOTMode=on fails a JVM that cannot use the cache, where the default
	// starts it without one.
	if err := runForAOT(ctx, proj, use+" -XX:AOTMode=on", "info"); err != nil {
		return "", err
	}

	// The JVM logs to stdout, which tests read.
	return use + " -Xlog:aot=off -Xlog:cds=off", nil
}

// runForAOT runs Nextflow with args in proj under the JVM flags flags,
// stopping its whole process group when ctx ends: the JVM writes a cache
// from a child of its own.
func runForAOT(ctx context.Context, proj, flags string, args ...string) error {
	cmd := exec.CommandContext(ctx, "nextflow", args...)
	cmd.Dir = proj
	cmd.Env = append(driverEnv(""), jvmArgsEnv(flags))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nextflow %s with %s: %w\n%s", args[0], flags, err, tail(out, 5))
	}

	return nil
}

// TestAOTCacheTraining checks trainAOTCache against a stand-in launcher: it
// returns flags only for a cache that was written and that a driver starts
// from, and keeps the caller's own NXF_JVM_ARGS.
func TestAOTCacheTraining(t *testing.T) {
	buildBinaries(t)

	const write = `for f in $NXF_JVM_ARGS; do case $f in -XX:AOTCacheOutput=*) : > "${f#*=}";; esac; done; `

	for _, tc := range []struct{ name, launcher, wantErr string }{
		{name: "trained", launcher: write + `case $NXF_JVM_ARGS in "-Dmine=1 "*) ;; *) exit 3;; esac`},
		{name: "unsupported", launcher: `echo "Unrecognized VM option"; exit 1`, wantErr: "Unrecognized VM option"},
		{name: "unwritten", launcher: `exit 0`, wantErr: errNoAOTCache.Error()},
		{name: "unusable", launcher: write + `[ "$1" = run ] || { echo "Unable to map"; exit 1; }`, wantErr: "Unable to map"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, dir := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "nextflow"), []byte("#!/bin/bash\n"+tc.launcher+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("NXF_JVM_ARGS", "-Dmine=1")

			flags, err := trainAOTCache(t.Context(), dir)

			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatal(err)
			case tc.wantErr == "":
				if want := "-XX:AOTCache=" + filepath.Join(dir, "nextflow.aot") + " "; !strings.HasPrefix(flags, want) {
					t.Errorf("flags = %q, want them to start with %q", flags, want)
				}
			case err == nil || !strings.Contains(err.Error(), tc.wantErr) || flags != "":
				t.Errorf("trainAOTCache = %q, %v; want no flags and an error with %q", flags, err, tc.wantErr)
			}
		})
	}
}

// TestAOTCacheLaunches checks the cache is trained once, at launch
// aotTrainAt, and that drivers get its flags only once it is trained.
func TestAOTCacheLaunches(t *testing.T) {
	t.Setenv("NXF_JVM_ARGS", "-Dmine=1")

	var (
		c       aotCache
		trained []int
	)

	launch := 0
	c.train = func() { trained = append(trained, launch) }

	for launch = 1; launch <= 2*aotTrainAt; launch++ {
		if got := c.launchJVMArgs(); got != "NXF_JVM_ARGS=-Dmine=1" {
			t.Fatalf("launch %d before the cache is trained got %q", launch, got)
		}
	}

	if len(trained) != 1 || trained[0] != aotTrainAt {
		t.Errorf("trained at launches %v, want once at %d", trained, aotTrainAt)
	}

	c.flags.Store("-XX:AOTCache=x")

	if got, want := c.launchJVMArgs(), "NXF_JVM_ARGS=-Dmine=1 -XX:AOTCache=x"; got != want {
		t.Errorf("a launch after training got %q, want %q", got, want)
	}
}
