package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"feikong-ssh/internal/credential"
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
)

type prompt struct {
	label    string
	secret   bool
	response chan string
}
type connected struct {
	host  string
	lease *pool.Lease
	err   error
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
	filter        textinput.Model
	filtering     bool
	form          *hostForm
	batch         *batchForm
	deleting      string
	help          bool
	detail        bool
	width, height int
	status        string
	busy          bool
	input         textinput.Model
	prompt        *prompt
	prompts       pool.Prompts
	ask           func(context.Context, string, bool) (string, error)
	forwardMode   string
	listen        string
	output        *viewport.Model
	selected      string
	lease         *pool.Lease
}

func Run(ctx context.Context, a *core.App, in, out *os.File) (string, *pool.Lease, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	filter := textinput.New()
	filter.Prompt = "Filter › "
	filter.CharLimit = 128
	m := model{ctx: ctx, app: a, filter: filter, width: 80, height: 24, hosts: a.Config.Hosts()}
	if err := a.Record("tui", "list_hosts", core.Details{}, time.Now(), nil, false); err != nil {
		m.status = err.Error()
	}
	p := tea.NewProgram(&m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithAltScreen())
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
	final, err := p.Run()
	defer m.closeBatch()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		err = ctx.Err()
	}
	result, ok := final.(*model)
	if !ok {
		return "", nil, err
	}
	return result.selected, result.lease, err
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
	default:
		return len(m.filtered())
	}
}

func (m *model) setInput(label string, secret bool) tea.Cmd {
	m.input = textinput.New()
	m.input.Prompt = "› "
	m.input.Width = max(1, m.width-4)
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
		m.filter.Width = max(1, m.width-12)
		m.input.Width = max(1, m.width-4)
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
		}
		return m, nil
	case prompt:
		m.prompt = &v
		return m, m.setInput("", v.secret)
	case connected:
		m.busy, m.prompt = false, nil
		if v.err != nil {
			m.status = v.err.Error()
			return m, nil
		}
		m.selected, m.lease = v.host, v.lease
		return m, tea.Quit
	case forwardResult:
		m.busy, m.prompt = false, nil
		if v.err != nil {
			m.status = v.err.Error()
		} else {
			m.status = "Listening on " + v.info.Listen
			m.page, m.index = forwardsPage, 0
			m.refresh()
		}
		return m, nil
	case tea.KeyMsg:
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
		if m.output != nil {
			if v.String() == "esc" || v.String() == "q" {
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
		host := m.filtered()[m.index].Alias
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
		return tea.Quit
	case "h", "j", "f":
		switch key {
		case "h":
			m.page = hostsPage
		case "j":
			m.page = jobsPage
		case "f":
			m.page = forwardsPage
		}
		m.index, m.status = 0, ""
		m.refresh()
	case "r":
		m.status = ""
		m.refresh()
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
		if m.page == hostsPage {
			m.detail = !m.detail
		}
	case "l", "s", "R":
		if m.page != hostsPage || m.count() == 0 {
			return nil
		}
		mode := map[string]string{"l": forward.Local, "s": forward.Dynamic, "R": forward.Remote}
		m.forwardMode, m.listen = mode[key], ""
		return m.setInput("Listen address or port", false)
	case "x":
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
		if m.page == hostsPage {
			host := m.filtered()[m.index].Alias
			m.busy, m.status = true, "Connecting to "+host+"…"
			return func() tea.Msg { return m.connect(host) }
		}
	}
	return nil
}

func (m *model) connect(host string) connected {
	start := time.Now()
	type accepted struct {
		account  credential.Account
		password []byte
	}
	var passwords []accepted
	defer func() {
		for _, item := range passwords {
			clear(item.password)
		}
	}()
	prompts := m.prompts
	prompts.PasswordAccepted = func(account credential.Account, password []byte) {
		passwords = append(passwords, accepted{account, bytes.Clone(password)})
	}
	lease, err := m.app.Pool.Acquire(m.ctx, host, prompts)
	if err != nil {
		err = m.app.Record("tui", "ssh", core.Details{Host: host}, start, err, false)
		return connected{host: host, err: err}
	}
	for _, item := range passwords {
		answer, err := m.ask(m.ctx, item.account.SavePrompt(), false)
		if err != nil {
			lease.Release()
			return connected{host: host, err: err}
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
			if err := item.account.Save(m.app.Config.Dir, item.password); err != nil {
				_, _ = m.ask(m.ctx, "Could not save SSH password: "+err.Error()+". Press Enter to continue.", false)
			}
		}
	}
	return connected{host: host, lease: lease}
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
		line += shortcut
	}
	lines = append(lines, line)
	return muted.Render(ansi.Hardwrap(strings.Join(lines, "\n"), width, true))
}

func (m *model) View() string {
	if m.batch != nil {
		return m.batchView()
	}
	if m.form != nil {
		return m.formView()
	}
	if m.output != nil {
		return title.Render("fkssh · Job output") + "\n\n" + m.output.View() + "\n" + m.hint("↑ ↓ Scroll   Esc Back")
	}
	pageName := []string{"Hosts", "Jobs", "Forwards"}[m.page]
	header := title.Render("fkssh · " + pageName)
	if m.deleting != "" {
		return header + "\n\n" + ansi.Hardwrap("Remove fkssh settings for "+clean(m.deleting)+"?", max(1, m.width), true) + "\n\n" + m.hint("y Remove   Enter / Esc Cancel")
	}
	rows, hint, detail := m.rows()
	if m.help {
		return header + "\n\n" + title.Render("Keyboard shortcuts") + "\n\n" + m.hint("h Hosts   j Jobs   f Forwards   q Quit") + "\n" + m.hint("↑ ↓ Select   "+hint) + "\n\n" + m.hint("Press any key to return")
	}
	tabs := []string{"h Hosts", "j Jobs", "f Forwards"}
	tabs[m.page] = selected.Render(tabs[m.page])
	if len(rows) > 0 && m.width >= 40 {
		header += "  " + muted.Render(fmt.Sprintf("%d / %d", m.index+1, len(rows)))
	}
	lines := []string{header, ansi.Wrap(strings.Join(tabs, "   ")+"   "+muted.Render("q Quit"), max(1, m.width), "")}
	if m.height >= 16 {
		lines = append(lines, "")
	}
	if m.page == hostsPage {
		if m.filtering || m.filter.Value() != "" {
			lines = append(lines, m.filter.View())
		}
		if len(rows) > 0 && m.width >= 45 {
			lines = append(lines, muted.Render("  "+m.hostRow("ALIAS", "DESTINATION", "SOURCE")))
		}
	}
	footer := hint
	switch {
	case m.prompt != nil:
		footer = clean(m.prompt.label) + "\n" + m.input.View()
	case m.forwardMode != "":
		footer = m.forwardMode + " forward · " + m.input.Placeholder + "\n" + m.input.View() + "\nEsc Cancel"
	case m.filtering:
		footer = "Type to filter   Enter Apply   Esc Clear"
	case m.busy:
		footer = m.status
	default:
		if m.page == hostsPage {
			footer = "Enter Connect   a Add   b Batch add   e Edit   D Delete   / Filter   ? Keys"
			if len(rows) == 0 {
				footer = "a Add   b Batch add   / Filter   ? Keys"
			}
		}
		footer = m.hint(footer)
		if m.status != "" {
			footer = clean(m.status) + "\n" + footer
		}
	}
	footer = ansi.Hardwrap(footer, max(1, m.width), true)
	if detail != "" {
		footer = ansi.Hardwrap(clean(detail), max(1, m.width), true) + "\n" + footer
	}
	lines = append(lines, muted.Render(strings.Repeat("─", max(1, m.width))))
	budget := max(1, m.height-len(lines)-lipgloss.Height(footer)-1)
	start := max(0, m.index-budget+1)
	if len(rows) == 0 {
		empty := map[page]string{hostsPage: "No saved hosts. Press a to add one.", jobsPage: "No background jobs.", forwardsPage: "No active forwards."}[m.page]
		if m.page == hostsPage && m.filter.Value() != "" {
			empty = "No matches. Press / to change the filter."
		}
		lines = append(lines, ansi.Hardwrap(empty, max(1, m.width), true))
	}
	for i := start; i < min(len(rows), start+budget); i++ {
		row := ansi.Truncate(clean(rows[i]), max(1, m.width-2), "…")
		if i == m.index {
			row = selected.Render("› " + row)
		} else {
			row = "  " + row
		}
		lines = append(lines, row)
	}
	body := strings.Join(lines, "\n")
	gap := max(1, m.height-lipgloss.Height(body)-lipgloss.Height(footer))
	return body + strings.Repeat("\n", gap+1) + footer
}

func (m *model) rows() ([]string, string, string) {
	var rows []string
	switch m.page {
	case jobsPage:
		for _, job := range m.jobs {
			rows = append(rows, fmt.Sprintf("%-10s  %s  %s  ·  %s", job.State, job.Host, oneLine(job.Command), job.ID))
		}
		return rows, "↑ ↓ Select   Enter Output   r Refresh", ""
	case forwardsPage:
		for _, f := range m.forwards {
			rows = append(rows, fmt.Sprintf("%-7s  %s  %s  %s  ·  %s", f.Mode, f.Host, f.Listen, f.Target, f.ID))
		}
		return rows, "↑ ↓ Select   x Close   r Refresh", ""
	default:
		hosts := m.filtered()
		for _, h := range hosts {
			rows = append(rows, m.hostRow(h.Alias, h.User+"@"+h.Address(), m.hostSource(h)))
		}
		var detail string
		if m.detail && len(hosts) > 0 {
			h := hosts[m.index]
			detail = fmt.Sprintf("%s · %s@%s · read-only %t", m.hostSource(h), h.User, h.Address(), h.Readonly)
			if len(h.Jump) > 0 {
				detail += " · via " + strings.Join(h.Jump, " → ")
			}
			if len(h.RemotePathPrefixes) > 0 {
				detail += " · paths " + strings.Join(h.RemotePathPrefixes, ", ")
			}
		}
		return rows, "Enter Connect   a Add   b Batch add   e Edit   D Delete   / Filter   d Details   l Local   s SOCKS5   R Remote", detail
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
