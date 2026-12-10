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
	heading := title.Render(headingText(m.page))
	if m.deleting != "" {
		return heading + "\n\n" + ansi.Hardwrap("Remove fkssh settings for "+clean(m.deleting)+"?", max(1, m.width), true) + "\n\n" + m.hint("y Remove   Enter / Esc Cancel")
	}
	hints := []string{
		"Enter Connect   / Filter   a Add   b Batch add   e Edit   D Delete   d Details   l Local   s SOCKS5   R Remote",
		"Enter Output   r Refresh", "x Close   r Refresh", "Enter Resume   v Compare   x Disconnect",
	}
	if m.help {
		keys := "h Hosts   w Sessions   j Jobs   f Forwards   q Quit"
		if m.terminal != nil {
			keys += "   t Resume shell   Space Session actions   Ctrl+] Send Ctrl+] and resume"
		}
		return heading + "\n\n" + title.Render("Keyboard shortcuts") + "\n\n" + m.hint(keys) + "\n" + m.hint("↑ ↓ Select   PgUp/PgDn Page   Home/End First/last   "+hints[m.page]) + "\n\n" + m.hint("Press any key to return")
	}
	tabs := []string{"h Hosts", "j Jobs", "f Forwards", fmt.Sprintf("w Sessions (%d)", len(m.panes))}
	tabs[m.page] = activeRow.Render("[" + tabs[m.page] + "]")
	nav := strings.Join([]string{tabs[0], tabs[3], tabs[1], tabs[2]}, "   ") + "   " + muted.Render("q Quit")
	width, height := max(1, m.width), max(1, m.height)
	brand := sessionBar.Render(" " + headingText(m.page) + " ")
	var lines []string
	if ansi.StringWidth(nav) > width {
		nav = "h Hosts  w Shells  j Jobs  f Fwds"
	}
	if ansi.StringWidth(brand)+ansi.StringWidth(nav)+4 <= width {
		lines = append(lines, padded(brand, width-ansi.StringWidth(nav))+nav)
	} else {
		lines = append(lines, clipped(brand, width), clipped(nav, width))
	}
	hosts := m.filtered()
	if m.page == hostsPage {
		count := fmt.Sprintf("%d / %d hosts", len(hosts), len(m.hosts))
		search := muted.Render("/ Filter hosts")
		if m.filtering {
			search = m.filter.View()
		} else if query := m.filter.Value(); query != "" {
			search = "Filter › " + oneLineControls(query)
		}
		if width >= 26 {
			search = padded(search, width-ansi.StringWidth(count)-1) + " " + muted.Render(count)
		}
		lines = append(lines, clipped(search, width))
	}
	footer := m.workspaceFooter(hints[m.page])
	room := max(1, height-len(lines)-lipgloss.Height(footer))
	listWidth := width
	var rail string
	if m.page == hostsPage && len(hosts) > 0 && width >= 100 && room >= 8 {
		side := min(36, width/4)
		detail := m.hostDetails(hosts[m.index], side-4, false)
		rail = panel("Connection details", detail[:min(len(detail), room-2)], side)
		listWidth -= side + 1
	}
	content := m.listView(hosts, listWidth, room)
	if rail != "" {
		content = lipgloss.JoinHorizontal(lipgloss.Top, content, " ", rail)
	}
	lines = append(lines, content)
	return docked(strings.Join(lines, "\n"), footer, width, height)
}

func headingText(p page) string {
	return "fkssh · " + []string{"Hosts", "Jobs", "Forwards", "Sessions"}[p]
}

// Reserve the command area before laying out the scrollable content.
func docked(body, footer string, width, height int) string {
	bottom := strings.Split(footer, "\n")
	if len(bottom) >= height {
		bottom = bottom[:height]
	}
	top := strings.Split(body, "\n")
	room := height - len(bottom)
	top = top[:min(len(top), room)]
	for len(top) < room {
		top = append(top, "")
	}
	lines := append(top, bottom...)
	for i := range lines {
		lines[i] = clipped(lines[i], width)
	}
	return strings.Join(lines, "\n")
}

var inlineWhitespace = strings.NewReplacer("\n", " ", "\t", " ")

func (m *model) listView(hosts []config.Host, width, room int) string {
	boxed := width >= 24 && room >= 4
	contentWidth := width
	if boxed {
		contentWidth -= 4
		room -= 2
	}
	count := []int{len(hosts), len(m.jobs), len(m.forwards), len(m.panes)}[m.page]
	var body []string
	if m.page == hostsPage && count > 0 && room >= 2 {
		body = append(body, muted.Render("  "+hostRow("ALIAS", "DESTINATION", "SOURCE", contentWidth-2)))
		room--
	}
	if count == 0 {
		empty := []string{"No saved hosts. Press a to add one.", "No background jobs.", "No active forwards.", "No open shells. Select a host and press Enter."}[m.page]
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
			alias := h.Alias
			if m.findPane(alias) != nil {
				alias = "● " + alias
			}
			row = hostRow(alias, h.User+"@"+h.Address(), m.hostSource(h), contentWidth-2)
		case sessionsPage:
			p := m.panes[i]
			state := "Open"
			if p == m.terminal {
				state = "Current"
			}
			row = fmt.Sprintf("%-9s  %s", state, p.host)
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

	caption := []string{"Host directory", "Background jobs", "Port forwards", "Open SSH sessions"}[m.page]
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
	lines := []string{selected.Render(clipped(h.Alias, width))}
	fields := [][2]string{{"Route", via}, {"MCP access", access}}
	if full {
		lines = append(lines, destination, "")
		fields = append([][2]string{{"Source", m.app.Config.HostSource(h.Alias)}}, fields...)
	}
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
		return m.forwardMode + " forward · " + oneLineControls(m.forwardHost) + "\n" + m.input.View() + "\n" + m.hint("Esc Cancel")
	case m.filtering:
		return m.hint("Type to filter   Enter Apply   Esc Clear")
	case m.busy:
		return clean(m.status)
	}
	if m.page == hostsPage {
		keys = "Enter Connect   / Filter   a Add   b Batch add   d Details"
		if m.width < 62 {
			keys = "Enter Connect   / Filter"
		}
		if m.count() == 0 {
			keys = "a Add   / Filter"
		}
	}
	keys += "   ? Keys"
	if m.terminal != nil {
		keys = "t Resume " + oneLineControls(m.terminal.host) + "   Space Actions   " + keys
	}
	footer := m.hint(keys)
	if m.status != "" {
		footer = ansi.Hardwrap(clean(m.status), max(1, m.width), true) + "\n" + footer
	}
	return footer
}
