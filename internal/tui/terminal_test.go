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
	view := p.render(40, 5, true, "SSH")
	lines := strings.Split(ansi.Strip(view), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[2], "    编辑器") || !strings.Contains(lines[4], "Workspace") || strings.Contains(view, "main screen") || strings.Contains(view, "\x1b[?1049h") {
		t.Fatalf("unexpected alternate screen: %q", view)
	}
	_, _ = p.screen.WriteString("\x1b[?1049l")
	if view := p.render(40, 5, true, "SSH"); !strings.Contains(view, "main screen") || strings.Contains(view, "编辑器") {
		t.Fatalf("primary screen not restored: %q", view)
	}
}

func TestPaneHistoryWhileOutputContinues(t *testing.T) {
	p := &terminalPane{screen: cvt.NewEmulator(40, 3)}
	defer p.screen.Close()
	m := model{terminal: p, panes: []*terminalPane{p}, attached: true}
	write := func(s string) { m.Update(terminalOutput{p, []byte(s)}) }
	write("first\r\nsecond\r\nthird\r\nfourth\r\nfifth")
	p.key(tea.KeyMsg{Type: tea.KeyCtrlPgUp})
	write("\r\nsixth")
	if got := ansi.Strip(p.render(40, 4, true, "SSH")); !strings.HasPrefix(got, "first") || strings.Contains(got, "sixth") || !strings.Contains(got, "Esc Live") {
		t.Fatalf("history moved: %q", got)
	}
	p.key(tea.KeyMsg{Type: tea.KeyEsc})
	if got := p.render(40, 4, true, "SSH"); !strings.Contains(got, "sixth") || !strings.Contains(got, "Workspace") {
		t.Fatalf("did not resume live view: %q", got)
	}
}

func TestSessionFocusAcrossResizeAndDisconnect(t *testing.T) {
	m := model{width: 121, height: 18}
	for _, host := range []string{"first", "second", "third"} {
		p := &terminalPane{host: host, screen: cvt.NewEmulator(121, 17), sizes: make(chan paneSize, 1)}
		defer p.screen.Close()
		m.Update(p)
	}
	first, second, third := m.panes[0], m.panes[1], m.panes[2]
	m.Update(terminalOutput{first, []byte("background-only")})
	m.Update(terminalOutput{second, []byte("other-output")})
	m.key("w")
	m.key("v")
	if m.pair != [2]*terminalPane{third, first} || first.screen.Width() != 60 {
		t.Fatal("unexpected split")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlCloseBracket})
	m.key(" ")
	if !strings.Contains(m.View(), "Session actions · third") {
		t.Fatal("missing local menu")
	}
	m.actionKey(tea.KeyMsg{Type: tea.KeyTab})
	if m.terminal != first || m.pair[0] != third {
		t.Fatal("switch changed pane positions")
	}
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	if v := m.View(); strings.Contains(v, "third") || !strings.Contains(v, "background-only") || first.screen.Width() != 36 {
		t.Fatalf("wrong narrow view: %q", v)
	}
	m.Update(tea.WindowSizeMsg{Width: 121, Height: 18})
	m.actionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")})
	if !m.zoom || first.screen.Width() != 121 {
		t.Fatal("zoom did not expand focus")
	}
	m.actionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")})
	if m.zoom || first.screen.Width() != 60 {
		t.Fatal("split did not restore")
	}
	m.pendingHost, m.busy = "missing", true
	m.Update(sessionEnded{host: "missing", err: io.EOF})
	if m.terminal != first || !m.attached || m.busy {
		t.Fatal("failed connection affected live shell")
	}
	m.Update(sessionEnded{host: third.host})
	if !m.attached || m.terminal != first || m.splitVisible() {
		t.Fatal("lost focus after background exit")
	}
	m.Update(sessionEnded{host: first.host})
	if m.attached || m.terminal != second || len(m.panes) != 1 {
		t.Fatal("input moved to another host after disconnect")
	}
}

func TestHistorySearchRevealsWideLineMatch(t *testing.T) {
	m := model{width: 100, height: 15}
	p := &terminalPane{host: "lab", screen: cvt.NewEmulator(100, 14), sizes: make(chan paneSize, 1)}
	defer p.screen.Close()
	m.Update(p)
	m.Update(terminalOutput{p, []byte(strings.Repeat("界", 35) + "Status=READY")})
	m.openHistory()
	m.history.updateQuery(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ready"), Paste: true})
	s := m.history
	if len(s.matches) != 1 || !strings.Contains(clipped(s.excerpt(s.matches[0], 24), 24), "READY") {
		t.Fatal("search hid the matching part of a long terminal line")
	}
}
