package mcpserver

import (
	"context"
	"encoding/base64"
	"strings"
	"time"
	"unicode/utf8"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	remoteexec "feikong-ssh/internal/exec"
	"feikong-ssh/internal/forward"
	"feikong-ssh/internal/job"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
	"feikong-ssh/internal/sftpclient"
	"feikong-ssh/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hostArg struct {
	Host string `json:"host" jsonschema:"Configured SSH host alias"`
}

func (i hostArg) details(*core.App) core.Details { return core.Details{Host: i.Host} }

type commandArg struct {
	hostArg
	Command string `json:"command"`
	CWD     string `json:"cwd,omitempty"`
}

func (i commandArg) details(*core.App) core.Details {
	return core.Details{Host: i.Host, Command: i.Command, Path: i.CWD}
}

type execArg struct {
	commandArg
	Timeout string `json:"timeout,omitempty" jsonschema:"Go duration such as 30s"`
}

type success struct {
	OK bool `json:"ok"`
}

func completed(err error) (success, error) { return success{err == nil}, err }

func addHostTools(s *mcp.Server, a *core.App) {
	add(s, a, "ssh_list_hosts", "List configured SSH host aliases.", true, func(_ context.Context, _ empty) (map[string][]config.Host, error) {
		return map[string][]config.Host{"hosts": a.Config.Hosts()}, nil
	})
	add(s, a, "ssh_ping", "Check SSH connectivity and return the verified host fingerprint.", true, func(ctx context.Context, i hostArg) (map[string]any, error) {
		start := time.Now()
		l, err := a.Pool.Acquire(ctx, i.Host, pool.Prompts{})
		if err != nil {
			return nil, err
		}
		defer l.Release()
		return map[string]any{"connected": true, "duration_ms": time.Since(start).Milliseconds(), "fingerprint": l.Fingerprint}, nil
	})
	add(s, a, "ssh_exec", "Execute a remote command and return its exit code and bounded output.", false, func(ctx context.Context, i execArg) (remoteexec.Result, error) {
		var timeout time.Duration
		if i.Timeout != "" {
			parsed, err := time.ParseDuration(i.Timeout)
			if err != nil || parsed <= 0 {
				return remoteexec.Result{ExitCode: -1}, policy.Fail("policy_denied", "timeout must be a positive duration")
			}
			timeout = parsed
		}
		return a.Exec.Capture(ctx, pool.Prompts{}, i.Host, i.Command, i.CWD, timeout)
	})
}

type jobArg struct {
	ID string `json:"job_id"`
}

func (i jobArg) details(a *core.App) core.Details {
	meta, _ := a.Jobs.Status(i.ID)
	return core.Details{Host: meta.Host, Path: i.ID}
}

type outputArg struct {
	jobArg
	StdoutOffset int64 `json:"stdout_offset,omitempty"`
	StderrOffset int64 `json:"stderr_offset,omitempty"`
	Limit        int64 `json:"limit,omitempty"`
}

func addJobTools(s *mcp.Server, a *core.App) {
	add(s, a, "ssh_job_start", "Start a remote background job.", false, func(_ context.Context, i commandArg) (map[string]string, error) {
		meta, err := a.Jobs.Start(i.Host, i.Command, i.CWD)
		return map[string]string{"job_id": meta.ID}, err
	})
	add(s, a, "ssh_job_status", "Get the state and exit code of a background job.", true, func(_ context.Context, i jobArg) (job.Meta, error) {
		return a.Jobs.Status(i.ID)
	})
	add(s, a, "ssh_job_output", "Read saved job output from byte offsets.", true, func(_ context.Context, i outputArg) (job.Output, error) {
		return a.Jobs.Output(i.ID, i.StdoutOffset, i.StderrOffset, i.Limit)
	})
	add(s, a, "ssh_job_cancel", "Request cancellation of a background job.", false, func(_ context.Context, i jobArg) (job.Meta, error) {
		return a.Jobs.Cancel(i.ID)
	})
	add(s, a, "ssh_job_list", "List background jobs.", true, func(_ context.Context, _ empty) (map[string][]job.Meta, error) {
		jobs, err := a.Jobs.List()
		return map[string][]job.Meta{"jobs": jobs}, err
	})
}

type pathArg struct {
	hostArg
	Path string `json:"path"`
}

func (i pathArg) details(*core.App) core.Details { return core.Details{Host: i.Host, Path: i.Path} }

type writeArg struct {
	pathArg
	Content string `json:"content"`
}

type transferArg struct {
	hostArg
	LocalPath  string `json:"local_path" jsonschema:"Local path within a configured transfer directory on the MCP server (default ~/.fkssh/files/)"`
	RemotePath string `json:"remote_path"`
}

func (i transferArg) details(*core.App) core.Details {
	return core.Details{Host: i.Host, Path: i.RemotePath}
}

type renameArg struct {
	hostArg
	From string `json:"from"`
	To   string `json:"to"`
}

func (i renameArg) details(*core.App) core.Details {
	return core.Details{Host: i.Host, Path: i.From + " -> " + i.To}
}

func addFileTools(s *mcp.Server, a *core.App) {
	p := pool.Prompts{}
	add(s, a, "ssh_list_dir", "List entries in a remote directory.", true, func(ctx context.Context, i pathArg) (map[string][]sftpclient.FileInfo, error) {
		list, err := a.Files.List(ctx, p, i.Host, i.Path)
		return map[string][]sftpclient.FileInfo{"entries": list}, err
	})
	add(s, a, "ssh_stat", "Get metadata for a remote path.", true, func(ctx context.Context, i pathArg) (sftpclient.FileInfo, error) {
		return a.Files.Stat(ctx, p, i.Host, i.Path)
	})
	add(s, a, "ssh_read_file", "Read a remote file and return UTF-8 or base64 content.", true, func(ctx context.Context, i pathArg) (map[string]string, error) {
		data, err := a.Files.Read(ctx, p, i.Host, i.Path)
		if err != nil {
			return nil, err
		}
		content := a.Audit.Redact(string(data))
		encoding := "utf-8"
		if !utf8.ValidString(content) {
			content, encoding = base64.StdEncoding.EncodeToString([]byte(content)), "base64"
		}
		return map[string]string{"content": content, "encoding": encoding}, nil
	})
	add(s, a, "ssh_write_file", "Write UTF-8 content to a remote file.", false, func(ctx context.Context, i writeArg) (success, error) {
		return completed(a.Files.Write(ctx, p, i.Host, i.Path, strings.NewReader(i.Content)))
	})
	add(s, a, "ssh_upload", "Upload a server-local file to a remote path.", false, func(ctx context.Context, i transferArg) (success, error) {
		return completed(a.Files.Upload(ctx, p, i.Host, i.LocalPath, i.RemotePath, false, true))
	})
	add(s, a, "ssh_download", "Download a remote file to a server-local path.", false, func(ctx context.Context, i transferArg) (success, error) {
		return completed(a.Files.Download(ctx, p, i.Host, i.RemotePath, i.LocalPath, false, true))
	})
	add(s, a, "ssh_mkdir", "Create a remote directory.", false, func(ctx context.Context, i pathArg) (success, error) {
		return completed(a.Files.Mkdir(ctx, p, i.Host, i.Path))
	})
	add(s, a, "ssh_rename", "Rename a remote file or directory.", false, func(ctx context.Context, i renameArg) (success, error) {
		return completed(a.Files.Rename(ctx, p, i.Host, i.From, i.To))
	})
	add(s, a, "ssh_remove", "Remove a remote file or an empty directory.", false, func(ctx context.Context, i pathArg) (success, error) {
		return completed(a.Files.Remove(ctx, p, i.Host, i.Path))
	})
}

type openArg struct {
	hostArg
	Cols int `json:"cols,omitempty"`
	Rows int `json:"rows,omitempty"`
}

type shellArg struct {
	ID string `json:"session_id"`
}

func (i shellArg) details(a *core.App) core.Details {
	return core.Details{Host: a.Shells.Host(i.ID), Path: i.ID}
}

type shellReadArg struct {
	shellArg
	Offset int64 `json:"offset,omitempty"`
}

type shellWriteArg struct {
	shellArg
	Data string `json:"data"`
}

type listenArg struct {
	hostArg
	Listen string `json:"listen"`
}

func (i listenArg) details(*core.App) core.Details { return core.Details{Host: i.Host, Path: i.Listen} }

type forwardArg struct {
	listenArg
	Target string `json:"target"`
}

func (i forwardArg) details(*core.App) core.Details {
	return core.Details{Host: i.Host, Path: i.Listen + " -> " + i.Target}
}

type forwardID struct {
	ID string `json:"forward_id"`
}

func (i forwardID) details(a *core.App) core.Details {
	f, _ := a.Forwards.Info(i.ID)
	return core.Details{Host: f.Host, Path: i.ID}
}

func addSessionTools(s *mcp.Server, a *core.App) {
	p := pool.Prompts{}
	add(s, a, "ssh_shell_open", "Open an SSH shell with a remote PTY.", false, func(ctx context.Context, i openArg) (map[string]string, error) {
		id, err := a.Shells.Open(ctx, p, i.Host, i.Cols, i.Rows)
		return map[string]string{"session_id": id}, err
	})
	add(s, a, "ssh_shell_write", "Write input to a shell session.", false, func(ctx context.Context, i shellWriteArg) (success, error) {
		return completed(a.Shells.Write(ctx, i.ID, i.Data))
	})
	add(s, a, "ssh_shell_read", "Read buffered shell output from a byte offset.", true, func(_ context.Context, i shellReadArg) (shell.ReadResult, error) {
		return a.Shells.Read(i.ID, i.Offset)
	})
	add(s, a, "ssh_shell_close", "Close a shell session.", false, func(_ context.Context, i shellArg) (success, error) {
		return completed(a.Shells.Stop(i.ID))
	})
	for _, mode := range []string{forward.Local, forward.Remote} {
		add(s, a, "ssh_forward_"+mode, "Start a "+mode+" TCP forward.", false, func(ctx context.Context, i forwardArg) (forward.Info, error) {
			return a.Forwards.Start(ctx, p, i.Host, mode, i.Listen, i.Target)
		})
	}
	add(s, a, "ssh_forward_dynamic", "Start a dynamic SOCKS5 forward.", false, func(ctx context.Context, i listenArg) (forward.Info, error) {
		return a.Forwards.Start(ctx, p, i.Host, forward.Dynamic, i.Listen, "")
	})
	add(s, a, "ssh_forward_list", "List forwards active in this server process.", true, func(_ context.Context, _ empty) (map[string][]forward.Info, error) {
		return map[string][]forward.Info{"forwards": a.Forwards.List()}, nil
	})
	add(s, a, "ssh_forward_close", "Close an active port forward.", false, func(_ context.Context, i forwardID) (success, error) {
		return completed(a.Forwards.Stop(i.ID))
	})
}
