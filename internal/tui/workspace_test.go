package tui

import (
	"fmt"
	"strings"
	"testing"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestDirectoryKeepsSelectionVisibleOnResize(t *testing.T) {
	m := model{app: &core.App{Config: &config.Config{}}}
	for i := range 48 {
		m.hosts = append(m.hosts, config.Host{Alias: fmt.Sprintf("lab-%02d", i), User: "运维", Hostname: "host.example", Port: 22, Jump: []string{"gateway"}})
	}
	m.index = len(m.hosts) - 1
	for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 24}, {Width: 68, Height: 14}, {Width: 36, Height: 12}} {
		m.Update(size)
		view := ansi.Strip(m.View())
		if !strings.Contains(view, "› lab-47") || !strings.Contains(view, "Enter Connect") {
			t.Fatalf("selection or action missing:\n%s", view)
		}
		if strings.Contains(view, "Connection details") != (size.Width >= 100) {
			t.Fatalf("unexpected inspector at width %d", size.Width)
		}
		lines := strings.Split(view, "\n")
		if len(lines) > size.Height {
			t.Errorf("got %d rows for %v", len(lines), size)
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > size.Width {
				t.Errorf("line too wide for %v: %q", size, line)
			}
		}
	}
	m.key("d")
	if got := m.View(); !strings.Contains(got, "gateway") || !strings.Contains(got, "lab-47") {
		t.Fatalf("inspector lost host: %s", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if !strings.Contains(m.View(), "› lab-47") {
		t.Fatal("inspector did not return to selection")
	}
}

func TestDirectoryDockStaysAtBottom(t *testing.T) {
	m := model{width: 80, height: 24, app: &core.App{Config: &config.Config{}}, hosts: []config.Host{{Alias: "prod"}, {Alias: "dev"}}}
	m.filter = textinput.New()
	for _, query := range []string{"", "prod", "missing"} {
		m.filter.SetValue(query)
		lines := strings.Split(ansi.Strip(m.View()), "\n")
		if len(lines) != 24 || !strings.Contains(lines[23], "? Keys") || !strings.Contains(lines[1], "/ 2 hosts") {
			t.Fatalf("query %q:\n%s", query, m.View())
		}
	}
}

func TestNarrowEditorKeepsFocusedFieldAndSaveAction(t *testing.T) {
	m := model{width: 36, height: 8, app: &core.App{Config: &config.Config{}}}
	m.openForm(false)
	m.formInput(tea.KeyMsg{Type: tea.KeyTab})
	m.formInput(tea.KeyMsg{Type: tea.KeyTab})
	m.form.fields[identityField].SetValue("identity-key")
	frame := strings.Split(ansi.Strip(m.View()), "\n")
	if len(frame) != 8 || !strings.Contains(strings.Join(frame, "\n"), "identity-key") || !strings.Contains(strings.Join(frame[len(frame)-2:], "\n"), "Enter Save") {
		t.Fatalf("narrow editor lost the active field or its action: %q", frame)
	}
}
