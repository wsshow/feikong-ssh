package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/job"
	"feikong-ssh/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connect(t *testing.T, ctx context.Context, transport mcp.Transport) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "fkssh-test", Version: "test"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	check(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func call(t *testing.T, ctx context.Context, s *mcp.ClientSession, name string, args map[string]any, wantCode string) map[string]any {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "ssh_" + name, Arguments: args})
	check(t, err)
	obj, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("%s: expected structured content, got %+v", name, res)
	}
	if wantCode != "" {
		if !res.IsError || obj["error_code"] != wantCode {
			t.Fatalf("%s: wanted tool error %q, got %+v", name, wantCode, res)
		}
	} else if res.IsError {
		t.Fatalf("%s: tool error: %+v", name, obj)
	}
	return obj
}

func stdio(t *testing.T, e env) (*mcp.ClientSession, context.Context) {
	t.Helper()
	cmd, ctx := e.command(t, "mcp")
	return connect(t, ctx, &mcp.CommandTransport{Command: cmd}), ctx
}

func TestMCPStdioTools(t *testing.T) {
	e := testEnv(t, "", false)
	s, ctx := stdio(t, e)
	found, err := s.ListTools(ctx, nil)
	check(t, err)
	var names []string
	for _, tool := range found.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	expected := strings.Fields("exec forward_close forward_dynamic forward_list forward_local forward_remote job_cancel job_list job_output job_start job_status list_dir list_hosts mkdir ping read_file remove rename shell_close shell_open shell_read shell_write stat upload download write_file")
	for i := range expected {
		expected[i] = "ssh_" + expected[i]
	}
	slices.Sort(expected)
	if !slices.Equal(names, expected) {
		t.Fatalf("tool registration mismatch: %v", names)
	}
	call(t, ctx, s, "list_hosts", nil, "")
	result := call(t, ctx, s, "ping", map[string]any{"host": "target"}, "")
	if result["fingerprint"] == "" || result["connected"] != true {
		t.Fatalf("invalid ping result: %v", result)
	}
	result = call(t, ctx, s, "exec", map[string]any{"host": "target", "command": "emit", "cwd": "/allowed"}, "")
	if result["exit_code"] != json.Number("7") || result["stdout"] != "stdout-text" || result["stderr"] != "stderr-text" {
		t.Fatalf("unexpected result %v", result)
	}
	call(t, ctx, s, "exec", map[string]any{"host": "target", "command": "wait", "timeout": "50ms"}, "timeout")
	call(t, ctx, s, "exec", map[string]any{"host": "target", "command": "shutdown"}, "policy_denied")
	call(t, ctx, s, "write_file", map[string]any{"host": "target", "path": "/outside/file", "content": "file-data"}, "path_denied")
	call(t, ctx, s, "write_file", map[string]any{"host": "read-only", "path": "/allowed/data", "content": "file-data"}, "readonly")
	call(t, ctx, s, "mkdir", map[string]any{"host": "target", "path": "/allowed/work"}, "")
	call(t, ctx, s, "write_file", map[string]any{"host": "target", "path": "/allowed/work/data", "content": "file-data"}, "")
	call(t, ctx, s, "rename", map[string]any{"host": "target", "from": "/allowed/work/data", "to": "/allowed/work/data2"}, "")
	call(t, ctx, s, "stat", map[string]any{"host": "target", "path": "/allowed/work/data2"}, "")
	call(t, ctx, s, "list_dir", map[string]any{"host": "target", "path": "/allowed/work"}, "")
	result = call(t, ctx, s, "read_file", map[string]any{"host": "target", "path": "/allowed/work/data2"}, "")
	if result["content"] != "file-data" {
		t.Fatalf("unexpected file result %v", result)
	}
	dst := filepath.Join(e.a.Config.Dir, "files", "mcp-download")
	call(t, ctx, s, "download", map[string]any{"host": "target", "remote_path": "/allowed/work/data2", "local_path": dst}, "")
	call(t, ctx, s, "upload", map[string]any{"host": "target", "remote_path": "/allowed/work/data3", "local_path": dst}, "")
	call(t, ctx, s, "remove", map[string]any{"host": "target", "path": "/allowed/work/data3"}, "policy_denied")
	id := call(t, ctx, s, "shell_open", map[string]any{"host": "target", "cols": 80, "rows": 24}, "")["session_id"]
	call(t, ctx, s, "shell_write", map[string]any{"session_id": id, "data": "roundtrip"}, "")
	eventually(t, func() bool {
		out := call(t, ctx, s, "shell_read", map[string]any{"session_id": id}, "")
		return strings.Contains(out["data"].(string), "roundtrip")
	})
	call(t, ctx, s, "shell_write", map[string]any{"session_id": id, "data": strings.Repeat("Z", 256)}, "")
	eventually(t, func() bool {
		out := call(t, ctx, s, "shell_read", map[string]any{"session_id": id}, "")
		return out["discarded"] == true && len(out["data"].(string)) == 128
	})
	call(t, ctx, s, "shell_close", map[string]any{"session_id": id}, "")
	f := call(t, ctx, s, "forward_local", map[string]any{"host": "target", "listen": "0", "target": echoTarget(t)}, "")
	exchange(t, dialTest(t, f["listen"].(string)))
	call(t, ctx, s, "forward_list", nil, "")
	call(t, ctx, s, "forward_close", map[string]any{"forward_id": f["forward_id"]}, "")
	f = call(t, ctx, s, "forward_dynamic", map[string]any{"host": "target", "listen": "0"}, "")
	conn := dialTest(t, f["listen"].(string))
	socks(t, conn, echoTarget(t))
	exchange(t, conn)
	call(t, ctx, s, "forward_close", map[string]any{"forward_id": f["forward_id"]}, "")
	call(t, ctx, s, "forward_remote", map[string]any{"host": "target", "listen": "0", "target": "127.0.0.1:1"}, "policy_denied")
	data, err := os.ReadFile(filepath.Join(e.a.Config.Dir, "logs", "audit.log"))
	check(t, err)
	for _, code := range []string{"timeout", "policy_denied", "path_denied", "readonly"} {
		if !strings.Contains(string(data), "\"error_code\":\""+code+"\"") {
			t.Fatalf("missing %s audit entry", code)
		}
	}
}

func TestMCPTransferDirectories(t *testing.T) {
	for _, tc := range []struct {
		name, options, root string
	}{
		{"default", "", "~/.fkssh/files"},
		{"custom", "[policy]\nlocal_path_prefixes = ['~/exchange/inbox']", "~/exchange/inbox"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testEnv(t, tc.options, false)
			root := e.a.Config.Expand(tc.root)
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("expected an uninitialized transfer directory, got %v", err)
			}
			s, ctx := stdio(t, e)
			st, err := os.Stat(root)
			check(t, err)
			if !st.IsDir() {
				t.Fatal("MCP did not create the transfer directory")
			}
			const remote = "/allowed/data"
			call(t, ctx, s, "write_file", map[string]any{"host": "target", "path": remote, "content": "transfer data"}, "")
			args := map[string]any{"host": "target", "remote_path": remote, "local_path": tc.root}
			call(t, ctx, s, "download", args, "")
			got, err := os.ReadFile(filepath.Join(root, "data"))
			check(t, err)
			if string(got) != "transfer data" {
				t.Fatal("unexpected downloaded content")
			}
			args["local_path"] = tc.root + "/data"
			args["remote_path"] = "/allowed/copy"
			call(t, ctx, s, "upload", args, "")

			blocked := []string{e.configFile, filepath.Join(root+"-other", "data")}
			if tc.name == "custom" {
				blocked = append(blocked, filepath.Join(e.a.Config.Dir, "files", "data"))
			}
			link := filepath.Join(root, "outside")
			if err := os.Symlink(e.a.Config.Dir, link); err == nil {
				blocked = append(blocked, filepath.Join(link, filepath.Base(e.configFile)))
			}
			for _, name := range blocked {
				args["local_path"] = name
				for _, tool := range []string{"upload", "download"} {
					call(t, ctx, s, tool, args, "path_denied")
				}
			}
		})
	}
}

func TestJobCrossProcess(t *testing.T) {
	e := testEnv(t, "", false)
	s, ctx := stdio(t, e)
	cli := func(args ...string) string {
		t.Helper()
		cmd, _ := e.command(t, append([]string{"job"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("job %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	id := cli("start", "target", "--", "stream")
	if listed := cli("list"); !strings.Contains(listed, id) {
		t.Fatalf("CLI jobs missing detached job %s: %s", id, listed)
	}
	var meta job.Meta
	check(t, json.Unmarshal([]byte(cli("status", id)), &meta))
	if meta.State != job.Running || meta.PID == 0 || meta.PID == os.Getpid() {
		t.Fatalf("expected detached running supervisor: %+v", meta)
	}
	eventually(t, func() bool {
		return strings.Contains(cli("output", id, "--stdout-offset", "2", "--stderr-offset", "4"), "cdef")
	})
	out := call(t, ctx, s, "job_output", map[string]any{"job_id": id, "stdout_offset": 2, "stderr_offset": 4, "limit": 2}, "")
	if out["stdout"] != "cd" || out["stderr"] != "56" || out["stdout_offset"] != json.Number("4") || out["stderr_offset"] != json.Number("6") {
		t.Fatalf("incorrect job deltas: %v", out)
	}
	call(t, ctx, s, "job_list", nil, "")
	call(t, ctx, s, "job_cancel", map[string]any{"job_id": id}, "")
	eventually(t, func() bool {
		j := call(t, ctx, s, "job_status", map[string]any{"job_id": id}, "")
		return j["state"] == "cancelled"
	})

	mcpJob := call(t, ctx, s, "job_start", map[string]any{"host": "target", "command": "stream"}, "")["job_id"].(string)
	if listed := cli("list"); !strings.Contains(listed, mcpJob) {
		t.Fatalf("CLI list missing MCP job %s", mcpJob)
	}
	cli("cancel", mcpJob)
	eventually(t, func() bool {
		j := call(t, ctx, s, "job_status", map[string]any{"job_id": mcpJob}, "")
		return j["state"] == "cancelled" && j["cancel_requested"] == true
	})

	exited, err := e.a.Jobs.Create("target", "emit", "")
	check(t, err)
	cmd, _ := e.command(t, "version")
	_, err = cmd.Output()
	check(t, err)
	exited.PID = cmd.ProcessState.Pid()
	data, err := json.Marshal(exited)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(e.a.Config.Dir, "jobs", exited.ID, "meta.json"), data, 0600))
	check(t, json.Unmarshal([]byte(cli("status", exited.ID)), &meta))
	if meta.State != job.Lost {
		t.Fatalf("expected lost job, got %+v", meta)
	}

	done := cli("start", "target", "--", "emit")
	eventually(t, func() bool {
		check(t, json.Unmarshal([]byte(cli("status", done)), &meta))
		return meta.State == job.Failed
	})
	if meta.ExitCode == nil || *meta.ExitCode != 7 {
		t.Fatalf("job exit code not persisted: %+v", meta)
	}
}

func TestMCPHTTPAutomaticToken(t *testing.T) {
	e := testEnv(t, "", false)
	path := filepath.Join(e.a.Config.Dir, "mcp.token")
	start := func(t *testing.T, addr string) (string, string) {
		t.Helper()
		cmd, _ := e.command(t, "mcp", "--http", addr)
		stderr, err := cmd.StderrPipe()
		check(t, err)
		check(t, cmd.Start())
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
		logs := ""
		scan := bufio.NewScanner(stderr)
		for scan.Scan() {
			line := scan.Text()
			logs += line + "\n"
			if bound, ok := strings.CutPrefix(line, "MCP HTTP listening on "); ok {
				_, port, err := net.SplitHostPort(bound)
				check(t, err)
				return "http://127.0.0.1:" + port, logs
			}
		}
		t.Fatal("MCP HTTP server did not start", scan.Err())
		return "", ""
	}
	status := func(t *testing.T, url, token string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader("invalid-json"))
		check(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		check(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	t.Run("loopback", func(t *testing.T) {
		url, _ := start(t, "127.0.0.1:0")
		if _, err := os.Stat(path); !os.IsNotExist(err) || status(t, url, "") != http.StatusBadRequest {
			t.Fatal("unexpected loopback authentication")
		}
	})
	var token string
	for _, name := range []string{"first start", "restart"} {
		t.Run(name, func(t *testing.T) {
			url, logs := start(t, "0.0.0.0:0")
			stored, err := config.Load(e.configFile)
			check(t, err)
			current := stored.MCP.Token
			if len(current) != 64 || (token != "" && current != token) {
				t.Fatal("invalid or changed generated token")
			}
			token = current
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("unexpected separate token file")
			}
			if !strings.Contains(logs, e.configFile) || strings.Contains(logs, token) {
				t.Fatal("unexpected token diagnostic")
			}
			if status(t, url, "") != http.StatusUnauthorized || status(t, url, token) != http.StatusBadRequest {
				t.Fatal("generated token authentication failed")
			}
		})
	}
	t.Run("environment override", func(t *testing.T) {
		t.Setenv("FKSSH_MCP_TOKEN", "configured-token")
		url, _ := start(t, "0.0.0.0:0")
		if status(t, url, token) != http.StatusUnauthorized || status(t, url, "configured-token") != http.StatusBadRequest {
			t.Fatal("environment token did not take precedence")
		}
	})
}

func TestMCPHTTP(t *testing.T) {
	e := testEnv(t, "", false)
	var logs bytes.Buffer
	s, err := mcpserver.New(e.a, "test", &logs, false)
	check(t, err)
	handler, err := mcpserver.HTTPHandler(s, "0.0.0.0:0", "http-test-token", e.a.Config.Defaults.MaxFileBytes)
	check(t, err)
	server := httptest.NewServer(handler)
	defer server.Close()
	resp, err := server.Client().Get(server.URL + "?key=private-query")
	check(t, err)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unexpected missing token response: %s", resp.Status)
	}
	bad, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("private-body"))
	check(t, err)
	bad.Header.Set("Authorization", "Bearer http-test-token")
	bad.Header.Set("Content-Type", "application/json")
	bad.Header.Set("Accept", "application/json, text/event-stream")
	bad.Header.Set("X-Forwarded-For", "192.0.2.99")
	response, err := server.Client().Do(bad)
	check(t, err)
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed POST returned %d", response.StatusCode)
	}
	var usedProtocol atomic.Bool
	client := &http.Client{
		Transport: httpRoundTrip(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer http-test-token")
			resp, err := server.Client().Transport.RoundTrip(r)
			if err == nil && r.Header.Get("Mcp-Protocol-Version") == "2026-07-28" &&
				resp.Header.Get("Mcp-Session-Id") == "" {
				usedProtocol.Store(true)
			}
			return resp, err
		}),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session := connect(t, ctx, &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: client, DisableStandaloneSSE: true})
	defer session.Close()
	res, err := session.ListTools(ctx, nil)
	check(t, err)
	if len(res.Tools) != 26 {
		t.Fatalf("HTTP MCP exposes %d tools", len(res.Tools))
	}
	call(t, ctx, session, "exec", map[string]any{"host": "target", "command": "emit"}, "")
	check(t, session.Close())
	server.Close()
	for _, field := range []string{"status=400", "transport=http", "peer=127.0.0.1", "status=401", "error_code=bearer_required", "method=tools/list", "tool=ssh_exec", "host=target", "exit_code=7", "duration_ms="} {
		if !strings.Contains(logs.String(), field) {
			t.Fatalf("missing %q in HTTP logs: %s", field, logs.String())
		}
	}
	for _, private := range []string{"private-", "192.0.2.99", "http-test-token", "stdout-text"} {
		if strings.Contains(logs.String(), private) {
			t.Fatal("sensitive HTTP data in logs")
		}
	}
	if !usedProtocol.Load() {
		t.Fatal("client did not negotiate sessionless MCP 2026-07-28")
	}
}

type httpRoundTrip func(*http.Request) (*http.Response, error)

func (h httpRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return h(r) }

func TestMCPStdioRequestLogs(t *testing.T) {
	for _, verbose := range []bool{false, true} {
		t.Run(fmt.Sprintf("verbose=%t", verbose), func(t *testing.T) {
			e := testEnv(t, "", false)
			args := []string{"mcp"}
			if verbose {
				args = append(args, "-v")
			}
			cmd, ctx := e.command(t, args...)
			var logs bytes.Buffer
			cmd.Stderr = &logs
			s := connect(t, ctx, &mcp.CommandTransport{Command: cmd})
			_, err := s.ListTools(ctx, nil)
			check(t, err)
			call(t, ctx, s, "exec", map[string]any{"host": "target", "command": "emit"}, "")
			call(t, ctx, s, "write_file", map[string]any{"host": "target", "path": "/allowed/secret-path", "content": "secret-body"}, "")
			shell := call(t, ctx, s, "shell_open", map[string]any{"host": "target"}, "")["session_id"]
			call(t, ctx, s, "shell_read", map[string]any{"session_id": shell}, "")
			call(t, ctx, s, "shell_read", map[string]any{"session_id": "secret-session"}, "not_supported")
			call(t, ctx, s, "ping", map[string]any{"host": "secret-unknown-host"}, "host_not_found")
			invalid, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "ssh_exec", Arguments: map[string]any{"command": 42}})
			check(t, err)
			if !invalid.IsError {
				t.Fatal("invalid arguments were accepted")
			}
			_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "secret-tool", Arguments: map[string]any{}})
			if err == nil {
				t.Fatal("unknown tool was accepted")
			}
			check(t, s.Close())
			out := logs.String()
			for _, field := range []string{"transport=stdio", "method=tools/list", "tool=ssh_exec", "host=target", "exit_code=7", "result=failed", "duration_ms=", "error_code=host_not_found", "tool=unknown", "rpc_code=", "error_code=invalid_arguments"} {
				if !strings.Contains(out, field) {
					t.Fatalf("missing %q: %s", field, out)
				}
			}
			var pollOK, pollFailed int
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "tool=ssh_shell_read") {
					if strings.Contains(line, "result=ok") {
						pollOK++
					}
					if strings.Contains(line, "result=failed") {
						pollFailed++
					}
				}
			}
			wantOK := 0
			if verbose {
				wantOK = 1
			}
			if pollOK != wantOK || pollFailed != 1 || strings.Contains(out, "mcp.request.start") != verbose {
				t.Fatalf("unexpected polling or start logs: %s", out)
			}
			for _, private := range []string{"secret-", "stdout-text", "stderr-text", "emit", e.configFile, shell.(string)} {
				if strings.Contains(out, private) {
					t.Fatalf("request log contains private data: %s", out)
				}
			}
		})
	}
}

func TestStdioRejectedBeforeDispatch(t *testing.T) {
	e := testEnv(t, "", false)
	cmd, _ := e.command(t, "mcp")
	in, err := cmd.StdinPipe()
	check(t, err)
	stdout, err := cmd.StdoutPipe()
	check(t, err)
	var logs bytes.Buffer
	cmd.Stderr = &logs
	check(t, cmd.Start())
	defer in.Close()
	_, err = fmt.Fprintln(in, `{"jsonrpc":"2.0","id":"private-id","method":"private-method"}`)
	check(t, err)
	out, err := bufio.NewReader(stdout).ReadBytes('\n')
	check(t, err)
	check(t, in.Close())
	check(t, cmd.Wait())
	if !json.Valid(out) || !strings.Contains(logs.String(), "rpc_code=") || strings.Contains(logs.String(), "private-") {
		t.Fatalf("unexpected stdio rejection: stderr=%s stdout=%s", logs.String(), out)
	}
}
