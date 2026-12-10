package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"feikong-ssh/internal/credential"

	"charm.land/cvt"
	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/crypto/ssh"
)

type paneSize struct{ cols, rows int }

func (m *model) paneSize() paneSize { return paneSize{max(1, m.width), max(1, m.height-1)} }

type terminalPane struct {
	host          string
	cancel        context.CancelCauseFunc
	screen        *cvt.Emulator
	historyOffset int
	sizes         chan paneSize
	send          func(tea.Msg)
}
type terminalOutput struct {
	pane *terminalPane
	data []byte
}
type sessionEnded struct {
	host string
	err  error
}

// Bubble Tea owns the screen. SSH's stdout and stderr writers hand it complete
// chunks, including control sequences split across successive writes.
func (p *terminalPane) Write(data []byte) (int, error) {
	p.send(terminalOutput{p, bytes.Clone(data)})
	return len(data), nil
}

func (p *terminalPane) applyOutput(data []byte) {
	before := p.screen.ScrollbackLen()
	_, _ = p.screen.Write(data)
	if p.screen.IsAltScreen() {
		p.historyOffset = 0
	} else if p.historyOffset > 0 {
		after := p.screen.ScrollbackLen()
		p.historyOffset = max(0, min(after, p.historyOffset+after-before))
	}
}

func (m *model) connect(host string, size paneSize) error {
	ctx, cancel := context.WithCancelCause(m.ctx)
	defer cancel(nil)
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
	session, lease, err := m.app.Pool.Session(ctx, host, prompts)
	if err != nil {
		return err
	}
	defer lease.Release()
	defer session.Close()
	stop := lease.Watch(ctx, session)
	defer stop()
	for _, item := range passwords {
		answer, err := m.ask(ctx, item.account.SavePrompt(), false)
		if err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
			if err := item.account.Save(m.app.Config.Dir, item.password); err != nil {
				_, _ = m.ask(ctx, "Could not save SSH password: "+err.Error()+". Press Enter to continue.", false)
			}
		}
	}
	return m.runPane(ctx, cancel, host, size, session)
}

func (m *model) runPane(ctx context.Context, cancel context.CancelCauseFunc, host string, size paneSize, session *ssh.Session) error {
	if err := session.RequestPty("xterm-256color", size.rows, size.cols, ssh.TerminalModes{}); err != nil {
		return err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return err
	}
	pane := &terminalPane{host: host, cancel: cancel, screen: cvt.NewEmulator(size.cols, size.rows), sizes: make(chan paneSize, 1), send: m.send}
	session.Stdout, session.Stderr = pane, pane
	var workers sync.WaitGroup
	// Keep consuming emulator replies even when the remote program stops reading.
	// A bounded backlog lets the user still navigate or close a stalled terminal.
	input := make(chan []byte, 64)
	workers.Go(func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := pane.screen.Read(buf)
			if n > 0 {
				select {
				case input <- bytes.Clone(buf[:n]):
				default:
					cancel(errors.New("SSH input backlog exceeded"))
					_ = pane.screen.Close()
					return
				}
			}
			if err != nil {
				return
			}
		}
	})
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-input:
				if _, err := stdin.Write(data); err != nil {
					cancel(err)
					_ = pane.screen.Close()
					return
				}
			}
		}
	})
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case size := <-pane.sizes:
				if err := session.WindowChange(size.rows, size.cols); err != nil {
					cancel(err)
					return
				}
			}
		}
	})
	defer func() {
		_ = pane.screen.Close()
		cancel(nil)
		workers.Wait()
	}()
	m.send(pane)
	if err := session.Shell(); err != nil {
		return err
	}
	err = session.Wait()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

func (p *terminalPane) resize(size paneSize) {
	if p.screen.Width() == size.cols && p.screen.Height() == size.rows {
		return
	}
	p.screen.Resize(size.cols, size.rows)
	// Only the latest pending size matters to the remote PTY.
	select {
	case <-p.sizes:
	default:
	}
	p.sizes <- size
}

func (p *terminalPane) key(key tea.KeyMsg) {
	if !key.Alt && !key.Paste && !p.screen.IsAltScreen() {
		step := max(1, p.screen.Height()-1)
		switch key.Type {
		case tea.KeyCtrlPgUp:
			p.historyOffset = min(p.screen.ScrollbackLen(), p.historyOffset+step)
			return
		case tea.KeyCtrlPgDown:
			p.historyOffset = max(0, p.historyOffset-step)
			return
		case tea.KeyEsc:
			if p.historyOffset > 0 {
				p.historyOffset = 0
				return
			}
		}
	}
	p.historyOffset = 0
	if key.Paste {
		p.screen.Paste(string(key.Runes))
		return
	}
	if key.Type >= 0 || key.Type == tea.KeyRunes || key.Type == tea.KeySpace {
		text := string(key.Runes)
		if key.Type >= 0 {
			text = string(byte(key.Type))
		} else if key.Type == tea.KeySpace {
			text = " "
		}
		if key.Alt {
			text = "\x1b" + text
		}
		p.screen.SendText(text)
		return
	}
	var event cvt.KeyPressEvent
	name := key.String()
	for _, part := range strings.Split(name, "+") {
		switch part {
		case "alt":
			event.Mod |= cvt.ModAlt
		case "ctrl":
			event.Mod |= cvt.ModCtrl
		case "shift":
			event.Mod |= cvt.ModShift
		default:
			event.Code = specialKeys[part]
		}
	}
	if key.Type <= tea.KeyF13 && key.Type >= tea.KeyF20 {
		event.Mod |= cvt.ModShift
		event.Code = cvt.KeyF1 + rune(tea.KeyF13-key.Type)
	} else if key.Type <= tea.KeyF1 && key.Type >= tea.KeyF12 {
		event.Code = cvt.KeyF1 + rune(tea.KeyF1-key.Type)
	}
	if event.Code != 0 {
		p.screen.SendKey(event)
	}
}

var specialKeys = map[string]rune{
	"up": cvt.KeyUp, "down": cvt.KeyDown, "left": cvt.KeyLeft, "right": cvt.KeyRight,
	"home": cvt.KeyHome, "end": cvt.KeyEnd, "pgup": cvt.KeyPgUp, "pgdown": cvt.KeyPgDown,
	"insert": cvt.KeyInsert, "delete": cvt.KeyDelete, "tab": cvt.KeyTab,
}

func (p *terminalPane) render(width, height int, focused bool, label string) string {
	// The parent renderer hides the physical cursor. Invert the cell under
	// the emulated cursor for this frame, preserving its glyph and colors.
	if focused && !p.screen.CursorHidden() && p.historyOffset == 0 {
		pos := p.screen.CursorPosition()
		cell := p.screen.CellAt(pos.X, pos.Y)
		for cell != nil && cell.Width == 0 && pos.X > 0 {
			pos.X--
			cell = p.screen.CellAt(pos.X, pos.Y)
		}
		if cell != nil {
			cell.Style.Attrs ^= uv.AttrReverse
			defer func() { cell.Style.Attrs ^= uv.AttrReverse }()
		}
	}
	body := p.screen.Render()
	hint := "Ctrl+] Workspace"
	if width >= 78 {
		hint += "   then Space Actions"
	}
	if width >= 105 && !p.screen.IsAltScreen() {
		hint += "   Ctrl+PgUp History"
	}
	if n := min(p.historyOffset, p.screen.ScrollbackLen()); n > 0 && !p.screen.IsAltScreen() {
		rows := strings.Split(body, "\n")
		history := p.screen.Scrollback()
		visible := min(n, len(rows))
		copy(rows[visible:], rows[:len(rows)-visible])
		for i := range visible {
			line := history.Line(history.Len() - n + i)
			rows[i] = ansi.Truncate(line.Render(), width, "")
		}
		body = strings.Join(rows, "\n")
		hint = fmt.Sprintf("History ↑%d   Esc Live   Ctrl+PgDn ↓", n)
	}
	if height < 2 {
		return body
	}
	host := clipped(oneLineControls(p.host), max(4, width/2-5))
	bar := fmt.Sprintf(" %s · %s   %s", label, host, hint)
	return body + "\n" + sessionBar.Width(max(1, width)).Render(ansi.Truncate(bar, max(1, width), "…"))
}
