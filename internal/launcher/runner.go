package launcher

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// Runner abstracts process execution so launch logic can be tested.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (stdout, stderr string, err error)
	StartDetached(ctx context.Context, name string, args, env []string, stdoutPath, stderrPath string) error
}

// ExecRunner is the production Runner.
type ExecRunner struct{}

// Run executes a command and captures stdout/stderr.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	return out.String(), errOut.String(), err
}

// StartDetached starts a process in a new session, redirecting output to files.
func (ExecRunner) StartDetached(ctx context.Context, name string, args, env []string, stdoutPath, stderrPath string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	cmd.Dir = "/" // mimic a Finder/LaunchServices launch
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := os.OpenFile(stdoutPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open stdout log: %w", err)
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open stderr log: %w", err)
	}
	defer stderr.Close()
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
