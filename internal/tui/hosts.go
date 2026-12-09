package tui

import (
	"fmt"
	"strings"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const (
	aliasField = iota
	destinationField
	identityField
)

var fieldNames = []string{"Alias", "SSH destination", "Identity file (optional)"}

type hostForm struct {
	fields  []textinput.Model
	focus   int
	editing bool
	message string
}

func (m *model) fieldWidth() int { return max(1, min(70, m.width-5)) }

func (m *model) openForm(edit bool) tea.Cmd {
	f := &hostForm{editing: edit}
	for _, hint := range []string{"e.g. lab", "user@host or user@host:port", "~/.ssh/id_ed25519"} {
		in := textinput.New()
		in.Prompt = ""
		in.Width = m.fieldWidth()
		in.Placeholder = hint
		in.CharLimit = 4096
		f.fields = append(f.fields, in)
	}
	if edit {
		h := m.filtered()[m.index]
		f.fields[aliasField].SetValue(h.Alias)
		f.fields[destinationField].SetValue(h.User + "@" + h.Address())
		f.fields[identityField].SetValue(h.IdentityFile)
		f.focus = destinationField
	}
	m.form = f
	return f.fields[f.focus].Focus()
}

func (m *model) formInput(msg tea.Msg) tea.Cmd {
	f := m.form
	if key, ok := msg.(tea.KeyMsg); ok {
		switch key.String() {
		case "esc":
			m.form = nil
			return nil
		case "ctrl+s":
			return m.saveForm()
		case "enter", "tab", "shift+tab":
			if key.String() == "enter" && f.focus == identityField {
				return m.saveForm()
			}
			first := aliasField
			if f.editing {
				first = destinationField
			}
			f.fields[f.focus].Blur()
			if key.String() == "shift+tab" {
				f.focus--
				if f.focus < first {
					f.focus = identityField
				}
			} else {
				f.focus++
				if f.focus > identityField {
					f.focus = first
				}
			}
			return f.fields[f.focus].Focus()
		}
	}
	var cmd tea.Cmd
	f.fields[f.focus], cmd = f.fields[f.focus].Update(msg)
	return cmd
}

func (m *model) saveForm() tea.Cmd {
	f := m.form
	alias := strings.TrimSpace(f.fields[aliasField].Value())
	start := time.Now()
	err := m.app.Config.SaveHost(alias, strings.TrimSpace(f.fields[destinationField].Value()), strings.TrimSpace(f.fields[identityField].Value()), f.editing)
	logErr := m.app.Record("tui", "save_host", core.Details{Host: alias}, start, err, false)
	if err != nil {
		f.message = err.Error()
		return nil
	}
	m.form = nil
	m.hosts = m.app.Config.Hosts()
	m.filter.Reset()
	for i, h := range m.hosts {
		if h.Alias == alias {
			m.index = i
			break
		}
	}
	m.status = "Saved " + alias
	if logErr != nil {
		m.status += " · " + logErr.Error()
	}
	return nil
}

func (m *model) deleteHost() {
	alias := m.deleting
	m.deleting = ""
	start := time.Now()
	err := m.app.Config.DeleteHost(alias)
	logErr := m.app.Record("tui", "delete_host", core.Details{Host: alias}, start, err, false)
	if err != nil {
		m.status = err.Error()
		return
	}
	m.hosts = m.app.Config.Hosts()
	m.index = min(m.index, max(0, m.count()-1))
	m.status = "Removed " + alias
	if _, err := m.app.Config.Host(alias); err == nil {
		m.status = "Removed fkssh settings for " + alias + " · OpenSSH entry restored"
	}
	if logErr != nil {
		m.status += " · " + logErr.Error()
	}
}

func (m *model) formView() string {
	f := m.form
	heading := "Add host"
	if f.editing {
		heading = "Edit host"
	}
	lines := []string{title.Render("fkssh · " + heading), muted.Render(ansi.Truncate(clean(m.app.Config.File), max(1, m.width), "…")), ""}
	for i, in := range f.fields {
		label := "  " + fieldNames[i]
		value := in.View()
		if f.editing && i == aliasField {
			value = clean(in.Value())
		}
		if i == f.focus {
			label = selected.Render("› " + fieldNames[i])
		}
		lines = append(lines, label, "  "+value)
		if m.height >= 17 {
			lines = append(lines, "")
		}
	}
	if f.message != "" {
		lines = append(lines, ansi.Hardwrap("Error · "+clean(f.message), max(1, m.width), true))
	}
	actions := "Tab Next field   Ctrl+S Save   Esc Cancel"
	if f.focus == identityField {
		actions = "Enter Save   Shift+Tab Back   Esc Cancel"
	}
	return strings.Join(lines, "\n") + "\n" + m.hint(actions)
}

func (m *model) hostSource(h config.Host) string {
	if m.app.Config.Managed(h.Alias) {
		return "fkssh"
	}
	return "OpenSSH"
}

func (m *model) hostRow(alias, addr, source string) string {
	if m.width < 45 {
		return alias + "  " + addr
	}
	aliasWidth := min(24, max(12, m.width/4))
	name := ansi.Truncate(alias, aliasWidth, "…")
	name += strings.Repeat(" ", max(0, aliasWidth-ansi.StringWidth(name)))
	if m.width < 65 {
		return name + "  " + addr
	}
	width := min(55, m.width-aliasWidth-16)
	dest := ansi.Truncate(addr, width, "…")
	return fmt.Sprintf("%s  %s%s  %s", name, dest, strings.Repeat(" ", max(0, width-ansi.StringWidth(dest))), source)
}
