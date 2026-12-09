package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
)

type message struct {
	Kind        string `json:"kind"`
	Text        string `json:"text,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Code        string `json:"code,omitempty"`
}

type response struct {
	Trust  bool   `json:"trust,omitempty"`
	Secret []byte `json:"secret,omitempty"`
}

// Spawn waits for the detached supervisor to authenticate. Any interactive
// authentication travels over private inherited pipes and is never persisted.
func Spawn(ctx context.Context, configFile, id string, prompts pool.Prompts) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"--config", configFile, "job", "supervise", id}
	if prompts.Confirm != nil && prompts.Secret != nil {
		args = append(args, "--prompt")
	}
	cmd := exec.Command(exe, args...)
	detach(cmd)
	toChild, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer toChild.Close()
	fromChild, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer fromChild.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() { go func() { _ = cmd.Wait() }() }()
	stop := context.AfterFunc(ctx, func() {
		_ = fromChild.Close()
		_ = toChild.Close()
	})
	defer stop()
	dec, enc := json.NewDecoder(fromChild), json.NewEncoder(toChild)
	for {
		var req message
		if err := dec.Decode(&req); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("job supervisor did not report readiness: %w", err)
		}
		var res response
		switch req.Kind {
		case "ready":
			if req.Code != "" {
				return policy.Fail(req.Code, "%s", req.Text)
			}
			return nil
		case "confirm":
			if prompts.Confirm != nil {
				res.Trust, err = prompts.Confirm(ctx, req.Text, req.Fingerprint)
			}
		case "secret":
			if prompts.Secret != nil {
				res.Secret, err = prompts.Secret(ctx, req.Text)
			}
		default:
			return fmt.Errorf("invalid job supervisor message")
		}
		if err == nil {
			err = enc.Encode(res)
		}
		clear(res.Secret)
		if err != nil {
			return err
		}
	}
}

func SupervisionPipes(in io.Reader, out io.Writer, interactive bool) (pool.Prompts, func(error) error) {
	dec, enc := json.NewDecoder(in), json.NewEncoder(out)
	ready := func(err error) error {
		req := message{Kind: "ready", Code: policy.Code(err)}
		if err != nil {
			req.Text = err.Error()
		}
		return enc.Encode(req)
	}
	if !interactive {
		return pool.Prompts{}, ready
	}
	ask := func(ctx context.Context, req message) (response, error) {
		var res response
		if err := enc.Encode(req); err != nil {
			return res, err
		}
		stop := func() bool { return false }
		if closer, ok := in.(io.Closer); ok {
			stop = context.AfterFunc(ctx, func() { _ = closer.Close() })
		}
		defer stop()
		err := dec.Decode(&res)
		if ctx.Err() != nil {
			err = errors.Join(ctx.Err(), err)
		}
		return res, err
	}
	return pool.Prompts{
		Confirm: func(ctx context.Context, addr, fp string) (bool, error) {
			res, err := ask(ctx, message{Kind: "confirm", Text: addr, Fingerprint: fp})
			return res.Trust, err
		},
		Secret: func(ctx context.Context, text string) ([]byte, error) {
			res, err := ask(ctx, message{Kind: "secret", Text: text})
			return res.Secret, err
		},
	}, ready
}
