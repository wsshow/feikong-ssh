//go:build !windows

package integration

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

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
