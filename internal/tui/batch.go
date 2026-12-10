package tui

import (
	"fmt"
	"strings"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"feikong-ssh/internal/credential"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type batchForm struct {
	inventory textarea.Model
	hosts     []config.HostImport
	passwords [][]byte
	index     int
	message   string
}

func (m *model) openBatch() tea.Cmd {
	in := textarea.New()
	in.Placeholder = "lab ops@lab.example:2222"
	in.ShowLineNumbers = true
	in.MaxHeight = 0
	m.batch = &batchForm{inventory: in}
	m.resizeBatch()
	return m.batch.inventory.Focus()
}

func (m *model) resizeBatch() {
	m.batch.inventory.SetWidth(max(1, min(m.width, 78)-4))
	m.batch.inventory.SetHeight(max(2, min(15, m.height-11)))
}

func (m *model) closeBatch() {
	if m.batch != nil {
		for _, password := range m.batch.passwords {
			clear(password)
		}
		m.batch = nil
		m.input.Reset()
	}
}

func (m *model) batchInput(msg tea.Msg) tea.Cmd {
	f := m.batch
	if key, ok := msg.(tea.KeyMsg); ok {
		switch key.String() {
		case "esc":
			m.closeBatch()
			return nil
		case "ctrl+s":
			if f.hosts == nil {
				return m.startBatchPasswords()
			}
			if f.index < len(f.hosts) {
				f.passwords[f.index] = []byte(m.input.Value())
				m.input.Reset()
				f.index = len(f.hosts)
				return nil
			}
			return m.saveBatch()
		case "enter":
			if f.hosts != nil && f.index < len(f.hosts) {
				f.passwords[f.index] = []byte(m.input.Value())
				m.input.Reset()
				f.index++
				if f.index < len(f.hosts) {
					return m.setInput("", true)
				}
				return nil
			}
		}
	}
	var cmd tea.Cmd
	if f.hosts == nil {
		f.inventory, cmd = f.inventory.Update(msg)
	} else if f.index < len(f.hosts) {
		m.input, cmd = m.input.Update(msg)
	}
	return cmd
}

func (m *model) startBatchPasswords() tea.Cmd {
	f := m.batch
	hosts, err := m.app.Config.ParseInventory(strings.NewReader(f.inventory.Value()))
	if err != nil {
		f.message = err.Error()
		return nil
	}
	f.inventory.Blur()
	f.hosts = hosts
	f.passwords = make([][]byte, len(hosts))
	f.message = ""
	return m.setInput("", true)
}

func (m *model) saveBatch() tea.Cmd {
	f := m.batch
	start := time.Now()
	err := credential.ImportHosts(m.app.Config, f.hosts, f.passwords)
	logErr := m.app.Record("tui", "import_hosts", core.Details{}, start, err, false)
	if err != nil {
		f.message = err.Error()
		return nil
	}
	m.hosts = m.app.Config.Hosts()
	m.index = 0
	m.filter.Reset()
	m.status = fmt.Sprintf("Saved batch · %d hosts", len(f.hosts))
	if logErr != nil {
		m.status += " · " + logErr.Error()
	}
	m.closeBatch()
	return nil
}

func (m *model) batchView() string {
	f := m.batch
	var lines []string
	heading := "Batch add hosts"
	width := max(1, min(m.width, 78)-4)
	focus := 0
	var hint string
	switch {
	case f.hosts == nil:
		lines = strings.Split(ansi.Hardwrap("One host per line: alias user@host[:port] [SHA256:fingerprint]\nFor existing hosts, enter just the alias. Passwords follow separately.", width, true), "\n")
		focus = len(lines)
		lines = append(lines, strings.Split(f.inventory.View(), "\n")...)
		hint = "Enter New line   Ctrl+S Continue   Esc Cancel"
	case f.index < len(f.hosts):
		h := f.hosts[f.index]
		heading += " · Authentication"
		focus = 2
		lines = append(lines, fmt.Sprintf("SSH password %d / %d · %s", f.index+1, len(f.hosts), h.Alias),
			h.User+"@"+h.Address(), m.input.View(), "Leave blank to keep existing authentication.")
		hint = "Enter Next   Ctrl+S Review batch   Esc Cancel"
	default:
		heading += " · Review"
		count := 0
		for _, p := range f.passwords {
			if len(p) > 0 {
				count++
			}
		}
		lines = append(lines, fmt.Sprintf("Save %d hosts with %d passwords?", len(f.hosts), count), "SSH connections will be opened only when a host is used.")
		hint = "Ctrl+S Save batch   Esc Cancel"
	}
	footer := m.hint(hint)
	if f.message != "" {
		footer = ansi.Hardwrap("Error · "+clean(f.message), max(1, m.width), true) + "\n" + footer
	}
	return m.sheet(heading, lines, focus, footer)
}
