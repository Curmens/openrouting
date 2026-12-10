// Package sh runs short helper commands (git, graphify) the way
// subprocess.run(capture_output=True, timeout=...) does.
package sh

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"

	"openrouting/internal/py"
)

// ErrTimeout means the command ran past its timeout and was killed.
var ErrTimeout = errors.New("timed out")

// Result is a finished command.
type Result struct {
	RC     int
	Stdout string
	Stderr string
}

// Run runs argv in cwd with env (nil = inherit) and a timeout.
// It returns ErrTimeout on timeout, or the start error if the command could not run.
func Run(argv []string, cwd string, env []string, timeout time.Duration) (Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return Result{}, ErrTimeout
	}
	res := Result{RC: 0, Stdout: py.DecodeReplace(out.Bytes()), Stderr: py.DecodeReplace(errb.Bytes())}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.RC = ee.ExitCode()
			return res, nil
		}
		return Result{}, err
	}
	return res, nil
}
