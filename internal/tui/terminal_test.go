package tui

import (
	"io"
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestPaneForwardsKeysInRemoteTerminalMode(t *testing.T) {
	pane := &terminalPane{screen: cvt.NewEmulator(32, 4)}
	defer pane.screen.Close()
	_, _ = pane.screen.WriteString("\x1b[?1h\x1b[?2004h")
	result := make(chan string, 1)
	go func() { data, _ := io.ReadAll(pane.screen); result <- string(data) }()
	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyCtrlC}, {Type: tea.KeyEnter}, {Type: tea.KeyUp}, {Type: tea.KeyShiftTab},
		{Type: tea.KeyRunes, Runes: []rune("x"), Alt: true},
		{Type: tea.KeyRunes, Runes: []rune("q\n中文\x1d"), Paste: true},
	} {
		pane.key(key)
	}
	_ = pane.screen.Close()
	select {
	case got := <-result:
		if want := "\x03\r\x1bOA\x1b[Z\x1bx\x1b[200~q\n中文\x1d\x1b[201~"; got != want {
			t.Fatalf("remote received %q, want %q", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("terminal input did not close")
	}
}

func TestPaneKeepsRemoteAltScreenInsideFrame(t *testing.T) {
	p := &terminalPane{host: "lab", screen: cvt.NewEmulator(40, 4)}
	defer p.screen.Close()
	_, _ = p.screen.WriteString("main screen\x1b[?1049h\x1b[2J\x1b[3;5H编辑器\x1b[?25l")
	view := p.view(40, 5)
	lines := strings.Split(ansi.Strip(view), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[2], "    编辑器") || !strings.Contains(lines[4], "Workspace") || strings.Contains(view, "main screen") || strings.Contains(view, "\x1b[?1049h") {
		t.Fatalf("unexpected alternate screen: %q", view)
	}
	_, _ = p.screen.WriteString("\x1b[?1049l")
	if view := p.view(40, 5); !strings.Contains(view, "main screen") || strings.Contains(view, "编辑器") {
		t.Fatalf("primary screen not restored: %q", view)
	}
}

func TestPaneHistoryWhileOutputContinues(t *testing.T) {
	p := &terminalPane{screen: cvt.NewEmulator(40, 3)}
	defer p.screen.Close()
	m := model{terminal: p, attached: true}
	write := func(s string) { m.Update(terminalOutput{p, []byte(s)}) }
	write("first\r\nsecond\r\nthird\r\nfourth\r\nfifth")
	p.key(tea.KeyMsg{Type: tea.KeyCtrlPgUp})
	write("\r\nsixth")
	if got := ansi.Strip(p.view(40, 4)); !strings.HasPrefix(got, "first") || strings.Contains(got, "sixth") || !strings.Contains(got, "Esc Live") {
		t.Fatalf("history moved: %q", got)
	}
	p.key(tea.KeyMsg{Type: tea.KeyEsc})
	if got := p.view(40, 4); !strings.Contains(got, "sixth") || !strings.Contains(got, "Workspace") {
		t.Fatalf("did not resume live view: %q", got)
	}
}
