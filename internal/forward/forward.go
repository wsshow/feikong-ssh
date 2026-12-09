package forward

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
)

const (
	Local   = "local"
	Remote  = "remote"
	Dynamic = "dynamic"
)

type Info struct {
	ID     string `json:"forward_id"`
	Host   string `json:"host"`
	Mode   string `json:"mode"`
	Listen string `json:"listen"`
	Target string `json:"target,omitempty"`
}

type active struct {
	info  Info
	close func()
	done  chan struct{}
}

type Manager struct {
	config  *config.Config
	pool    *pool.Pool
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	entries map[string]*active
	opening int
}

func New(c *config.Config, p *pool.Pool) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{config: c, pool: p, ctx: ctx, cancel: cancel, entries: make(map[string]*active)}
}

func ListenAddress(address string, allowNonLoopback bool) (string, error) {
	if !strings.Contains(address, ":") {
		address = "127.0.0.1:" + address
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", policy.Fail("policy_denied", "invalid listen address %q", address)
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n > 65535 {
		return "", policy.Fail("policy_denied", "listen port must be between 0 and 65535")
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	if !allowNonLoopback && !IsLoopback(host) {
		return "", policy.Fail("policy_denied", "listen address must be loopback")
	}
	return net.JoinHostPort(host, port), nil
}

func IsLoopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func (m *Manager) Start(ctx context.Context, p pool.Prompts, host, mode, listen, target string) (Info, error) {
	h, err := m.config.Host(host)
	if err != nil {
		return Info{}, err
	}
	switch mode {
	case Remote:
		if h.Readonly {
			return Info{}, policy.Fail("readonly", "host %q is read-only", host)
		}
		if !m.config.Policy.AllowRemoteForward {
			return Info{}, policy.Fail("policy_denied", "remote forwards are disabled")
		}
	case Local, Dynamic:
	default:
		return Info{}, policy.Fail("not_supported", "unknown forward mode %q", mode)
	}
	listen, err = ListenAddress(listen, m.config.Policy.AllowNonLoopbackListen)
	if err != nil {
		return Info{}, err
	}
	if mode != Dynamic {
		if err := checkTarget(target); err != nil {
			return Info{}, err
		}
	}
	m.mu.Lock()
	if len(m.entries)+m.opening >= m.config.Defaults.MaxForwards {
		m.mu.Unlock()
		return Info{}, policy.Fail("policy_denied", "forward limit reached")
	}
	m.opening++
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.opening--; m.mu.Unlock() }()

	ctx, cancel := context.WithTimeout(ctx, time.Duration(m.config.Defaults.ConnectTimeout))
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	lease, err := m.pool.Acquire(ctx, host, p)
	if err != nil {
		return Info{}, err
	}
	var listener net.Listener
	if mode == Remote {
		listener, err = remoteListen(ctx, lease, listen)
	} else {
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", listen)
		if err != nil {
			lease.Release()
		}
	}
	if err != nil {
		return Info{}, err
	}
	runCtx, stopForward := context.WithCancel(m.ctx)
	closeForward := sync.OnceFunc(func() { stopForward(); _ = listener.Close() })
	id := rand.Text()
	a := &active{
		info:  Info{id, host, mode, listener.Addr().String(), target},
		close: closeForward, done: make(chan struct{}),
	}
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		closeForward()
		lease.Release()
		return Info{}, io.ErrClosedPipe
	}
	m.entries[id] = a
	m.mu.Unlock()
	go m.serve(runCtx, a, lease, listener)
	return a.info, nil
}

func checkTarget(target string) error {
	host, port, err := net.SplitHostPort(target)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || parseErr != nil || n == 0 {
		return policy.Fail("policy_denied", "invalid forward target %q", target)
	}
	return nil
}

func remoteListen(ctx context.Context, lease *pool.Lease, address string) (net.Listener, error) {
	type result struct {
		listener net.Listener
		err      error
	}
	out := make(chan result)
	stop := lease.Watch(ctx, nil)
	go func() {
		defer stop()
		l, err := lease.Client.Listen("tcp", address)
		select {
		case out <- result{l, err}:
		case <-ctx.Done():
			if l != nil {
				_ = l.Close()
			}
			lease.Release()
		}
	}()
	select {
	case r := <-out:
		if r.err != nil {
			lease.Release()
		}
		return r.listener, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *Manager) serve(ctx context.Context, a *active, lease *pool.Lease, listener net.Listener) {
	defer close(a.done)
	defer lease.Release()
	defer func() {
		m.mu.Lock()
		delete(m.entries, a.info.ID)
		m.mu.Unlock()
	}()
	// A local listener has no dependency on the connection. Close it when
	// the SSH transport is lost so the listing reflects the usable forwards.
	go func() {
		select {
		case <-ctx.Done():
		case <-lease.Done:
			a.close()
		}
	}()
	var connections sync.WaitGroup
	for {
		conn, err := listener.Accept()
		if err != nil {
			break
		}
		connections.Add(1)
		go func() {
			defer connections.Done()
			m.handle(ctx, conn, a.info, lease)
		}()
	}
	a.close()
	connections.Wait()
}

func (m *Manager) handle(ctx context.Context, in net.Conn, f Info, lease *pool.Lease) {
	defer in.Close()
	stopIn := context.AfterFunc(ctx, func() { _ = in.Close() })
	defer stopIn()
	setup, cancel := context.WithTimeout(ctx, time.Duration(m.config.Defaults.ConnectTimeout))
	defer cancel()
	target := f.Target
	if f.Mode == Dynamic {
		_ = in.SetDeadline(time.Now().Add(time.Duration(m.config.Defaults.ConnectTimeout)))
		var err error
		target, err = socksRequest(in)
		if err != nil {
			return
		}
		defer in.SetDeadline(time.Time{})
	}
	var out net.Conn
	var err error
	if f.Mode == Remote {
		out, err = (&net.Dialer{}).DialContext(setup, "tcp", target)
	} else {
		out, err = lease.Client.DialContext(setup, "tcp", target)
	}
	if f.Mode == Dynamic {
		code := byte(0)
		if err != nil {
			code = 5
		}
		if replyErr := socksReply(in, code); replyErr != nil && err == nil {
			_ = out.Close()
			return
		}
		_ = in.SetDeadline(time.Time{})
	}
	if err != nil {
		return
	}
	defer out.Close()
	stopOut := context.AfterFunc(ctx, func() { _ = out.Close() })
	defer stopOut()
	finished := make(chan struct{})
	go func() {
		pipe(out, in)
		close(finished)
	}()
	pipe(in, out)
	<-finished
}

func pipe(dst, src net.Conn) {
	_, err := io.Copy(dst, src)
	if half, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
		_ = half.CloseWrite()
	} else {
		_ = dst.Close()
	}
}

func socksRequest(c net.Conn) (string, error) {
	var b [4]byte
	if _, err := io.ReadFull(c, b[:2]); err != nil {
		return "", err
	}
	if b[0] != 5 || b[1] == 0 {
		return "", errors.New("invalid SOCKS5 handshake")
	}
	methods := make([]byte, int(b[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return "", err
	}
	if !slices.Contains(methods, byte(0)) {
		_, _ = c.Write([]byte{5, 255})
		return "", errors.New("SOCKS5 client did not offer no authentication")
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	if _, err := io.ReadFull(c, b[:]); err != nil {
		return "", err
	}
	if b[0] != 5 || b[1] != 1 || b[2] != 0 {
		_ = socksReply(c, 7)
		return "", errors.New("SOCKS5 requires a CONNECT request")
	}
	domain := b[3] == 3
	var n int
	switch b[3] {
	case 1:
		n = net.IPv4len
	case 4:
		n = net.IPv6len
	case 3:
		if _, err := io.ReadFull(c, b[:1]); err != nil {
			return "", err
		}
		n = int(b[0])
	default:
		_ = socksReply(c, 8)
		return "", errors.New("unsupported SOCKS5 address type")
	}
	addr := make([]byte, n+2)
	if _, err := io.ReadFull(c, addr); err != nil {
		return "", err
	}
	host := string(addr[:n])
	if !domain {
		host = net.IP(addr[:n]).String()
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(addr[n:]))))
	if err := checkTarget(target); err != nil || strings.ContainsRune(host, 0) {
		_ = socksReply(c, 8)
		return "", fmt.Errorf("invalid SOCKS5 destination")
	}
	return target, nil
}

func socksReply(c net.Conn, code byte) error {
	_, err := c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

func (m *Manager) Info(id string) (Info, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.entries[id]; ok {
		return a.info, true
	}
	return Info{}, false
}

func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]Info, 0, len(m.entries))
	for _, a := range m.entries {
		result = append(result, a.info)
	}
	slices.SortFunc(result, func(a, b Info) int { return strings.Compare(a.ID, b.ID) })
	return result
}

func (m *Manager) Done(id string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.entries[id]; ok {
		return a.done
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}

func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	a := m.entries[id]
	m.mu.Unlock()
	if a == nil {
		return policy.Fail("not_supported", "unknown forward %q", id)
	}
	a.close()
	<-a.done
	return nil
}

func (m *Manager) Close() {
	m.cancel()
	m.mu.Lock()
	entries := make([]*active, 0, len(m.entries))
	for _, a := range m.entries {
		entries = append(entries, a)
	}
	m.mu.Unlock()
	for _, a := range entries {
		a.close()
	}
	for _, a := range entries {
		<-a.done
	}
}
