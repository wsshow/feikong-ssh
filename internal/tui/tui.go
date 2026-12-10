package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"feikong-ssh/internal/forward"
	"feikong-ssh/internal/job"
	"feikong-ssh/internal/pool"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type page int

const (
	hostsPage page = iota
	jobsPage
	forwardsPage
	sessionsPage
	pageCount
)

type prompt struct {
	label    string
	secret   bool
	response chan string
}
type forwardResult struct {
	info forward.Info
	err  error
}

type model struct {
	ctx           context.Context
	app           *core.App
	page          page
	hosts         []config.Host
	jobs          []job.Meta
	forwards      []forward.Info
	index         int
	positions     [pageCount]int
	filter        textinput.Model
	filtering     bool
	form          *hostForm
	batch         *batchForm
	deleting      string
	help          bool
	inspected     *config.Host
	width, height int
	status        string
	busy          bool
	input         textinput.Model
	prompt        *prompt
	prompts       pool.Prompts
	ask           func(context.Context, string, bool) (string, error)
	forwardMode   string
	forwardHost   string
	listen        string
	output        *viewport.Model
	send          func(tea.Msg)
	sessions      sync.WaitGroup
	terminal      *terminalPane
	panes         []*terminalPane
	pendingHost   string
	pair          [2]*terminalPane
	zoom          bool
	actions       bool
	history       *historySearch
	attached      bool
	confirmQuit   bool
	confirmClose  *terminalPane
}

func Run(ctx context.Context, a *core.App, in, out *os.File) error {
	ctx, cancel := context.WithCancel(ctx)

	filter := textinput.New()
	filter.Prompt = "Filter › "
	filter.CharLimit = 128
	m := model{ctx: ctx, app: a, filter: filter, width: 80, height: 24, hosts: a.Config.Hosts()}
	if err := a.Record("tui", "list_hosts", core.Details{}, time.Now(), nil, false); err != nil {
		m.status = err.Error()
	}
	p := tea.NewProgram(&m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithAltScreen())
	m.send = p.Send
	defer func() {
		cancel()
		m.sessions.Wait()
		m.closeBatch()
	}()
	m.ask = func(c context.Context, label string, secret bool) (string, error) {
		msg := prompt{label: label, secret: secret, response: make(chan string, 1)}
		p.Send(msg)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-c.Done():
			return "", c.Err()
		case value := <-msg.response:
			return value, nil
		}
	}
	m.prompts = pool.Prompts{
		Confirm: func(c context.Context, addr, fp string) (bool, error) {
			value, err := m.ask(c, fmt.Sprintf("Trust %s with fingerprint %s? [y/N]", addr, fp), false)
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "y", "yes":
				return true, err
			default:
				return false, err
			}
		},
		Secret: func(c context.Context, label string) ([]byte, error) {
			value, err := m.ask(c, label, true)
			return []byte(value), err
		},
	}
	_, err := p.Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (m *model) Init() tea.Cmd { return nil }

func (m *model) filtered() []config.Host {
	query := strings.ToLower(m.filter.Value())
	var result []config.Host
	for _, host := range m.hosts {
		if strings.Contains(strings.ToLower(host.Alias+" "+host.User+"@"+host.Address()), query) {
			result = append(result, host)
		}
	}
	return result
}

func (m *model) refresh() {
	start := time.Now()
	var err error
	switch m.page {
	case jobsPage:
		m.jobs, err = m.app.Jobs.List()
		err = m.app.Record("tui", "job_list", core.Details{}, start, err, false)
	case forwardsPage:
		m.forwards = m.app.Forwards.List()
		err = m.app.Record("tui", "forward_list", core.Details{}, start, nil, false)
	}
	if err != nil {
		m.status = err.Error()
	}
	m.index = min(m.index, max(0, m.count()-1))
}

func (m *model) count() int {
	switch m.page {
	case jobsPage:
		return len(m.jobs)
	case forwardsPage:
		return len(m.forwards)
	case sessionsPage:
		return len(m.panes)
	default:
		return len(m.filtered())
	}
}

func (m *model) promptWidth() int {
	if m.actions {
		return max(1, min(m.width, 66)-7)
	}
	return max(1, m.width-4)
}

func (m *model) setInput(label string, secret bool) tea.Cmd {
	m.input = textinput.New()
	m.input.Prompt = "› "
	m.input.Width = m.promptWidth()
	m.input.Placeholder = label
	m.input.CharLimit = 4096
	if secret {
		m.input.EchoMode = textinput.EchoPassword
	}
	return m.input.Focus()
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.resizePanes()
		if m.history != nil {
			m.history.query.Width = m.promptWidth()
		}
		m.filter.Width = max(1, m.width-30)
		m.input.Width = m.promptWidth()
		if m.batch != nil {
			m.resizeBatch()
		}
		if m.form != nil {
			for i := range m.form.fields {
				m.form.fields[i].Width = m.fieldWidth()
			}
		}
		if m.output != nil {
			m.output.Width, m.output.Height = max(1, m.width-2), max(1, m.height-6)
			if m.inspected != nil {
				m.output.SetContent(strings.Join(m.hostDetails(*m.inspected, m.output.Width, true), "\n"))
			}
		}
		return m, nil
	case prompt:
		m.prompt = &v
		return m, m.setInput("", v.secret)
	case *terminalPane:
		m.panes = append(m.panes, v)
		m.pendingHost, m.busy, m.status = "", false, ""
		m.resume(v)
		return m, nil
	case terminalOutput:
		if slices.Contains(m.panes, v.pane) {
			v.pane.applyOutput(v.data)
		}
		return m, nil
	case sessionEnded:
		m.endSession(v)
		return m, nil
	case forwardResult:
		m.busy, m.prompt = false, nil
		if v.err != nil {
			m.status = v.err.Error()
		} else {
			m.status = "Listening on " + v.info.Listen
			if !m.actions {
				m.switchPage(forwardsPage)
			}
		}
		return m, nil
	case tea.KeyMsg:
		if p := m.confirmClose; p != nil {
			m.confirmClose = nil
			if v.String() == "y" || v.String() == "Y" {
				p.cancel(errors.New("Disconnected locally"))
			}
			return m, nil
		}
		if m.confirmQuit {
			m.confirmQuit = false
			if v.String() == "y" || v.String() == "Y" {
				return m, tea.Quit
			}
			return m, nil
		}
		if m.attached {
			if v.String() == "ctrl+]" {
				m.attached = false
			} else {
				m.terminal.key(v)
			}
			return m, nil
		}
		if v.String() == "ctrl+c" && m.terminal != nil {
			m.confirmQuit = true
			return m, nil
		}
		if v.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.batch != nil {
			return m, m.batchInput(v)
		}
		if m.form != nil {
			return m, m.formInput(v)
		}
		if m.deleting != "" {
			switch v.String() {
			case "y", "Y":
				m.deleteHost()
			case "esc", "n", "N", "enter":
				m.deleting = ""
			}
			return m, nil
		}
		if m.help {
			m.help = false
			return m, nil
		}
		if m.prompt != nil {
			return m, m.promptInput(v)
		}
		if m.busy {
			return m, nil
		}
		if m.forwardMode != "" {
			return m, m.forwardInput(v)
		}
		if m.actions {
			return m, m.actionKey(v)
		}
		if m.output != nil {
			if v.String() == "esc" || v.String() == "q" || (m.inspected != nil && v.String() == "d") {
				m.inspected = nil
				m.output = nil
				return m, nil
			}
			var cmd tea.Cmd
			*m.output, cmd = m.output.Update(v)
			return m, cmd
		}
		if m.filtering {
			if v.String() == "esc" || v.String() == "enter" {
				if v.String() == "esc" {
					m.filter.Reset()
					m.index = 0
				}
				m.filtering = false
				m.filter.Blur()
				return m, nil
			}
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(v)
			m.index = 0
			return m, cmd
		}
		return m, m.key(v.String())
	default:
		var cmd tea.Cmd
		switch {
		case m.batch != nil:
			return m, m.batchInput(msg)
		case m.form != nil:
			return m, m.formInput(msg)
		case m.prompt != nil || m.forwardMode != "":
			m.input, cmd = m.input.Update(msg)
		case m.history != nil:
			m.history.query, cmd = m.history.query.Update(msg)
		case m.filtering:
			m.filter, cmd = m.filter.Update(msg)
		}
		return m, cmd
	}
}

func (m *model) promptInput(key tea.KeyMsg) tea.Cmd {
	switch key.String() {
	case "enter", "esc":
		value := ""
		if key.String() == "enter" {
			value = m.input.Value()
		}
		m.input.Reset()
		m.prompt.response <- value
		m.prompt = nil
		return nil
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		return cmd
	}
}

func (m *model) forwardInput(key tea.KeyMsg) tea.Cmd {
	switch key.String() {
	case "esc":
		m.forwardMode, m.listen = "", ""
	case "enter":
		value := strings.TrimSpace(m.input.Value())
		if value == "" {
			return nil
		}
		if m.listen == "" && m.forwardMode != forward.Dynamic {
			m.listen = value
			return m.setInput("Target such as 127.0.0.1:8000", false)
		}
		host := m.forwardHost
		mode, listen, target := m.forwardMode, m.listen, value
		if mode == forward.Dynamic {
			listen, target = value, ""
		}
		m.forwardMode, m.listen = "", ""
		m.busy, m.status = true, "Opening forward…"
		return func() tea.Msg {
			start := time.Now()
			info, err := m.app.Forwards.Start(m.ctx, m.prompts, host, mode, listen, target)
			err = m.app.Record("tui", "forward_"+mode, core.Details{Host: host, Path: listen}, start, err, false)
			return forwardResult{info, err}
		}
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		return cmd
	}
	return nil
}

func (m *model) key(key string) tea.Cmd {
	switch key {
	case "?":
		m.help = true
	case "b":
		if m.page == hostsPage {
			return m.openBatch()
		}
	case "a":
		if m.page == hostsPage {
			return m.openForm(false)
		}
	case "e", "delete", "D":
		if m.page == hostsPage && m.count() > 0 {
			if key == "e" {
				return m.openForm(true)
			}
			h := m.filtered()[m.index]
			if !m.app.Config.Managed(h.Alias) {
				m.status = "Remove " + h.Alias + " in your OpenSSH config"
				return nil
			}
			m.deleting = h.Alias
		}
	case "q":
		if m.terminal != nil {
			m.confirmQuit = true
			return nil
		}
		return tea.Quit
	case "t", "ctrl+]":
		if m.terminal != nil {
			m.attached = true
			if key == "ctrl+]" {
				m.terminal.key(tea.KeyMsg{Type: tea.KeyCtrlCloseBracket})
			}
		}
	case "h", "j", "f", "w":
		m.status = ""
		m.switchPage(map[string]page{"h": hostsPage, "j": jobsPage, "f": forwardsPage, "w": sessionsPage}[key])
	case " ":
		if m.terminal != nil {
			m.actions = true
			m.status = ""
		}
	case "v":
		if m.page == sessionsPage && len(m.panes) > 1 {
			peer := m.panes[m.index]
			if peer == m.terminal {
				m.status = "Select a second session to compare"
				return nil
			}
			m.pair = [2]*terminalPane{m.terminal, peer}
			m.zoom = false
			m.resume(m.terminal)
		}
	case "r":
		m.status = ""
		m.refresh()
	case "home":
		m.index = 0
	case "end":
		m.index = max(0, m.count()-1)
	case "pgup", "pgdown":
		step := max(1, m.height-7)
		if key == "pgup" {
			step = -step
		}
		m.index = min(max(0, m.count()-1), max(0, m.index+step))
	case "up", "k":
		m.index = max(0, m.index-1)
	case "down":
		m.index = min(max(0, m.count()-1), m.index+1)
	case "/":
		if m.page == hostsPage {
			m.filtering = true
			return m.filter.Focus()
		}
	case "d":
		if m.page == hostsPage && m.count() > 0 {
			h := m.filtered()[m.index]
			m.inspected = &h
			v := viewport.New(max(1, m.width-2), max(1, m.height-6))
			v.SetContent(strings.Join(m.hostDetails(h, v.Width, true), "\n"))
			m.output = &v
		}
	case "l", "s", "R":
		if m.page != hostsPage || m.count() == 0 {
			return nil
		}
		return m.startForward(m.filtered()[m.index].Alias, key)
	case "tab", "z":
		if m.pair[0] != nil {
			m.adjustComparison(key)
		}
	case "x":
		if m.page == sessionsPage && m.count() > 0 {
			m.confirmClose = m.panes[m.index]
		}
		if m.page == forwardsPage && m.count() > 0 {
			f := m.forwards[m.index]
			start := time.Now()
			err := m.app.Forwards.Stop(f.ID)
			if err := m.app.Record("tui", "forward_close", core.Details{Host: f.Host, Path: f.ID}, start, err, false); err != nil {
				m.status = err.Error()
			}
			m.refresh()
		}
	case "enter":
		if m.count() == 0 {
			return nil
		}
		if m.page == jobsPage {
			m.jobOutput()
		}
		if m.page == sessionsPage {
			m.resume(m.panes[m.index])
		}
		if m.page == hostsPage {
			host := m.filtered()[m.index].Alias
			if pane := m.findPane(host); pane != nil {
				m.resume(pane)
				return nil
			}
			m.pendingHost, m.busy, m.status = host, true, "Connecting to "+host+"…"
			size := m.paneSize()
			m.sessions.Go(func() {
				start := time.Now()
				err := m.connect(host, size)
				err = m.app.Record("tui", "ssh", core.Details{Host: host}, start, err, false)
				m.send(sessionEnded{host, err})
			})
		}
	}
	return nil
}

func (m *model) jobOutput() {
	j := m.jobs[m.index]
	start := time.Now()
	res, err := m.app.Jobs.Output(j.ID, 0, 0, 0)
	err = m.app.Record("tui", "job_output", core.Details{Host: j.Host, Path: j.ID}, start, err, false)
	if err != nil {
		m.status = err.Error()
		return
	}
	v := viewport.New(max(1, m.width-2), max(1, m.height-6))
	v.SetContent("stdout\n" + clean(res.Stdout) + "\n\nstderr\n" + clean(res.Stderr))
	m.output = &v
}

var title = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
var selected = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))
var muted = lipgloss.NewStyle().Faint(true)

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

// Wrap between shortcuts so each key stays beside its action on narrow screens.
func (m *model) hint(s string) string {
	width := max(1, m.width)
	var lines []string
	var line string
	for _, shortcut := range strings.Split(s, "   ") {
		if line != "" && ansi.StringWidth(line)+3+ansi.StringWidth(shortcut) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += "   "
		}
		key, action, ok := strings.Cut(shortcut, " ")
		if ok && (len(key) <= 2 || strings.ContainsAny(key, "+/") || slices.Contains([]string{"Enter", "Esc", "Tab", "Space", "Home", "PgUp"}, key)) {
			shortcut = selected.Render(key) + " " + action
		}
		line += shortcut
	}
	lines = append(lines, line)
	return muted.Render(ansi.Hardwrap(strings.Join(lines, "\n"), width, true))
}

func (m *model) View() string {
	if m.confirmClose != nil {
		return title.Render("Disconnect "+oneLineControls(m.confirmClose.host)+"?") + "\n\n" + m.hint("y Disconnect   Any other key Back")
	}
	if m.confirmQuit {
		return title.Render("Disconnect and quit?") + "\n\n" + fmt.Sprintf("%d open SSH session(s).\n", len(m.panes)) + m.hint("y Quit   Any other key Back")
	}
	if m.actions {
		return m.actionsView()
	}
	if m.attached {
		return m.terminalView(true)
	}
	if m.batch != nil {
		return m.batchView()
	}
	if m.form != nil {
		return m.formView()
	}
	if m.output != nil {
		heading := "fkssh · Job output"
		if m.inspected != nil {
			heading = "fkssh · Connection details"
		}
		return title.Render(heading) + "\n\n" + m.output.View() + "\n" + m.hint("↑ ↓ Scroll   Esc Back")
	}
	return m.workspaceView()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
