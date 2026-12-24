//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/martian-lang/martian/martian/util"
	"golang.org/x/sys/unix"
)

// errGroupAlive reports a process that outlived the SIGKILL of its group.
var errGroupAlive = errors.New("processes outlived their group's end")

// groupPoll is how often endGroup looks for the group's processes.
const groupPoll = 10 * time.Millisecond

// groupRun is what a run of a process group left: its leader's output, and
// stopped, the error the run's context held as the leader ended.
type groupRun struct {
	out     []byte
	stopped error
}

// runGroup runs cmd as the leader of a process group of its own and returns
// once every process of the group has ended: those that outlive cmd get
// grace to end by themselves, and are then killed. cmd gets SIGTERM when the
// test binary dies, as a signal to the binary's own group does not reach it.
func runGroup(ctx context.Context, cmd *exec.Cmd, grace time.Duration) (groupRun, error) {
	var buf bytes.Buffer

	cmd.Stdout, cmd.Stderr = &buf, &buf
	cmd.SysProcAttr = util.Pdeathsig(&syscall.SysProcAttr{Setpgid: true}, syscall.SIGTERM)

	// The parent-death signal follows the thread that started cmd.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := cmd.Start(); err != nil {
		return groupRun{}, fmt.Errorf("start %s: %w", cmd.Path, err)
	}

	groupErr := awaitExit(cmd.Process.Pid)
	stopped := ctx.Err()

	if groupErr == nil {
		groupErr = endGroup(cmd.Process.Pid, grace)
	}

	err := cmd.Wait()
	if groupErr != nil {
		err = groupErr
	}

	return groupRun{out: buf.Bytes(), stopped: stopped}, err
}

// awaitExit waits for the child pid to end and leaves it unreaped, so no
// other process or group can take its id.
func awaitExit(pid int) error {
	for {
		err := unix.Waitid(unix.P_PID, pid, nil, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return os.NewSyscallError("waitid", err)
		}
	}
}

// endGroup waits up to grace for the processes of the group led by leader,
// a child that ended and is not reaped, then kills those that are left.
func endGroup(leader int, grace time.Duration) error {
	if left, err := awaitGroup(leader, grace); err != nil || len(left) == 0 {
		return err
	}

	if err := syscall.Kill(-leader, syscall.SIGKILL); err != nil {
		return fmt.Errorf("kill group %d: %w", leader, err)
	}

	left, err := awaitGroup(leader, 10*time.Second)
	if err == nil && len(left) > 0 {
		err = fmt.Errorf("%w: group %d: %v", errGroupAlive, leader, left)
	}

	return err
}

// awaitGroup waits up to limit for the group led by leader to hold no live
// process but it, and returns those left.
func awaitGroup(leader int, limit time.Duration) ([]int, error) {
	for end := time.Now().Add(limit); ; time.Sleep(groupPoll) {
		left, err := groupMembers(leader)
		if err != nil || len(left) == 0 || time.Now().After(end) {
			return left, err
		}
	}
}

// groupMembers are the live processes of the group led by leader, but it.
func groupMembers(leader int) ([]int, error) {
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}

	var members []int

	for _, path := range stats {
		raw, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("read process: %w", err)
		}

		// pid (comm) state ppid pgrp ..., where comm may hold any byte.
		f := strings.Fields(string(raw[bytes.LastIndexByte(raw, ')')+1:]))
		if len(f) < 3 || f[2] != strconv.Itoa(leader) || f[0] == "Z" || f[0] == "X" {
			continue
		}

		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(path)))
		if err != nil {
			return nil, fmt.Errorf("process id of %s: %w", path, err)
		}

		if pid != leader {
			members = append(members, pid)
		}
	}

	return members, nil
}

// startGroup starts a process group that runs until the test ends, its
// leader and one more process, and returns its id.
func startGroup(t *testing.T) int {
	t.Helper()

	other := exec.Command("sh", "-c", "sleep 600 >/dev/null & echo started; wait")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	started, err := other.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := other.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = syscall.Kill(-other.Process.Pid, syscall.SIGKILL)
		_ = other.Wait()
	})

	if _, err := started.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}

	return other.Process.Pid
}

// TestRunGroupEndsWhatItStarted: a process that outlives its group's leader
// ends by itself within the grace, or is killed after it, before runGroup
// returns; the leader's exit status stands, and a process of another group
// runs on.
func TestRunGroupEndsWhatItStarted(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		script string
		grace  time.Duration
		done   bool
	}{
		"ends":   {`(sleep 0.3; touch done) >/dev/null 2>&1 & exit 3`, 30 * time.Second, true},
		"killed": {`(trap "" TERM; sleep 60; touch done) >/dev/null 2>&1 & exit 3`, 50 * time.Millisecond, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			other := startGroup(t)
			cmd := exec.Command("sh", "-c", tc.script)
			cmd.Dir = t.TempDir()

			run, err := runGroup(t.Context(), cmd, tc.grace)
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 3 || run.stopped != nil {
				t.Errorf("run: %v, stopped %v, want exit status 3", err, run.stopped)
			}

			if left, err := groupMembers(cmd.Process.Pid); err != nil || len(left) > 0 {
				t.Errorf("left running: %v, %v", left, err)
			}

			if _, err := os.Stat(filepath.Join(cmd.Dir, "done")); (err == nil) != tc.done {
				t.Errorf("the process left behind finished: %v, want %v", err == nil, tc.done)
			}

			if alive, err := groupMembers(other); err != nil || len(alive) != 1 {
				t.Errorf("the other group's processes left are %v (%v), want its one", alive, err)
			}
		})
	}
}

// failBesideMRO is a pipeline whose FAIL fails once SLOW runs.
const failBesideMRO = `stage FAIL(
    out int x,
    src py  "fail",
)

stage SLOW(
    out int x,
    src py  "slow",
)

pipeline P(
    out int x,
)
{
    call FAIL()

    call SLOW()

    return (
        x = SLOW.x,
    )
}

call P()
`

// TestExecMrpWaitsForItsJobs: mrp ends at its first failure while its other
// jobs run, each of which then writes its end into the pipestance. The run
// returns after that, so nothing writes there behind the test, and the
// stopped job is no failure of its stage.
func TestExecMrpWaitsForItsJobs(t *testing.T) {
	t.Parallel()
	requireTools(t, "python3")

	bin, dir, tmp := martianBin(t), t.TempDir(), t.TempDir()
	started := filepath.Join(tmp, "started")

	for path, text := range map[string]string{
		"pipeline.mro":     failBesideMRO,
		"fail/__init__.py": "import os, time\n\ndef main(args, outs):\n    while not os.path.exists(os.environ['STARTED']):\n        time.sleep(0.05)\n    raise ValueError('fails')\n",
		"slow/__init__.py": "import os, time\n\ndef main(args, outs):\n    open(os.environ['STARTED'], 'w').close()\n    time.sleep(60)\n",
	} {
		writeTestFile(t, filepath.Join(dir, path), text)
	}

	_, err := execMrpVDR(t.Context(), bin, dir, "pipeline.mro", tmp, "disable", []string{"STARTED=" + started})

	ends, globErr := filepath.Glob(filepath.Join(tmp, "mrp", "P", "SLOW", "fork0", "chnk0-*", "_errors"))
	if globErr != nil {
		t.Fatal(globErr)
	}

	if len(ends) != 1 {
		t.Errorf("SLOW's job had not recorded its end when the run returned: %v", ends)
	}

	o, err := mrpRunEnded(err, tmp)
	if err != nil {
		t.Fatal(err)
	}

	if want := failedIn(failError, "FAIL"); !o.equal(want) {
		t.Errorf("outcome %s, want %s", o, want)
	}

	if slices.ContainsFunc(ends, func(p string) bool { return !strings.Contains(tailFile(p), "Caught signal") }) {
		t.Errorf("SLOW's job was not stopped by mrp's end: %s", tailFile(ends[0]))
	}
}
