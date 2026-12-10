package tui

import (
	"fmt"
	"strings"
	"testing"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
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
