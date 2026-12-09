package integration

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"feikong-ssh/internal/forward"
	"feikong-ssh/internal/pool"
	"feikong-ssh/internal/sftpclient"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestSSHExecJumpsAndReconnect(t *testing.T) {
	e := testEnv(t, "", true)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p := pool.Prompts{}
	a := e.a
	for _, host := range []string{"target", "single-hop", "multi-hop"} {
		res, err := a.Exec.Capture(ctx, p, host, "emit", "", 0)
		check(t, err)
		if res.ExitCode != 7 || res.Stdout != "stdout-text" || res.Stderr != "stderr-text" {
			t.Fatalf("%s result %+v", host, res)
		}
	}
	n := e.remote.connections.Load()
	_, err := a.Exec.Capture(ctx, p, "target", "emit", "/allowed", 0)
	check(t, err)
	if e.remote.connections.Load() != n {
		t.Fatal("connection was not reused")
	}
	e.remote.disconnect()
	eventually(t, func() bool {
		l, err := a.Pool.Acquire(ctx, "target", p)
		if err != nil {
			return false
		}
		l.Release()
		return e.remote.connections.Load() > n
	})
	_, err = a.Exec.Capture(ctx, p, "cycle-first", "emit", "", 0)
	wantCode(t, err, "jump_cycle")
	_, err = a.Exec.Capture(ctx, p, "too-long", "emit", "", 0)
	wantCode(t, err, "jump_too_long")
	_, err = a.Exec.Capture(ctx, p, "127.0.0.1", "emit", "", 0)
	wantCode(t, err, "host_not_found")
	res, err := a.Exec.Capture(ctx, p, "target", "big", "", 0)
	check(t, err)
	if !res.StdoutTruncated || !res.StderrTruncated || len(res.Stdout) != 1024 || len(res.Stderr) != 1024 {
		t.Fatalf("unexpected output truncation: %d/%t %d/%t", len(res.Stdout), res.StdoutTruncated, len(res.Stderr), res.StderrTruncated)
	}
	_, err = a.Exec.Capture(ctx, p, "target", "wait", "", 50*time.Millisecond)
	wantCode(t, err, "timeout")
	for _, cmd := range []string{"shutdown", "sudo /sbin/reboot", "rm -rf /", "rm -fr /", "echo ok; halt", "echo $(poweroff)"} {
		_, err := a.Exec.Capture(ctx, p, "target", cmd, "", 0)
		wantCode(t, err, "policy_denied")
	}
	_, err = a.Exec.Capture(ctx, p, "target", "echo shutdown", "", 0)
	check(t, err)
}

func TestCLIExecAndCopy(t *testing.T) {
	e := testEnv(t, "", false)
	cmd, _ := e.command(t, "target")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "requires terminal") {
		t.Fatalf("root host shorthand: %v %s", err, out)
	}
	cmd, _ = e.command(t, "exec", "target", "--", "emit")
	out, err = cmd.Output()
	if err == nil || cmd.ProcessState.ExitCode() != 7 || string(out) != "stdout-text" {
		t.Fatalf("cli exec: exit %v stdout %s", err, out)
	}
	cmd, _ = e.command(t, "exec", "target", "--", "printf", "word with spaces", "-x")
	out, err = cmd.Output()
	check(t, err)
	if string(out) != "'printf' 'word with spaces' '-x'" {
		t.Fatalf("CLI argument encoding: %s", out)
	}
	src := filepath.Join(e.home, "files")
	check(t, os.Mkdir(src, 0700))
	check(t, os.WriteFile(filepath.Join(src, "folder-file"), []byte("file-content"), 0600))
	cmd, _ = e.command(t, "cp", "-r", src, "target:/allowed/copy")
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cli cp upload: %v %s", err, out)
	}
	cmd, _ = e.command(t, "ls", "target:/allowed/copy")
	out, err = cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "folder-file") {
		t.Fatalf("cli ls: %v %s", err, out)
	}
	dst := filepath.Join(e.home, "download")
	cmd, _ = e.command(t, "cp", "-r", "target:/allowed/copy", dst)
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cli cp download: %v %s", err, out)
	}
	content, err := os.ReadFile(filepath.Join(dst, "folder-file"))
	check(t, err)
	if string(content) != "file-content" {
		t.Fatalf("cli copy content: %s", content)
	}
	for _, p := range []string{"C:\\temp\\a.txt", "d:/temp/a.txt", "./name:with-colon"} {
		_, name, remote := sftpclient.SplitEndpoint(p)
		if remote || name != p {
			t.Fatalf("misidentified local path %q", p)
		}
	}
	cmd, _ = e.command(t, "tui")
	out, err = cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "use fkssh hosts") {
		t.Fatalf("noninteractive TUI: %v %s", err, out)
	}
}

func TestSFTPPolicyAndLimits(t *testing.T) {
	e := testEnv(t, "[policy]\nlocal_path_prefixes = [\"~/.fkssh\"]", false)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	s, p := e.a.Files, pool.Prompts{}
	src := filepath.Join(e.a.Config.Dir, "source")
	dst := filepath.Join(e.a.Config.Dir, "downloaded")
	check(t, os.WriteFile(src, []byte("transfer"), 0600))
	check(t, s.Upload(ctx, p, "target", src, "/allowed/file", false, true))
	check(t, s.Download(ctx, p, "target", "/allowed/file", dst, false, true))
	content, err := os.ReadFile(dst)
	check(t, err)
	if string(content) != "transfer" {
		t.Fatalf("unexpected download: %s", content)
	}
	list, err := s.List(ctx, p, "target", "/allowed")
	check(t, err)
	if len(list) != 2 || list[1].Name != "file" {
		t.Fatalf("unexpected listing %+v", list)
	}
	for _, path := range []string{"/outside/write", "/allowed-similar/write", "/allowed/../outside/write", "/allowed/escape/write"} {
		err := s.Write(ctx, p, "target", path, strings.NewReader("blocked"))
		wantCode(t, err, "path_denied")
	}
	err = s.Write(ctx, p, "read-only", "/allowed/file", strings.NewReader("blocked"))
	wantCode(t, err, "readonly")
	err = s.Remove(ctx, p, "target", "/allowed/file")
	wantCode(t, err, "policy_denied")
	err = s.Download(ctx, p, "target", "/allowed/file", filepath.Join(e.home, "blocked"), false, true)
	wantCode(t, err, "path_denied")
	err = s.Download(ctx, p, "target", "/allowed/file", filepath.Join(e.home, ".ssh", "config"), false, false)
	wantCode(t, err, "path_denied")
	for _, protected := range []string{e.keyFile, e.configFile, filepath.Join(e.a.Config.Dir, "known_hosts")} {
		err := s.Download(ctx, p, "target", "/allowed/file", protected, false, true)
		wantCode(t, err, "path_denied")
	}
	check(t, s.Write(ctx, p, "target", "/allowed/big", strings.NewReader(strings.Repeat("Z", 2048))))
	_, err = s.Read(ctx, p, "target", "/allowed/big")
	wantCode(t, err, "output_too_large")
	err = s.Write(ctx, p, "target", "/allowed/file", strings.NewReader(strings.Repeat("X", 8192)))
	wantCode(t, err, "file_too_large")
	got, err := s.Read(ctx, p, "target", "/allowed/file")
	check(t, err)
	if string(got) != "transfer" {
		t.Fatalf("rejected write changed existing file: %s", got)
	}
	check(t, s.Write(ctx, p, "target", "/allowed/file", strings.NewReader("replaced")))
	got, err = s.Read(ctx, p, "target", "/allowed/file")
	check(t, err)
	if string(got) != "replaced" {
		t.Fatalf("replace file result: %s", got)
	}
}

func TestRemoveAndRenameSymlinks(t *testing.T) {
	e := testEnv(t, "[policy]\nallow_remove = true", false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, p := e.a.Files, pool.Prompts{}
	check(t, s.Write(ctx, p, "target", "/allowed/original", strings.NewReader("keep")))
	link := sftp.NewRequest("Symlink", "/allowed/original")
	link.Target = "/allowed/link"
	check(t, e.remote.files.FileCmd.Filecmd(link))
	check(t, s.Rename(ctx, p, "target", "/allowed/link", "/allowed/moved"))
	check(t, s.Remove(ctx, p, "target", "/allowed/moved"))
	got, err := s.Read(ctx, p, "target", "/allowed/original")
	check(t, err)
	if string(got) != "keep" {
		t.Fatalf("symlink operation modified target, got %s", got)
	}
	err = s.Remove(ctx, p, "target", "/allowed/escape")
	wantCode(t, err, "path_denied")
}

func echoTarget(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

func dialTest(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	check(t, err)
	check(t, conn.SetDeadline(time.Now().Add(4*time.Second)))
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func exchange(t *testing.T, c net.Conn) {
	t.Helper()
	_, err := io.WriteString(c, "forward-ok")
	check(t, err)
	buf := make([]byte, len("forward-ok"))
	_, err = io.ReadFull(c, buf)
	check(t, err)
	if string(buf) != "forward-ok" {
		t.Fatalf("unexpected tunneled payload %s", buf)
	}
}

func socks(t *testing.T, c net.Conn, target string) {
	t.Helper()
	_, err := c.Write([]byte{5, 1, 0})
	check(t, err)
	var hello [2]byte
	_, err = io.ReadFull(c, hello[:])
	check(t, err)
	if hello != [2]byte{5, 0} {
		t.Fatalf("unexpected SOCKS5 greeting %v", hello)
	}
	_, port, err := net.SplitHostPort(target)
	check(t, err)
	n, err := strconv.Atoi(port)
	check(t, err)
	host := "localhost"
	data := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
	data = binary.BigEndian.AppendUint16(data, uint16(n))
	_, err = c.Write(data)
	check(t, err)
	var connected [10]byte
	_, err = io.ReadFull(c, connected[:])
	check(t, err)
	if connected[0] != 5 || connected[1] != 0 {
		t.Fatalf("SOCKS5 CONNECT failed %v", connected)
	}
}

func TestForwards(t *testing.T) {
	e := testEnv(t, "", false)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	p := pool.Prompts{}
	target := echoTarget(t)
	f, err := e.a.Forwards.Start(ctx, p, "target", forward.Local, "0", target)
	check(t, err)
	exchange(t, dialTest(t, f.Listen))
	check(t, e.a.Forwards.Stop(f.ID))
	if len(e.a.Forwards.List()) != 0 {
		t.Fatal("stopped forward still listed")
	}
	f, err = e.a.Forwards.Start(ctx, p, "target", forward.Dynamic, "127.0.0.1:0", "")
	check(t, err)
	c := dialTest(t, f.Listen)
	socks(t, c, target)
	exchange(t, c)
	check(t, e.a.Forwards.Stop(f.ID))
	_, err = e.a.Forwards.Start(ctx, p, "target", forward.Remote, "0", target)
	wantCode(t, err, "policy_denied")
	_, err = e.a.Forwards.Start(ctx, p, "target", forward.Local, "0.0.0.0:0", target)
	wantCode(t, err, "policy_denied")
}

func TestRemoteForwardOptIn(t *testing.T) {
	e := testEnv(t, "[policy]\nallow_remote_forward = true", false)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	p := pool.Prompts{}
	target := echoTarget(t)
	_, err := e.a.Forwards.Start(ctx, p, "read-only", forward.Remote, "0", target)
	wantCode(t, err, "readonly")
	f, err := e.a.Forwards.Start(ctx, p, "target", forward.Remote, "0", target)
	check(t, err)
	exchange(t, dialTest(t, f.Listen))
	check(t, e.a.Forwards.Stop(f.ID))
}

func TestSessionForwardLimitsAndIdleConnections(t *testing.T) {
	e := testEnv(t, "idle_timeout = \"300ms\"\nmax_shell_sessions = 1\nmax_forwards = 1", false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := pool.Prompts{}
	a := e.a
	session, err := a.Shells.Open(ctx, p, "target", 0, 0)
	check(t, err)
	_, err = a.Shells.Open(ctx, p, "target", 0, 0)
	wantCode(t, err, "policy_denied")
	eventually(t, func() bool { return a.Shells.Host(session) == "" })
	session, err = a.Shells.Open(ctx, p, "target", 0, 0)
	check(t, err)
	check(t, a.Shells.Stop(session))
	f, err := a.Forwards.Start(ctx, p, "target", forward.Dynamic, "0", "")
	check(t, err)
	_, err = a.Forwards.Start(ctx, p, "target", forward.Dynamic, "0", "")
	wantCode(t, err, "policy_denied")
	check(t, a.Forwards.Stop(f.ID))
	lease, err := a.Pool.Acquire(ctx, "target", p)
	check(t, err)
	lease.Release()
	select {
	case <-lease.Done:
	case <-ctx.Done():
		t.Fatal("idle pool connection remained open")
	}
	_, err = a.Exec.Capture(ctx, p, "target", "emit", "", 0)
	check(t, err)
}

func TestStrictHostKeysAndAuthentication(t *testing.T) {
	e := testEnv(t, "", false)
	s, ctx := stdio(t, e)
	file := filepath.Join(e.a.Config.Dir, "known_hosts")
	data, err := os.ReadFile(file)
	check(t, err)
	check(t, os.Remove(file))
	call(t, ctx, s, "ping", map[string]any{"host": "target"}, "host_key_unknown")
	other, _ := keyPair(t)
	hostLine := knownhosts.Line([]string{e.remote.listener.Addr().String()}, other.PublicKey()) + "\n"
	check(t, os.WriteFile(file, []byte(hostLine), 0600))
	call(t, ctx, s, "ping", map[string]any{"host": "target"}, "host_key_mismatch")
	check(t, os.WriteFile(file, data, 0600))
	check(t, os.Remove(e.keyFile))
	call(t, ctx, s, "ping", map[string]any{"host": "target"}, "auth_failed")
	log, err := os.ReadFile(filepath.Join(e.a.Config.Dir, "logs", "audit.log"))
	check(t, err)
	for _, code := range []string{"host_key_unknown", "host_key_mismatch", "auth_failed"} {
		if !strings.Contains(string(log), "\"error_code\":\""+code+"\"") {
			t.Fatalf("audit missing %s", code)
		}
	}
}
