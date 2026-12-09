//go:build !windows

package integration

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"feikong-ssh/internal/config"

	"github.com/creack/pty"
	"golang.org/x/term"
)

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
	_, err = io.WriteString(terminal, "/target\r\r")
	check(t, err)
	out.waitFor(t, "with fingerprint")
	_, err = io.WriteString(terminal, "y\r")
	check(t, err)
	out.waitFor(t, "pty-ready")
	_, err = io.WriteString(terminal, "end-session")
	check(t, err)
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
	_, err = io.WriteString(terminal, "/lab-saved\r\r")
	check(t, err)
	out.waitFor(t, "pty-ready")
	_, err = io.WriteString(terminal, "end-session")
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
