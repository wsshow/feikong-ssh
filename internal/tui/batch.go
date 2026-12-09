package tui

import (
	"errors"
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
	m.batch.inventory.SetWidth(max(10, m.width-2))
	m.batch.inventory.SetHeight(max(2, min(15, m.height-9)))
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
	var hosts []config.HostImport
	seen := map[string]bool{}
	for i, line := range strings.Split(f.inventory.Value(), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) > 3 {
			f.message = fmt.Sprintf("Line %d: enter alias, user@host[:port] and optional SHA256 fingerprint.", i+1)
			return nil
		}
		var target, pin string
		switch len(fields) {
		case 2:
			if strings.HasPrefix(fields[1], "SHA256:") {
				pin = fields[1]
			} else {
				target = fields[1]
			}
		case 3:
			target, pin = fields[1], fields[2]
		}
		h, err := m.app.Config.PrepareImport(fields[0], target, pin)
		if err != nil {
			f.message = fmt.Sprintf("Line %d: %v", i+1, err)
			return nil
		}
		if seen[h.Alias] {
			f.message = fmt.Sprintf("Line %d: duplicate alias %q", i+1, h.Alias)
			return nil
		}
		seen[h.Alias] = true
		hosts = append(hosts, h)
	}
	if len(hosts) == 0 {
		f.message = "Enter at least one host."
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
	err := importBatch(m.app.Config, f.hosts, f.passwords)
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

func importBatch(c *config.Config, hosts []config.HostImport, passwords [][]byte) (err error) {
	var discard []func() error
	defer func() {
		if err != nil {
			for _, remove := range discard {
				err = errors.Join(err, remove())
			}
		}
	}()
	entries := append([]config.HostImport(nil), hosts...)
	for i := range entries {
		if len(passwords[i]) == 0 {
			continue
		}
		remove, err := credential.Stage(c.Dir, &entries[i].Host, passwords[i])
		if err != nil {
			return fmt.Errorf("save credential for %s: %w", entries[i].Alias, err)
		}
		discard = append(discard, remove)
	}
	return c.ImportHosts(entries)
}

func (m *model) batchView() string {
	f := m.batch
	lines := []string{title.Render("fkssh · Batch add hosts"), ""}
	var hint string
	switch {
	case f.hosts == nil:
		lines = append(lines, "One host per line: alias user@host[:port] [SHA256:fingerprint]", "For existing hosts, enter just the alias. Passwords follow separately.", f.inventory.View())
		hint = "Enter New line   Ctrl+S Continue   Esc Cancel"
	case f.index < len(f.hosts):
		h := f.hosts[f.index]
		lines = append(lines, fmt.Sprintf("SSH password %d / %d · %s", f.index+1, len(f.hosts), h.Alias),
			h.User+"@"+h.Address(), m.input.View(), "Leave blank to keep existing authentication.")
		hint = "Enter Next   Ctrl+S Review batch   Esc Cancel"
	default:
		count := 0
		for _, p := range f.passwords {
			if len(p) > 0 {
				count++
			}
		}
		lines = append(lines, fmt.Sprintf("Save %d hosts with %d passwords?", len(f.hosts), count), "SSH connections will be opened only when a host is used.")
		hint = "Ctrl+S Save batch   Esc Cancel"
	}
	if f.message != "" {
		lines = append(lines, "Error · "+clean(f.message))
	}
	return ansi.Hardwrap(strings.Join(lines, "\n"), max(1, m.width), true) + "\n" + m.hint(hint)
}
