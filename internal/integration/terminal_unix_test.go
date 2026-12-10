//go:build !windows

package integration

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"feikong-ssh/internal/config"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/term"
)

func TestMCPHTTPPrintsGeneratedTokenInTerminal(t *testing.T) {
	e := testEnv(t, "", false)
	cmd, _ := e.command(t, "mcp", "--http", "0.0.0.0:0")
	_, out := startTerminal(t, cmd)
	out.waitFor(t, "MCP HTTP listening on")
	stored, err := config.Load(e.configFile)
	check(t, err)
	token := stored.MCP.Token
	if token == "" || !strings.Contains(out.buffer.String(), "MCP HTTP Bearer token: "+token+"\r\n") {
		t.Fatal("startup terminal did not display the stored bearer token")
	}
}

func TestInteractivePTY(t *testing.T) {
	e := testEnv(t, "", false)
	cmd, _ := e.command(t, "target")
	master, slave, err := pty.Open()
	check(t, err)
	defer master.Close()
	defer slave.Close()
	check(t, pty.Setsize(master, &pty.Winsize{Cols: 84, Rows: 25}))
	before, err := term.GetState(int(slave.Fd()))
	check(t, err)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	check(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	out := readTerminal(master)
	out.waitFor(t, "pty-ready")
	wantDimensions(t, e.remote.pty, 84, 25)
	active, err := term.GetState(int(slave.Fd()))
	check(t, err)
	if reflect.DeepEqual(before, active) {
		t.Fatal("local terminal did not enter raw mode")
	}
	check(t, pty.Setsize(master, &pty.Winsize{Cols: 120, Rows: 42}))
	wantDimensions(t, e.remote.resize, 120, 42)
	_, err = io.WriteString(master, "key-without-newline")
	check(t, err)
	out.waitFor(t, "key-without-newline")
	_, err = io.WriteString(master, "end-session")
	check(t, err)
	check(t, cmd.Wait())
	after, err := term.GetState(int(slave.Fd()))
	check(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("local terminal mode was not restored")
	}
}

func TestTUISelectHostAndTrust(t *testing.T) {
	e := testEnv(t, "", false)
	known := filepath.Join(e.a.Config.Dir, "known_hosts")
	check(t, os.Remove(known))
	cmd, _ := e.command(t, "tui")
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
	check(t, err)
	defer terminal.Close()
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	out := readTerminal(terminal)
	out.waitFor(t, "fkssh · Hosts")
	_, err = io.WriteString(terminal, "/")
	check(t, err)
	out.waitFor(t, "Enter Apply")
	_, err = io.WriteString(terminal, "target\r\r")
	check(t, err)
	out.waitFor(t, "with fingerprint")
	_, err = io.WriteString(terminal, "y\r")
	check(t, err)
	out.waitFor(t, "pty-ready")
	send := func(keys string) { t.Helper(); _, err := io.WriteString(terminal, keys); check(t, err) }
	wantDimensions(t, e.remote.pty, 100, 29)
	send("\x03q-in-shell")
	out.waitFor(t, "q-in-shell")
	send("\x1d")
	out.waitFor(t, "t Resume target")
	send("j")
	out.waitFor(t, "Background jobs")
	check(t, pty.Setsize(terminal, &pty.Winsize{Cols: 82, Rows: 22}))
	wantDimensions(t, e.remote.resize, 82, 21)
	out.buffer.Reset()
	send("t")
	out.waitFor(t, "q-in-shell")
	send("end-session")
	out.waitFor(t, "Session ended · target")
	out.buffer.Reset()
	send("h")
	out.waitFor(t, "Host directory")
	send("\r")
	out.waitFor(t, "pty-ready")
	send("\x1d")
	out.waitFor(t, "t Resume target")
	send("q")
	out.waitFor(t, "Disconnect and quit?")
	send("y")
	check(t, cmd.Wait())
	_, err = os.Stat(known)
	check(t, err)
	if _, err := os.Stat(filepath.Join(e.home, ".ssh")); !os.IsNotExist(err) {
		t.Fatalf("TUI wrote to the OpenSSH directory: %v", err)
	}
}

func TestDirectLoginPTY(t *testing.T) {
	e := testEnv(t, "", false)
	// The key matches the original address but not the new alias.
	original, err := os.ReadFile(e.configFile)
	check(t, err)
	data := strings.Replace(string(original), "read_config = false", "read_config = true", 1)
	check(t, os.WriteFile(e.configFile, []byte(data), 0600))
	sshDir := filepath.Join(e.home, ".ssh")
	check(t, os.Mkdir(sshDir, 0700))
	check(t, os.WriteFile(filepath.Join(sshDir, "config"), []byte("Host 127.*\n  IdentityFile \""+e.keyFile+"\"\n"), 0600))
	target := "nist@" + e.remote.listener.Addr().String()
	for _, save := range []bool{false, true} {
		cmd, _ := e.command(t, "ssh", target)
		terminal, out := startTerminal(t, cmd)
		out.waitFor(t, "press Enter to skip")
		if save {
			_, err = io.WriteString(terminal, "target\r")
			check(t, err)
			out.waitFor(t, "already exists")
			_, err = io.WriteString(terminal, "lab-saved\r")
			check(t, err)
			out.waitFor(t, "Saved lab-saved")
		} else {
			_, err = io.WriteString(terminal, "\r")
			check(t, err)
		}
		out.waitFor(t, "pty-ready")
		_, err = io.WriteString(terminal, "end-session")
		check(t, err)
		check(t, cmd.Wait())
		if !save {
			saved, err := os.ReadFile(e.configFile)
			check(t, err)
			if string(saved) != data {
				t.Fatal("skipping save changed host config")
			}
		}
	}
	cfg, err := config.Load(e.configFile)
	check(t, err)
	saved, err := cfg.Host("lab-saved")
	check(t, err)
	if saved.User != "nist" || saved.Address() != e.remote.listener.Addr().String() || saved.IdentityFile != e.keyFile {
		t.Fatalf("saved host: %+v", saved)
	}
	_, err = cfg.Host(target)
	wantCode(t, err, "host_not_found")
	cmd, _ := e.command(t, "ssh", target)
	terminal, out := startTerminal(t, cmd)
	out.waitFor(t, "pty-ready")
	if strings.Contains(out.buffer.String(), "Save this host?") {
		t.Fatal("repeat direct login prompted to save")
	}
	_, err = io.WriteString(terminal, "end-session")
	check(t, err)
	check(t, cmd.Wait())

	cmd, _ = e.command(t, "tui")
	terminal, out = startTerminal(t, cmd)
	out.waitFor(t, "lab-saved")
	_, err = io.WriteString(terminal, "/")
	check(t, err)
	out.waitFor(t, "Enter Apply")
	_, err = io.WriteString(terminal, "lab-saved\r\r")
	check(t, err)
	out.waitFor(t, "pty-ready")
	_, err = io.WriteString(terminal, "end-session")
	check(t, err)
	out.waitFor(t, "Session ended · lab-saved")
	_, err = io.WriteString(terminal, "q")
	check(t, err)
	check(t, cmd.Wait())
}

func startTerminal(t *testing.T, cmd *exec.Cmd) (*os.File, *terminalOutput) {
	t.Helper()
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 90, Rows: 24})
	check(t, err)
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		_ = terminal.Close()
	})
	return terminal, readTerminal(terminal)
}

func TestTUIManageHosts(t *testing.T) {
	e := testEnv(t, "", false)
	cmd, _ := e.command(t, "tui")
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 74, Rows: 22})
	check(t, err)
	defer terminal.Close()
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	out := readTerminal(terminal)
	send := func(s string) { t.Helper(); _, err := io.WriteString(terminal, s); check(t, err) }
	checkHost := func(user string) {
		t.Helper()
		cfg, err := config.Load(e.configFile)
		check(t, err)
		h, err := cfg.Host("lab.one")
		if user == "" {
			wantCode(t, err, "host_not_found")
			return
		}
		check(t, err)
		if h.User != user || h.Port != 2222 || h.Hostname != "127.0.0.1" {
			t.Fatalf("saved host = %+v", h)
		}
	}
	out.waitFor(t, "a Add")
	send("a")
	out.waitFor(t, "Add host")
	send("lab.one\rtester@127.0.0.1:2222\r\r")
	out.waitFor(t, "Saved lab.one")
	checkHost("tester")
	send("e")
	out.waitFor(t, "Edit host")
	send("\x15other@127.0.0.1:2222\r\r")
	out.waitFor(t, "other@127.0.0.1")
	eventually(t, func() bool {
		cfg, err := config.Load(e.configFile)
		if err != nil {
			return false
		}
		h, err := cfg.Host("lab.one")
		return err == nil && h.User == "other"
	})
	send("D")
	out.waitFor(t, "Remove fkssh settings for lab.one?")
	out.buffer.Reset()
	send("n")
	out.waitFor(t, "Enter Connect")
	checkHost("other")
	send("D")
	out.waitFor(t, "Remove fkssh settings for lab.one?")
	send("y")
	out.waitFor(t, "Removed lab.one")
	checkHost("")
	send("q")
	check(t, cmd.Wait())
}

func TestRememberPasswordForMCP(t *testing.T) {
	e := testEnv(t, "[policy]\nlocal_path_prefixes = [\"~/.fkssh\"]", false)
	var password atomic.Value
	password.Store("fixture-first-password")
	f := newFixtureWithAuth(t, &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, value []byte) (*ssh.Permissions, error) {
		if c.User() == "tester" && string(value) == password.Load().(string) {
			return nil, nil
		}
		return nil, fmt.Errorf("invalid test credentials")
	}})
	addr := f.listener.Addr().String()
	known, err := os.OpenFile(filepath.Join(e.a.Config.Dir, "known_hosts"), os.O_APPEND|os.O_WRONLY, 0600)
	check(t, err)
	_, err = fmt.Fprintln(known, knownhosts.Line([]string{addr}, f.key))
	check(t, err)
	check(t, known.Close())

	login := func(target, alias, answer string) {
		t.Helper()
		cmd, _ := e.command(t, "ssh", target)
		terminal, out := startTerminal(t, cmd)
		send := func(value string) { t.Helper(); _, err := io.WriteString(terminal, value); check(t, err) }
		out.waitFor(t, "password: ")
		send(password.Load().(string) + "\r")
		if alias != "" {
			out.waitFor(t, "press Enter to skip")
			send(alias + "\r")
		}
		out.waitFor(t, "[y/N]")
		send(answer + "\r")
		out.waitFor(t, "pty-ready")
		send("end-session")
		check(t, cmd.Wait())
	}
	login("tester@"+addr, "password-host", "")
	if _, err := os.Stat(filepath.Join(e.a.Config.Dir, "credentials")); !os.IsNotExist(err) {
		t.Fatalf("declining password storage created credential state: %v", err)
	}
	s, ctx := stdio(t, e)
	host := map[string]any{"host": "password-host"}
	call(t, ctx, s, "ping", host, "auth_failed")
	tuiLogin := func(answer string) {
		t.Helper()
		cmd, _ := e.command(t, "tui")
		terminal, out := startTerminal(t, cmd)
		send := func(value string) { t.Helper(); _, err := io.WriteString(terminal, value); check(t, err) }
		out.waitFor(t, "Enter Connect")
		send("/")
		out.waitFor(t, "Enter Apply")
		send("password-host\r\r")
		out.waitFor(t, "password:")
		send(password.Load().(string) + "\r")
		out.waitFor(t, "[y/N]")
		send(answer + "\r")
		out.waitFor(t, "pty-ready")
		send("end-session")
		out.waitFor(t, "Session ended · password-host")
		send("q")
		check(t, cmd.Wait())
	}
	tuiLogin("")
	call(t, ctx, s, "ping", host, "auth_failed")
	tuiLogin("y")
	call(t, ctx, s, "ping", host, "")
	password.Store("fixture-updated-password")
	// A new MCP process cannot reuse the previous authenticated transport.
	s, ctx = stdio(t, e)
	call(t, ctx, s, "ping", host, "auth_failed")
	login("password-host", "", "y")
	call(t, ctx, s, "ping", host, "")

	// Credentials stay protected even when the allowlist includes .fkssh itself.
	dir := filepath.Join(e.a.Config.Dir, "credentials")
	call(t, ctx, s, "write_file", map[string]any{"host": "target", "path": "/allowed/file", "content": "test"}, "")
	entries, err := os.ReadDir(dir)
	check(t, err)
	for _, entry := range entries {
		name := filepath.Join(dir, entry.Name())
		args := map[string]any{"host": "target", "local_path": name, "remote_path": "/allowed/file"}
		call(t, ctx, s, "upload", args, "path_denied")
		call(t, ctx, s, "download", args, "path_denied")
	}
}

func TestTUIOfflineBatchForMCP(t *testing.T) {
	e := testEnv(t, "", false)
	const password = "offline pass with spaces!"
	var attempts atomic.Int64
	f := newFixtureWithAuth(t, &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, value []byte) (*ssh.Permissions, error) {
		attempts.Add(1)
		if string(value) != password {
			return nil, fmt.Errorf("invalid test password")
		}
		return nil, nil
	}})
	pin := ssh.FingerprintSHA256(f.key)
	cmd, _ := e.command(t, "tui")
	terminal, out := startTerminal(t, cmd)
	send := func(s string) { t.Helper(); _, err := io.WriteString(terminal, s); check(t, err) }
	out.waitFor(t, "b Batch add")
	send("b")
	out.waitFor(t, "One host per line")
	addr := f.listener.Addr().String()
	input := fmt.Sprintf("pinned tester@%s %s\nunpinned tester@%s\nwrong tester@%s %s\nread-only", addr, pin, addr, addr, ssh.FingerprintSHA256(e.remote.key))
	send("\x1b[200~" + input + "\x1b[201~")
	send("\x13")
	out.waitFor(t, "SSH password 1 / 4")
	send(password + "\r")
	out.waitFor(t, "SSH password 2 / 4")
	send(password + "\r")
	out.waitFor(t, "SSH password 3 / 4")
	send(password + "\r")
	out.waitFor(t, "SSH password 4 / 4")
	send("existing-host-password\r")
	out.waitFor(t, "Save 4 hosts with 4 passwords?")
	send("\x13")
	out.waitFor(t, "Saved batch · 4 hosts")
	if strings.Contains(out.buffer.String(), password) {
		t.Fatal("password echoed in TUI")
	}
	send("q")
	check(t, cmd.Wait())
	if attempts.Load() != 0 || f.connections.Load() != 0 {
		t.Fatal("batch add attempted SSH login")
	}
	data, err := os.ReadFile(e.configFile)
	check(t, err)
	if strings.Contains(string(data), password) {
		t.Fatal("config contains plaintext password")
	}
	cfg, err := config.Load(e.configFile)
	check(t, err)
	old, err := cfg.Host("read-only")
	check(t, err)
	if !old.Readonly || old.PasswordRef == "" || old.IdentityFile != e.keyFile {
		t.Fatal("existing host credentials or policy not preserved")
	}
	s, ctx := stdio(t, e)
	call(t, ctx, s, "ping", map[string]any{"host": "unpinned"}, "host_key_unknown")
	call(t, ctx, s, "ping", map[string]any{"host": "wrong"}, "host_key_mismatch")
	if attempts.Load() != 0 {
		t.Fatal("password sent before key verification")
	}
	call(t, ctx, s, "ping", map[string]any{"host": "pinned"}, "")
	known, err := os.OpenFile(filepath.Join(e.a.Config.Dir, "known_hosts"), os.O_APPEND|os.O_WRONLY, 0600)
	check(t, err)
	_, err = fmt.Fprintln(known, knownhosts.Line([]string{addr}, f.key))
	check(t, err)
	check(t, known.Close())
	call(t, ctx, s, "ping", map[string]any{"host": "unpinned"}, "")
}

func TestCLIAddHiddenPassword(t *testing.T) {
	e := testEnv(t, "", false)
	cmd, _ := e.command(t, "hosts", "add", "hidden", "user@offline.example", "--ask-password")
	terminal, out := startTerminal(t, cmd)
	out.waitFor(t, "SSH password for hidden:")
	const password = "fixture-private-input"
	_, err := io.WriteString(terminal, password+"\r")
	check(t, err)
	out.waitFor(t, "Saved host")
	check(t, cmd.Wait())
	if strings.Contains(out.buffer.String(), password) {
		t.Fatal("host password was echoed")
	}
}

func TestTUIMultipleLiveHosts(t *testing.T) {
	e := testEnv(t, "", false)
	cmd, _ := e.command(t, "tui")
	terminal, out := startTerminal(t, cmd)
	step := func(keys, expected string) {
		t.Helper()
		out.buffer.Reset()
		_, err := io.WriteString(terminal, keys)
		check(t, err)
		out.waitFor(t, expected)
	}
	out.waitFor(t, "Host directory")
	step("/", "Enter Apply")
	step("target\r\r", "pty-ready")
	step("original-shell", "original-shell")
	step("\x1d", "t Resume target")
	step("/", "Enter Apply")
	step("\x15read-only\r\r", "pty-ready")
	step("second-shell", "second-shell")
	step("\x1d", "t Resume read-only")
	step("w", "Open SSH sessions")
	step("v", "▶ SSH · read-only")
	out.waitFor(t, "original-shell")
	step("\x1d", "Space Actions")
	step(" ", "Session actions · read-only")
	step("\t", "▶ SSH · target")
	step("\x1d", "Space Actions")
	step(" ", "Session actions · target")
	step("/", "Find output · target")
	step("original", "1 matching")
	step("\x1b", "Session actions")
	step("s", "dynamic forward · target")
	step("0\r", "Listening on")
	step("t", "original-shell")
	step("+focus-check", "original-shell+focus-check")
	step("end-session", "Session ended · target")
	step("t", "second-shell")
	step("\x1d", "Space Actions")
	step("x", "Disconnect read-only?")
	step("y", "Disconnected locally")
	_, err := io.WriteString(terminal, "q")
	check(t, err)
	check(t, cmd.Wait())
}
