package shell

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
	"github.com/muesli/cancelreader"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func Terminal(in, out *os.File) bool {
	return term.IsTerminal(int(in.Fd())) && term.IsTerminal(int(out.Fd()))
}

func termType() string {
	if t := os.Getenv("TERM"); t != "" && t != "dumb" {
		return t
	}
	return "xterm-256color"
}

func Interactive(ctx context.Context, p *pool.Pool, prompts pool.Prompts, host string, in, out, errOut *os.File, onConnected func(context.Context, config.Host)) (int, error) {
	if !Terminal(in, out) {
		return 1, policy.Fail("not_supported", "interactive SSH requires terminal input and output")
	}
	session, lease, err := p.Session(ctx, host, prompts)
	if err != nil {
		return 1, err
	}
	defer lease.Release()
	defer session.Close()
	stop := lease.Watch(ctx, session)
	defer stop()
	fd := int(out.Fd())
	width, height, err := term.GetSize(fd)
	if err != nil {
		return 1, err
	}
	if err := session.RequestPty(termType(), height, width, ssh.TerminalModes{}); err != nil {
		return 1, err
	}
	if onConnected != nil {
		onConnected(ctx, lease.Host)
		if err := ctx.Err(); err != nil {
			return 1, err
		}
	}
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return 1, err
	}
	defer term.Restore(int(in.Fd()), state)
	restoreOutput, err := prepareOutput(out)
	if err != nil {
		return 1, err
	}
	defer restoreOutput()
	reader, err := cancelreader.NewReader(in)
	if err != nil {
		return 1, err
	}
	defer reader.Close()
	writer, err := session.StdinPipe()
	if err != nil {
		return 1, err
	}
	session.Stdout, session.Stderr = out, errOut
	if err := session.Shell(); err != nil {
		return 1, err
	}
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(writer, reader)
		_ = writer.Close()
		close(copied)
	}()
	defer func() {
		if reader.Cancel() {
			<-copied
		}
	}()
	resizeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go resize(resizeCtx, session, fd, width, height)
	err = session.Wait()
	if ctx.Err() != nil {
		return 1, ctx.Err()
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return exit.ExitStatus(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// Poll console dimensions for both POSIX terminals and Windows consoles.
func resize(ctx context.Context, session *ssh.Session, fd, width, height int) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w, h, err := term.GetSize(fd)
			if err == nil && (w != width || h != height) {
				if err := session.WindowChange(h, w); err != nil {
					return
				}
				width, height = w, h
			}
		}
	}
}

type Manager struct {
	config   *config.Config
	pool     *pool.Pool
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	sessions map[string]*managed
	opening  int
}

type managed struct {
	session *ssh.Session
	lease   *pool.Lease
	host    string
	stdin   io.WriteCloser
	mu      sync.Mutex
	last    time.Time
	closed  bool
	buffer  ring
	writer  chan struct{}
}

func (s *managed) stop() error {
	s.mu.Lock()
	s.closed = true
	s.last = time.Now()
	s.mu.Unlock()
	err := s.session.Close()
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func New(c *config.Config, p *pool.Pool) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{config: c, pool: p, ctx: ctx, cancel: cancel, sessions: make(map[string]*managed)}
	go m.reap()
	return m
}

func (m *Manager) Open(ctx context.Context, p pool.Prompts, host string, cols, rows int) (string, error) {
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	if cols < 1 || rows < 1 || cols > 65535 || rows > 65535 {
		return "", policy.Fail("policy_denied", "invalid PTY dimensions")
	}
	m.mu.Lock()
	if len(m.sessions)+m.opening >= m.config.Defaults.MaxShellSessions {
		var oldest string
		var last time.Time
		for id, s := range m.sessions {
			s.mu.Lock()
			if s.closed && (oldest == "" || s.last.Before(last)) {
				oldest, last = id, s.last
			}
			s.mu.Unlock()
		}
		if oldest == "" {
			m.mu.Unlock()
			return "", policy.Fail("policy_denied", "shell session limit reached")
		}
		delete(m.sessions, oldest)
	}
	m.opening++
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.opening--; m.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(m.config.Defaults.ConnectTimeout))
	defer cancel()
	stopManager := context.AfterFunc(m.ctx, cancel)
	defer stopManager()
	session, lease, err := m.pool.Session(ctx, host, p)
	if err != nil {
		return "", err
	}
	established := false
	defer func() {
		if !established {
			_ = session.Close()
			lease.Release()
		}
	}()
	stop := lease.Watch(ctx, session)
	defer stop()
	if err := session.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{}); err != nil {
		return "", err
	}
	w, err := session.StdinPipe()
	if err != nil {
		return "", err
	}
	s := &managed{session: session, lease: lease, host: host, stdin: w, last: time.Now(),
		buffer: ring{capacity: m.config.Defaults.ShellBufferBytes}, writer: make(chan struct{}, 1)}
	session.Stdout, session.Stderr = &s.buffer, &s.buffer
	if err := session.Shell(); err != nil {
		return "", err
	}
	stop()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return "", io.ErrClosedPipe
	}
	id := rand.Text()
	m.sessions[id] = s
	m.mu.Unlock()
	established = true
	go func() {
		defer lease.Release()
		_ = session.Wait()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
	}()
	return id, nil
}

func (m *Manager) lookup(id string) (*managed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil {
		return s, nil
	}
	return nil, policy.Fail("not_supported", "unknown shell session %q", id)
}

func (m *Manager) Host(id string) string {
	s, err := m.lookup(id)
	if err != nil {
		return ""
	}
	return s.host
}

func (m *Manager) Write(ctx context.Context, id, data string) error {
	s, err := m.lookup(id)
	if err != nil {
		return err
	}
	if int64(len(data)) > m.config.Defaults.MaxOutputBytes {
		return policy.Fail("output_too_large", "shell input exceeds configured byte limit")
	}
	select {
	case s.writer <- struct{}{}:
		defer func() { <-s.writer }()
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	closed := s.closed
	s.last = time.Now()
	s.mu.Unlock()
	if closed {
		return policy.Fail("not_supported", "shell session has ended")
	}
	stop := s.lease.Watch(ctx, s.session)
	defer stop()
	_, err = io.WriteString(s.stdin, data)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type ReadResult struct {
	Data        string `json:"data"`
	Offset      int64  `json:"offset"`
	FirstOffset int64  `json:"first_offset"`
	Discarded   bool   `json:"discarded"`
	Closed      bool   `json:"closed"`
}

func (m *Manager) Read(id string, offset int64) (ReadResult, error) {
	s, err := m.lookup(id)
	if err != nil {
		return ReadResult{}, err
	}
	if offset < 0 {
		return ReadResult{}, policy.Fail("policy_denied", "offset must be nonnegative")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = time.Now()
	return s.buffer.read(offset, s.closed), nil
}

func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	s := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if s == nil {
		return policy.Fail("not_supported", "unknown shell session %q", id)
	}
	return s.stop()
}

func (m *Manager) reap() {
	idle := time.Duration(m.config.Defaults.IdleTimeout)
	ticker := time.NewTicker(max(time.Millisecond, min(idle/2, time.Second)))
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case now := <-ticker.C:
			var expired []*managed
			m.mu.Lock()
			for id, s := range m.sessions {
				s.mu.Lock()
				if now.Sub(s.last) >= idle {
					expired = append(expired, s)
					delete(m.sessions, id)
				}
				s.mu.Unlock()
			}
			m.mu.Unlock()
			for _, s := range expired {
				_ = s.stop()
			}
		}
	}
}

func (m *Manager) Close() {
	m.cancel()
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = make(map[string]*managed)
	m.mu.Unlock()
	for _, s := range sessions {
		_ = s.stop()
	}
}

type ring struct {
	mu       sync.Mutex
	capacity int
	data     []byte
	cursor   int
	end      int64
}

func (b *ring) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if b.data == nil {
		b.data = make([]byte, b.capacity)
	}
	if len(p) >= b.capacity {
		copy(b.data, p[len(p)-b.capacity:])
		b.cursor = 0
	} else {
		first := copy(b.data[b.cursor:], p)
		copy(b.data, p[first:])
		b.cursor = (b.cursor + len(p)) % b.capacity
	}
	b.end += int64(n)
	return n, nil
}

func (b *ring) read(offset int64, closed bool) ReadResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	first := max(0, b.end-int64(b.capacity))
	start := max(first, min(offset, b.end))
	n := int(b.end - start)
	var out string
	if n > 0 {
		p := (b.cursor + b.capacity - n) % b.capacity
		tail := min(n, b.capacity-p)
		out = string(b.data[p:p+tail]) + string(b.data[:n-tail])
	}
	return ReadResult{out, b.end, first, offset < first, closed}
}
