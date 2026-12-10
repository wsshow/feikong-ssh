package tui

import (
	"fmt"
	"strings"

	"feikong-ssh/internal/config"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	accent     = lipgloss.AdaptiveColor{Light: "#075985", Dark: "#7dd3fc"}
	edge       = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#64748b", Dark: "#647d91"})
	activeRow  = lipgloss.NewStyle().Bold(true).Foreground(accent).Background(lipgloss.AdaptiveColor{Light: "#e0f2fe", Dark: "#163347"})
	sessionBar = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#e0f2fe")).Background(lipgloss.Color("#19405a"))
)

func clipped(s string, width int) string { return ansi.Truncate(s, max(1, width), "…") }
func padded(s string, width int) string {
	s = clipped(s, width)
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}
func panel(heading string, lines []string, width int) string {
	caption := clipped(" "+heading+" ", width-4)
	top := edge.Render("╭─") + title.Render(caption) + edge.Render(strings.Repeat("─", max(0, width-3-ansi.StringWidth(caption)))+"╮")
	rows := []string{top}
	for _, line := range lines {
		rows = append(rows, edge.Render("│")+" "+padded(line, width-4)+" "+edge.Render("│"))
	}
	rows = append(rows, edge.Render("╰"+strings.Repeat("─", width-2)+"╯"))
	return strings.Join(rows, "\n")
}

func (m *model) workspaceView() string {
	name := []string{"Hosts", "Jobs", "Forwards"}[m.page]
	heading := title.Render("fkssh · " + name)
	if m.deleting != "" {
		return heading + "\n\n" + ansi.Hardwrap("Remove fkssh settings for "+clean(m.deleting)+"?", max(1, m.width), true) + "\n\n" + m.hint("y Remove   Enter / Esc Cancel")
	}
	hints := []string{
		"Enter Connect   / Filter   a Add   b Batch add   e Edit   D Delete   d Details   l Local   s SOCKS5   R Remote",
		"Enter Output   r Refresh", "x Close   r Refresh",
	}
	if m.help {
		keys := "h Hosts   j Jobs   f Forwards   q Quit"
		if m.terminal != nil {
			keys += "   t Resume shell   Ctrl+] Send Ctrl+] and resume"
		}
		return heading + "\n\n" + title.Render("Keyboard shortcuts") + "\n\n" + m.hint(keys) + "\n" + m.hint("↑ ↓ Select   "+hints[m.page]) + "\n\n" + m.hint("Press any key to return")
	}
	tabs := []string{"h Hosts", "j Jobs", "f Forwards"}
	tabs[m.page] = activeRow.Render("[" + tabs[m.page] + "]")
	nav := strings.Join(tabs, "   ") + "   " + muted.Render("q Quit")
	lines := []string{clipped(heading, m.width), ansi.Hardwrap(nav, max(1, m.width), true)}
	if m.page == hostsPage && (m.filtering || m.filter.Value() != "") {
		lines = append(lines, m.filter.View())
	}
	footer := m.workspaceFooter(hints[m.page])
	room := m.height - lipgloss.Height(strings.Join(lines, "\n")) - lipgloss.Height(footer) - 2
	if m.height >= 16 {
		lines = append(lines, "")
		room--
	}
	width := max(1, m.width)
	listWidth := width
	hosts := m.filtered()
	var details []string
	split := m.page == hostsPage && len(hosts) > 0 && width >= 100 && room >= 8
	if split {
		sideWidth := min(44, max(32, width/3))
		listWidth -= sideWidth + 1
		details = m.hostDetails(hosts[m.index], sideWidth-4, false)
		details = details[:min(len(details), max(1, room-2))]
	}
	content := m.listView(hosts, listWidth, room, len(details))
	if split {
		content = lipgloss.JoinHorizontal(lipgloss.Top, content, " ", panel("Connection details", details, width-listWidth-1))
	}
	lines = append(lines, content)
	if m.height >= 16 {
		lines = append(lines, "")
	}
	lines = append(lines, footer)
	return strings.Join(lines, "\n")
}

var inlineWhitespace = strings.NewReplacer("\n", " ", "\t", " ")

func (m *model) listView(hosts []config.Host, width, room, minRows int) string {
	boxed := width >= 24 && room >= 4
	contentWidth := width
	if boxed {
		contentWidth -= 4
		room -= 2
	}
	count := []int{len(hosts), len(m.jobs), len(m.forwards)}[m.page]
	var body []string
	if m.page == hostsPage && count > 0 && room >= 2 {
		body = append(body, muted.Render("  "+hostRow("ALIAS", "DESTINATION", "SOURCE", contentWidth-2)))
		room--
	}
	if count == 0 {
		empty := []string{"No saved hosts. Press a to add one.", "No background jobs.", "No active forwards."}[m.page]
		if m.page == hostsPage && m.filter.Value() != "" {
			empty = "No matches. Press / to change the filter."
		}
		body = strings.Split(ansi.Hardwrap(empty, contentWidth, true), "\n")
	}
	budget := max(1, room)
	start := max(0, m.index-budget+1)
	for i := start; i < min(count, start+budget); i++ {
		var row string
		switch m.page {
		case hostsPage:
			h := hosts[i]
			row = hostRow(h.Alias, h.User+"@"+h.Address(), m.hostSource(h), contentWidth-2)
		case jobsPage:
			j := m.jobs[i]
			row = fmt.Sprintf("%-10s  %s  %s  ·  %s", j.State, j.Host, oneLine(j.Command), j.ID)
		case forwardsPage:
			f := m.forwards[i]
			row = fmt.Sprintf("%-7s  %s  %s  %s  ·  %s", f.Mode, f.Host, f.Listen, f.Target, f.ID)
		}
		row = oneLineControls(row)
		if i == m.index {
			body = append(body, activeRow.Render(padded("› "+row, contentWidth)))
		} else {
			body = append(body, clipped("  "+row, contentWidth))
		}
	}
	if !boxed {
		return strings.Join(body, "\n")
	}
	for len(body) < minRows {
		body = append(body, "")
	}
	caption := []string{"Host directory", "Background jobs", "Port forwards"}[m.page]
	return panel(fmt.Sprintf("%s · %d", caption, count), body, width)
}

func oneLineControls(s string) string { return inlineWhitespace.Replace(clean(s)) }

func hostRow(alias, addr, source string, width int) string {
	alias, addr = oneLineControls(alias), oneLineControls(addr)
	if width < 30 {
		return clipped(alias+"  "+addr, width)
	}
	aliasWidth := min(24, max(10, width/4))
	prefix := padded(alias, aliasWidth) + "  "
	destWidth := width - aliasWidth - 2
	if width < 57 {
		return prefix + clipped(addr, destWidth)
	}
	return prefix + padded(addr, destWidth-9) + "  " + source
}

func (m *model) hostDetails(h config.Host, width int, full bool) []string {
	access := "Read / write"
	if h.Readonly {
		access = "Read-only"
	}
	via := strings.Join(h.Jump, " → ")
	if via == "" {
		via = "Direct"
	}
	destination := oneLineControls(h.User + "@" + h.Address())
	if full {
		destination = ansi.Hardwrap(destination, width, true)
	} else {
		destination = clipped(destination, width)
	}
	lines := []string{selected.Render(clipped(h.Alias, width)), destination, ""}
	fields := [][2]string{{"Source", m.app.Config.HostSource(h.Alias)}, {"Jump", via}, {"MCP access", access}}
	if h.IdentityFile != "" {
		fields = append(fields, [2]string{"Identity", h.IdentityFile})
	}
	if len(h.RemotePathPrefixes) > 0 {
		fields = append(fields, [2]string{"Paths", strings.Join(h.RemotePathPrefixes, ", ")})
	}
	for _, f := range fields {
		line := muted.Render(f[0]) + "  " + oneLineControls(f[1])
		if full {
			lines = append(lines, strings.Split(ansi.Hardwrap(line, max(1, width), true), "\n")...)
		} else {
			lines = append(lines, clipped(line, width))
		}
	}
	return lines
}

func (m *model) workspaceFooter(keys string) string {
	switch {
	case m.prompt != nil:
		return ansi.Hardwrap(clean(m.prompt.label), max(1, m.width), true) + "\n" + m.input.View()
	case m.forwardMode != "":
		return m.forwardMode + " forward\n" + m.input.View() + "\n" + m.hint("Esc Cancel")
	case m.filtering:
		return m.hint("Type to filter   Enter Apply   Esc Clear")
	case m.busy:
		return clean(m.status)
	}
	if m.page == hostsPage {
		keys = "Enter Connect   / Filter   a Add   b Batch add   d Details"
		if m.count() == 0 {
			keys = "a Add   b Batch add   / Filter"
		}
	}
	keys += "   ? Keys"
	if m.terminal != nil {
		keys = "t Resume " + m.terminal.host + "   " + keys
	}
	footer := m.hint(keys)
	if m.status != "" {
		footer = ansi.Hardwrap(clean(m.status), max(1, m.width), true) + "\n" + footer
	}
	return footer
}
