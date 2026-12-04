// Package systemjobcli runs the small, explicitly approved set of native
// BOARD system jobs. Job names are launchd labels, never command fragments.
package systemjobcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"time"
)

const (
	JobComfyUIHousekeeping = "com.rencrow.comfyui.housekeeping"
	JobLogRotateGuard      = "com.rencrow.log-rotate-guard"
	JobLyricsCollector     = "com.rencrow.lyrics-collector"
	JobFxEmbedDaily        = "com.rencrow.fxembed-daily"
)

type commandSpec struct {
	executable string
	args       []string
	directory  string
	env        []string
	stdoutPath string
	stderrPath string
	prepareDir string
}

// Runner executes only the fixed ProgramArguments represented by the
// production launchd plists. It deliberately does not accept extra arguments.
type Runner struct {
	executor commandExecutor
}

type commandExecutor interface {
	Run(context.Context, commandSpec) error
}

type nativeCommandExecutor struct{}

// NewRunner creates a native CLI runner with the fixed system-job allowlist.
func NewRunner() *Runner {
	return &Runner{executor: nativeCommandExecutor{}}
}

// Run executes the owner command for the exact launchd label in job.
func (r *Runner) Run(ctx context.Context, job string) error {
	if ctx == nil {
		return errors.New("system job context is required")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("system job %q canceled: %w", job, err)
	}
	owner, err := user.Current()
	if err != nil {
		return errors.New("system job owner identity is unavailable")
	}
	home := owner.HomeDir
	if home == "" || !filepath.IsAbs(home) {
		return errors.New("system job owner home is unavailable")
	}
	spec, ok := ownerCommand(job, home)
	if !ok {
		return fmt.Errorf("system job %q is not allowlisted", job)
	}
	if r == nil || r.executor == nil {
		return errors.New("system job CLI executor is unavailable")
	}
	if err := r.executor.Run(ctx, spec); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("system job %q canceled: %w", job, ctx.Err())
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("system job %q failed with exit code %d", job, exitErr.ExitCode())
		}
		return fmt.Errorf("system job %q failed to execute", job)
	}
	return nil
}

func ownerCommand(job, home string) (commandSpec, bool) {
	comfyDir := filepath.Join(home, "RenCrow", "RenCrow_ComfyUI")
	rencrowDir := filepath.Join(home, ".rencrow")
	switch job {
	case JobComfyUIHousekeeping:
		return commandSpec{
			executable: "/bin/bash",
			args:       []string{filepath.Join(comfyDir, "ops/macos/housekeeping.sh"), "--apply"},
			directory:  comfyDir,
			env:        []string{"PATH=/usr/bin:/bin", "HOME=" + home},
			stdoutPath: filepath.Join(comfyDir, "run/housekeeping.log"),
			stderrPath: filepath.Join(comfyDir, "run/housekeeping.log"),
		}, true
	case JobLogRotateGuard:
		// The launchd plist's shell string has no variable input other than HOME.
		// Invoke its fixed Python owner command directly, without a shell parser;
		// log-rotate-guard.py creates its own agent-log directory.
		return commandSpec{
			executable: "/usr/bin/python3",
			args:       []string{filepath.Join(rencrowDir, "bin/log-rotate-guard.py")},
			env:        []string{"PATH=/usr/bin:/bin", "HOME=" + home},
			stdoutPath: filepath.Join(rencrowDir, "logs/agent/log-rotate-guard.log"),
			stderrPath: filepath.Join(rencrowDir, "logs/agent/log-rotate-guard.log"),
			prepareDir: filepath.Join(rencrowDir, "logs/agent"),
		}, true
	case JobLyricsCollector:
		return commandSpec{
			executable: "/bin/bash",
			args:       []string{filepath.Join(rencrowDir, "bin/start-lyrics-collector-207.sh")},
			env:        []string{"PATH=/usr/bin:/bin", "HOME=" + home},
			stdoutPath: filepath.Join(rencrowDir, "logs/lyrics-collector.stdout.log"),
			stderrPath: filepath.Join(rencrowDir, "logs/lyrics-collector.stderr.log"),
		}, true
	case JobFxEmbedDaily:
		fxembedDir := filepath.Join(home, ".local/share/rencrow/fxembed")
		return commandSpec{
			executable: filepath.Join(fxembedDir, "run-fxembed-daily.sh"),
			directory:  fxembedDir,
			env:        []string{"HOME=" + home, "TZ=Asia/Tokyo", "PATH=/usr/bin:/bin"},
			stdoutPath: "/dev/null",
			stderrPath: "/dev/null",
		}, true
	default:
		return commandSpec{}, false
	}
}

func (nativeCommandExecutor) Run(ctx context.Context, spec commandSpec) error {
	cmd := exec.CommandContext(ctx, spec.executable, spec.args...)
	cmd.Dir = spec.directory
	// The launchd-owned programs need only these explicit variables. In
	// particular, never pass CORE process credentials into a native CLI.
	cmd.Env = spec.env
	cancelCleanup := prepareCommandCancellation(cmd)
	defer cancelCleanup()
	if spec.prepareDir != "" {
		if err := os.MkdirAll(spec.prepareDir, 0755); err != nil {
			return err
		}
	}
	cmd.WaitDelay = 2 * time.Second
	stdout, err := openOwnerOutput(spec.stdoutPath)
	if err != nil {
		return err
	}
	if stdout != nil {
		defer stdout.Close()
		cmd.Stdout = stdout
	}
	stderr, err := openOwnerOutput(spec.stderrPath)
	if err != nil {
		return err
	}
	if stderr != nil {
		defer stderr.Close()
		cmd.Stderr = stderr
	}
	if err := cmd.Run(); err != nil {
		return err
	}
	return nil
}

func openOwnerOutput(path string) (*os.File, error) {
	if path == "" {
		return nil, nil
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
}
