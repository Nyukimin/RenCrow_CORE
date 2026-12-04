package systemjobcli

import (
	"context"
	"errors"
	"os/user"
	"reflect"
	"strings"
	"testing"
)

type executorFunc func(context.Context, commandSpec) error

func (f executorFunc) Run(ctx context.Context, spec commandSpec) error {
	return f(ctx, spec)
}

func TestOwnerCommandsMatchFixedLaunchdJobs(t *testing.T) {
	const home = "/Users/test-owner"
	tests := []struct {
		label string
		want  commandSpec
	}{
		{
			label: JobComfyUIHousekeeping,
			want: commandSpec{
				executable: "/bin/bash",
				args:       []string{"/Users/test-owner/RenCrow/RenCrow_ComfyUI/ops/macos/housekeeping.sh", "--apply"},
				directory:  "/Users/test-owner/RenCrow/RenCrow_ComfyUI",
				env:        []string{"PATH=/usr/bin:/bin", "HOME=/Users/test-owner"},
				stdoutPath: "/Users/test-owner/RenCrow/RenCrow_ComfyUI/run/housekeeping.log",
				stderrPath: "/Users/test-owner/RenCrow/RenCrow_ComfyUI/run/housekeeping.log",
			},
		},
		{
			label: JobLogRotateGuard,
			want: commandSpec{
				executable: "/usr/bin/python3",
				args:       []string{"/Users/test-owner/.rencrow/bin/log-rotate-guard.py"},
				env:        []string{"PATH=/usr/bin:/bin", "HOME=/Users/test-owner"},
				stdoutPath: "/Users/test-owner/.rencrow/logs/agent/log-rotate-guard.log",
				stderrPath: "/Users/test-owner/.rencrow/logs/agent/log-rotate-guard.log",
				prepareDir: "/Users/test-owner/.rencrow/logs/agent",
			},
		},
		{
			label: JobLyricsCollector,
			want: commandSpec{
				executable: "/bin/bash",
				args:       []string{"/Users/test-owner/.rencrow/bin/start-lyrics-collector-207.sh"},
				env:        []string{"PATH=/usr/bin:/bin", "HOME=/Users/test-owner"},
				stdoutPath: "/Users/test-owner/.rencrow/logs/lyrics-collector.stdout.log",
				stderrPath: "/Users/test-owner/.rencrow/logs/lyrics-collector.stderr.log",
			},
		},
		{
			label: JobFxEmbedDaily,
			want: commandSpec{
				executable: "/Users/test-owner/.local/share/rencrow/fxembed/run-fxembed-daily.sh",
				directory:  "/Users/test-owner/.local/share/rencrow/fxembed",
				env:        []string{"HOME=/Users/test-owner", "TZ=Asia/Tokyo", "PATH=/usr/bin:/bin"},
				stdoutPath: "/dev/null",
				stderrPath: "/dev/null",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.label, func(t *testing.T) {
			got, ok := ownerCommand(test.label, home)
			if !ok || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("ownerCommand(%q) = %#v, %t; want %#v, true", test.label, got, ok, test.want)
			}
			if got.executable == "/bin/bash" && len(got.args) > 1 && got.args[0] == "-c" {
				t.Fatal("allowlisted command must not parse a dynamic shell string")
			}
		})
	}
}

func TestRunRejectsUnknownLabelWithoutExecuting(t *testing.T) {
	called := false
	runner := &Runner{executor: executorFunc(func(context.Context, commandSpec) error {
		called = true
		return nil
	})}
	if err := runner.Run(context.Background(), "com.rencrow.lyrics-collector; touch /tmp/unexpected"); err == nil {
		t.Fatal("unknown label unexpectedly accepted")
	}
	if called {
		t.Fatal("executor called for non-allowlisted label")
	}
}

func TestRunPassesOwnerCommandAndDoesNotExposeCommandOutput(t *testing.T) {
	var got commandSpec
	runner := &Runner{executor: executorFunc(func(_ context.Context, spec commandSpec) error {
		got = spec
		return errors.New("sensitive stdout or stderr")
	})}
	err := runner.Run(context.Background(), JobLyricsCollector)
	if err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("Run error = %v; expected generic safe failure", err)
	}
	owner, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := ownerCommand(JobLyricsCollector, owner.HomeDir)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("executor got %#v, want %#v", got, want)
	}
}

func TestRunHonorsCanceledContextBeforeExecution(t *testing.T) {
	called := false
	runner := &Runner{executor: executorFunc(func(context.Context, commandSpec) error {
		called = true
		return nil
	})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runner.Run(ctx, JobFxEmbedDaily); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context canceled", err)
	}
	if called {
		t.Fatal("executor called with canceled context")
	}
}

func TestRunPropagatesContextCancellationDuringExecution(t *testing.T) {
	started := make(chan struct{})
	runner := &Runner{executor: executorFunc(func(ctx context.Context, _ commandSpec) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx, JobFxEmbedDaily) }()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context canceled", err)
	}
}

func TestRunRejectsNilContextAndUnavailableExecutor(t *testing.T) {
	if err := NewRunner().Run(nil, JobComfyUIHousekeeping); err == nil {
		t.Fatal("nil context unexpectedly accepted")
	}
	if err := (*Runner)(nil).Run(context.Background(), JobComfyUIHousekeeping); err == nil {
		t.Fatal("nil runner unexpectedly accepted")
	}
}
