package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"feikong-ssh/internal/forward"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) switchPage(next page) {
	m.positions[m.page] = m.index
	m.page, m.index = next, m.positions[next]
	m.refresh()
}

func (m *model) findPane(host string) *terminalPane {
	for _, p := range m.panes {
		if p.host == host {
			return p
		}
	}
	return nil
}

func (m *model) resume(p *terminalPane) {
	if !slices.Contains(m.pair[:], p) {
		m.pair, m.zoom = [2]*terminalPane{}, false
	}
	m.terminal, m.attached, m.actions, m.history = p, true, false, nil
	m.resizePanes()
}

func (m *model) endSession(result sessionEnded) {
	if m.pendingHost == result.host {
		m.pendingHost, m.busy, m.prompt = "", false, nil
	}
	if p := m.findPane(result.host); p != nil {
		i := slices.Index(m.panes, p)
		m.panes = slices.Delete(m.panes, i, i+1)
		if slices.Contains(m.pair[:], p) {
			m.pair, m.zoom = [2]*terminalPane{}, false
		}
		if m.confirmClose == p {
			m.confirmClose = nil
		}
		if m.terminal == p {
			if m.actions && m.forwardMode != "" {
				m.forwardMode, m.listen = "", ""
				m.input.Reset()
			}
			// Returning to local navigation prevents keystrokes intended for the
			// disconnected shell from being sent to a different machine.
			m.terminal, m.attached, m.actions, m.history = nil, false, false, nil
			if len(m.panes) > 0 {
				m.terminal = m.panes[len(m.panes)-1]
			}
		}
		if m.page == sessionsPage && i < m.index {
			m.index--
		}
		m.index = min(m.index, max(0, m.count()-1))
		m.resizePanes()
	}
	if len(m.panes) == 0 {
		m.confirmQuit = false
	}
	if !m.busy {
		m.status = "Session ended · " + result.host
		if result.err != nil {
			m.status = result.host + " · " + result.err.Error()
		}
	}
}

func (m *model) splitVisible() bool {
	return m.pair[0] != nil && !m.zoom && m.width >= 81 && m.height >= 4
}

func (m *model) resizePanes() {
	for _, p := range m.panes {
		size := m.paneSize()
		if m.splitVisible() {
			left := (m.width - 1) / 2
			switch p {
			case m.pair[0]:
				size.cols = left
			case m.pair[1]:
				size.cols = m.width - left - 1
			}
		}
		p.resize(size)
	}
}

func (m *model) terminalView(cursor bool) string {
	if !m.splitVisible() {
		return m.terminal.render(m.width, m.height, cursor, "SSH")
	}
	var sides [2]string
	for i, p := range m.pair {
		label := "SSH"
		if p == m.terminal {
			label = "▶ SSH"
		}
		sides[i] = p.render(p.screen.Width(), m.height, cursor && p == m.terminal, label)
	}
	gutter := edge.Render(strings.TrimSuffix(strings.Repeat("│\n", m.height), "\n"))
	return lipgloss.JoinHorizontal(lipgloss.Top, sides[0], gutter, sides[1])
}

func (m *model) startForward(host, key string) tea.Cmd {
	m.forwardHost, m.listen = host, ""
	m.forwardMode = map[string]string{"l": forward.Local, "s": forward.Dynamic, "R": forward.Remote}[key]
	return m.setInput("Listen address or port", false)
}

type historySearch struct {
	query   textinput.Model
	lines   []string // newest first, from a single snapshot of this pane
	matches []int
	index   int
}

func (s *historySearch) filter() {
	query := strings.ToLower(s.query.Value())
	s.matches = s.matches[:0]
	for i, line := range s.lines {
		if strings.Contains(strings.ToLower(line), query) {
			s.matches = append(s.matches, i)
		}
	}
	s.index = 0
}

func (s *historySearch) updateQuery(msg tea.Msg) tea.Cmd {
	old := s.query.Value()
	var cmd tea.Cmd
	s.query, cmd = s.query.Update(msg)
	if s.query.Value() != old {
		s.filter()
	}
	return cmd
}

// Keep the matching text visible even when the shell line is wider than the panel.
func (s *historySearch) excerpt(match, width int) string {
	line := oneLineControls(s.lines[match])
	query := strings.ToLower(s.query.Value())
	lower := strings.ToLower(line)
	index := strings.Index(lower, query)
	if index <= 0 || ansi.StringWidth(line) <= width {
		return line
	}
	prefixRunes := utf8.RuneCountInString(lower[:index])
	before := ansi.StringWidth(string([]rune(line)[:prefixRunes]))
	if before+ansi.StringWidth(query) <= width {
		return line
	}
	return ansi.TruncateLeft(line, max(0, before-min(8, width/4)), "…")
}

func (m *model) openHistory() tea.Cmd {
	p := m.terminal
	s := &historySearch{query: textinput.New()}
	s.query.Width = m.promptWidth()
	s.query.Prompt, s.query.Placeholder, s.query.CharLimit = "/ ", "Find in terminal output", 128
	s.lines = strings.Split(ansi.Strip(p.screen.Render()), "\n")
	slices.Reverse(s.lines)
	if !p.screen.IsAltScreen() {
		h := p.screen.Scrollback()
		for i := h.Len() - 1; i >= 0; i-- {
			s.lines = append(s.lines, h.Line(i).String())
		}
	}
	s.lines = slices.DeleteFunc(s.lines, func(line string) bool { return strings.TrimSpace(line) == "" })
	s.filter()
	m.history = s
	return s.query.Focus()
}

func (m *model) actionKey(key tea.KeyMsg) tea.Cmd {
	if s := m.history; s != nil {
		switch key.String() {
		case "esc":
			m.history = nil
		case "up":
			s.index = max(0, s.index-1)
		case "down":
			s.index = min(max(0, len(s.matches)-1), s.index+1)
		default:
			return s.updateQuery(key)
		}
		return nil
	}
	switch key.String() {
	case "esc", "t":
		m.resume(m.terminal)
	case "h", "j", "f", "w":
		m.actions = false
		return m.key(key.String())
	case "/":
		return m.openHistory()
	case "l", "s", "R":
		return m.startForward(m.terminal.host, key.String())
	case "tab", "z":
		m.adjustComparison(key.String())
	case "v":
		m.pair = [2]*terminalPane{}
		m.resume(m.terminal)
	}
	return nil
}

func (m *model) adjustComparison(key string) {
	if m.pair[0] == nil {
		return
	}
	next := m.terminal
	switch key {
	case "z":
		m.zoom = !m.zoom
	case "tab":
		next = m.pair[0]
		if next == m.terminal {
			next = m.pair[1]
		}
	}
	m.resume(next)
}

// The action panel covers the rendered frame. Opening it never changes the SSH PTY.
func (m *model) actionsView() string {
	width, height := max(1, m.width), max(1, m.height)
	boxWidth := min(width, 66)
	contentWidth := max(1, boxWidth-4)
	heading := "Session actions · " + oneLineControls(m.terminal.host)
	lines := []string{}
	hint := "Esc Return to shell"
	switch {
	case m.prompt != nil:
		heading = "SSH authentication"
		lines = strings.Split(ansi.Hardwrap(clean(m.prompt.label), contentWidth, true), "\n")
		lines = append(lines, m.input.View())
		hint = "Enter Submit   Esc Cancel"
	case m.busy:
		lines = append(lines, clean(m.status))
		hint = ""
	case m.forwardMode != "":
		heading = m.forwardMode + " forward · " + oneLineControls(m.forwardHost)
		lines = append(lines, m.input.View())
		hint = "Enter Continue   Esc Cancel"
	case m.history != nil:
		s := m.history
		heading = "Find output · " + oneLineControls(m.terminal.host)
		lines = append(lines, s.query.View(), fmt.Sprintf("%d matching lines · newest first", len(s.matches)))
		rows := max(1, min(11, height-7))
		start := max(0, s.index-rows+1)
		for i := start; i < min(start+rows, len(s.matches)); i++ {
			line := s.excerpt(s.matches[i], contentWidth-2)
			if i == s.index {
				line = activeRow.Render(padded("› "+line, contentWidth))
			} else {
				line = "  " + line
			}
			lines = append(lines, line)
		}
		hint = "↑ ↓ Browse   Esc Actions"
	default:
		lines = append(lines, "w   Switch or compare sessions", "/   Search this terminal’s output", "l   Local forward", "s   SOCKS5 forward", "R   Remote forward")
		if m.pair[0] != nil {
			lines = append(lines, "Tab Switch input to other host", "z   Zoom / restore split", "v   End comparison")
		}
		if m.status != "" {
			lines = append(lines, clean(m.status))
		}
	}
	if hint != "" {
		lines = append(lines, "", muted.Render(hint))
	}
	if width < 55 || height < len(lines)+4 {
		return docked(title.Render(heading)+"\n"+strings.Join(lines, "\n"), "", width, height)
	}
	box := panel(heading, lines, boxWidth)
	bg := strings.Split(m.terminalView(false), "\n")
	fg := strings.Split(box, "\n")
	x, y := (width-boxWidth)/2, (height-len(fg))/2
	for i, line := range fg {
		row := padded(bg[y+i], width)
		bg[y+i] = ansi.Cut(row, 0, x) + "\x1b[0m" + line + "\x1b[0m" + ansi.Cut(row, x+boxWidth, width)
	}
	return strings.Join(bg, "\n")
}
