//go:build darwin || linux

package systemjobcli

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestNativeCommandCancellationKillsShellAndChild(t *testing.T) {
	dir := t.TempDir()
	parentFile := dir + "/parent.pid"
	childFile := dir + "/child.pid"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	spec := commandSpec{
		executable: "/bin/sh",
		args: []string{
			"-c",
			`echo $$ > "$1"; /bin/sleep 60 & child=$!; echo "$child" > "$2"; wait`,
			"systemjobcli-test",
			parentFile,
			childFile,
		},
		env: []string{"PATH=/bin:/usr/bin"},
	}
	go func() { done <- (nativeCommandExecutor{}).Run(ctx, spec) }()
	parentPID := waitForPID(t, parentFile)
	childPID := waitForPID(t, childFile)
	cancel()
	if err := <-done; err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("native executor error = %v, want process termination error", err)
	}
	waitForProcessGroupGone(t, parentPID)
	if processExists(childPID) {
		t.Fatalf("child process %d survived process-group cancellation", childPID)
	}
}

func waitForPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("PID file %q was not written", path)
	return 0
}

func waitForProcessGroupGone(t *testing.T, groupID int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-groupID, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process group %d still exists after cancellation", groupID)
}

func processExists(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
