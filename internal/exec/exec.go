package exec

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
	"golang.org/x/crypto/ssh"
)

type Result struct {
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	DurationMS      int64  `json:"duration_ms"`
}

type Runner struct {
	Config *config.Config
	Pool   *pool.Pool
}

func (r Runner) Validate(host, command, cwd string) error {
	if _, err := r.Config.Chain(host); err != nil {
		return err
	}
	if strings.ContainsRune(cwd, 0) {
		return policy.Fail("path_denied", "working directory contains NUL")
	}
	return policy.Command(command, r.Config.Policy.DenyCommands)
}

func (r Runner) Capture(ctx context.Context, p pool.Prompts, host, command, cwd string, timeout time.Duration) (Result, error) {
	var so, se bytes.Buffer
	res, err := r.Run(ctx, p, host, command, cwd, timeout, &so, &se)
	res.Stdout, res.Stderr = so.String(), se.String()
	return res, err
}

// Run streams bounded output. A zero timeout uses the configured default.
// Jobs supply their own lifetime through the context and use a negative timeout.
func (r Runner) Run(ctx context.Context, prompts pool.Prompts, host, command, cwd string, timeout time.Duration, stdout, stderr io.Writer) (Result, error) {
	start := time.Now()
	result := Result{ExitCode: -1}
	finish := func(err error) (Result, error) {
		result.DurationMS = time.Since(start).Milliseconds()
		return result, err
	}
	if err := r.Validate(host, command, cwd); err != nil {
		return finish(err)
	}
	if timeout == 0 {
		timeout = time.Duration(r.Config.Defaults.CommandTimeout)
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if cwd != "" {
		dir := path.Clean(cwd)
		if strings.HasPrefix(dir, "-") {
			dir = "./" + dir
		}
		command = "CDPATH= cd " + policy.Quote(dir) + " && (\n" + command + "\n)"
	}
	session, lease, err := r.Pool.Session(ctx, host, prompts)
	if err != nil {
		return finish(err)
	}
	defer lease.Release()
	defer session.Close()
	out, errOut := &bounded{writer: stdout, remaining: r.Config.Defaults.MaxOutputBytes},
		&bounded{writer: stderr, remaining: r.Config.Defaults.MaxOutputBytes}
	session.Stdout, session.Stderr = out, errOut
	stop := lease.Watch(ctx, session)
	defer stop()
	err = session.Run(command)
	result.StdoutTruncated, result.StderrTruncated = out.truncated, errOut.truncated
	if ctx.Err() != nil {
		return finish(ctx.Err())
	}
	var remote *ssh.ExitError
	switch {
	case err == nil:
		result.ExitCode = 0
	case errors.As(err, &remote):
		result.ExitCode = remote.ExitStatus()
	default:
		return finish(err)
	}
	return finish(nil)
}

type bounded struct {
	writer    io.Writer
	remaining int64
	truncated bool
}

func (w *bounded) Write(p []byte) (int, error) {
	n := min(int64(len(p)), w.remaining)
	if n > 0 {
		written, err := w.writer.Write(p[:n])
		w.remaining -= int64(written)
		if err != nil {
			return written, err
		}
		if written != int(n) {
			return written, io.ErrShortWrite
		}
	}
	w.truncated = w.truncated || n < int64(len(p))
	return len(p), nil
}
