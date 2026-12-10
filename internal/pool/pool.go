package pool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"feikong-ssh/internal/auth"
	"feikong-ssh/internal/config"
	"feikong-ssh/internal/credential"
	"feikong-ssh/internal/hostkey"
	"feikong-ssh/internal/policy"
	"golang.org/x/crypto/ssh"
)

type Prompts struct {
	Confirm          hostkey.Confirm
	Secret           auth.Secret
	PasswordAccepted func(credential.Account, []byte)
}

type entry struct {
	ready       chan struct{}
	done        chan struct{}
	clients     []*ssh.Client
	fingerprint string
	last        time.Time
	active      int
	err         error
}

func (e *entry) close() {
	for _, client := range e.clients {
		_ = client.Close()
	}
}

func (e *entry) disconnected() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

type Pool struct {
	config  *config.Config
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	entries map[string]*entry
}

func New(c *config.Config) *Pool {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Pool{
		config: c, ctx: ctx, cancel: cancel,
		entries: make(map[string]*entry),
	}
	go p.reap()
	return p
}

type Lease struct {
	Client      *ssh.Client
	Fingerprint string
	Host        config.Host
	Done        <-chan struct{}
	release     func()
	abort       func()
}

func (l *Lease) Release() { l.release() }

// Watch gives the remote channel time to close cleanly on cancellation, and
// tears down the transport if the peer leaves the operation blocked.
func (l *Lease) Watch(ctx context.Context, channel io.Closer) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		time.AfterFunc(250*time.Millisecond, func() {
			select {
			case <-done:
			default:
				l.abort()
			}
		})
		if channel != nil {
			_ = channel.Close()
		}
	})
	return sync.OnceFunc(func() {
		close(done)
		stop()
	})
}

func (p *Pool) Acquire(ctx context.Context, alias string, prompts Prompts) (*Lease, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.config.Defaults.ConnectTimeout))
	defer cancel()
	chain, err := p.config.Chain(alias)
	if err != nil {
		return nil, err
	}
	host := chain[len(chain)-1]
	var ids []string
	for _, h := range chain {
		ids = append(ids, h.Alias+"\x00"+h.User+"\x00"+h.Address()+"\x00"+h.IdentityFile+"\x00"+h.HostKeyFingerprint+"\x00"+h.PasswordRef)
	}
	key := strings.Join(ids, "\x01")
	for {
		p.mu.Lock()
		if p.ctx.Err() != nil {
			p.mu.Unlock()
			return nil, io.ErrClosedPipe
		}
		e := p.entries[key]
		if e != nil && e.disconnected() {
			delete(p.entries, key)
			e.close()
			e = nil
		}
		if e == nil {
			e = &entry{ready: make(chan struct{}), done: make(chan struct{})}
			p.entries[key] = e
			p.mu.Unlock()
			p.connect(ctx, key, e, chain, prompts)
		} else {
			p.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.ctx.Done():
			return nil, io.ErrClosedPipe
		case <-e.ready:
		}
		p.mu.Lock()
		if e.err != nil {
			err := e.err
			p.mu.Unlock()
			if ctx.Err() == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				// A shared dial may have inherited a shorter deadline from
				// the caller that first attempted the connection.
				continue
			}
			return nil, err
		}
		if p.entries[key] != e || e.disconnected() {
			p.mu.Unlock()
			continue
		}
		e.active++
		p.mu.Unlock()
		release := sync.OnceFunc(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			e.active--
			e.last = time.Now()
		})
		return &Lease{e.clients[len(e.clients)-1], e.fingerprint, host, e.done, release, e.close}, nil
	}
}

func (p *Pool) connect(ctx context.Context, key string, e *entry, chain []config.Host, prompts Prompts) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.config.Defaults.ConnectTimeout))
	stop := context.AfterFunc(p.ctx, cancel)
	defer func() {
		stop()
		cancel()
	}()
	var clients []*ssh.Client
	var fp string
	var err error
	for _, h := range chain {
		var prev *ssh.Client
		if len(clients) > 0 {
			prev = clients[len(clients)-1]
		}
		var client *ssh.Client
		client, fp, err = p.dial(ctx, prev, h, prompts)
		if err != nil {
			err = fmt.Errorf("connect %s: %w", h.Alias, err)
			break
		}
		clients = append(clients, client)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e.clients, e.fingerprint, e.err, e.last = clients, fp, err, time.Now()
	if err != nil || p.ctx.Err() != nil {
		if e.err == nil {
			e.err = io.ErrClosedPipe
		}
		delete(p.entries, key)
		e.close()
	} else {
		go func() {
			_ = clients[len(clients)-1].Wait()
			close(e.done)
			e.close()
		}()
	}
	close(e.ready)
}

func (p *Pool) dial(ctx context.Context, via *ssh.Client, host config.Host, prompts Prompts) (*ssh.Client, string, error) {
	var raw net.Conn
	var err error
	if via == nil {
		raw, err = (&net.Dialer{}).DialContext(ctx, "tcp", host.Address())
	} else {
		raw, err = via.DialContext(ctx, "tcp", host.Address())
	}
	if err != nil {
		return nil, "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	var fp string
	attempt := auth.NewAttempt(ctx, host, prompts.Secret, func() ([]byte, error) {
		return credential.ForHost(host, fp).Load(p.config.Dir)
	})
	defer attempt.Close()
	var verified sync.Once
	cfg := &ssh.ClientConfig{User: host.User, Auth: attempt.Methods,
		HostKeyCallback: hostkey.Callback(ctx, p.config, host.HostKeyFingerprint, prompts.Confirm, func(s string) {
			verified.Do(func() { fp = s })
		}),
	}
	conn, channels, requests, err := ssh.NewClientConn(raw, host.Address(), cfg)
	if !stop() || ctx.Err() != nil {
		_ = raw.Close()
		return nil, "", ctx.Err()
	}
	if err != nil {
		_ = raw.Close()
		if strings.Contains(err.Error(), "unable to authenticate") || strings.Contains(err.Error(), "no supported methods remain") {
			err = policy.Fail("auth_failed", "SSH authentication failed; configure a private key, use ssh-agent, or set a password with fkssh hosts password set")
		}
		return nil, "", err
	}
	if prompts.PasswordAccepted != nil && len(attempt.EnteredPassword) > 0 {
		prompts.PasswordAccepted(credential.ForHost(host, fp), attempt.EnteredPassword)
	}
	return ssh.NewClient(conn, channels, requests), fp, nil
}

// Session retries a failed channel open once when the underlying transport died.
// Side-effecting requests are issued only after a session has been obtained.
func (p *Pool) Session(ctx context.Context, alias string, prompts Prompts) (*ssh.Session, *Lease, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.config.Defaults.ConnectTimeout))
	defer cancel()
	for attempt := 0; attempt < 2; attempt++ {
		l, err := p.Acquire(ctx, alias, prompts)
		if err != nil {
			return nil, nil, err
		}
		type result struct {
			session *ssh.Session
			err     error
		}
		ch := make(chan result)
		stopOpen := l.Watch(ctx, nil)
		go func() {
			defer stopOpen()
			s, err := l.Client.NewSession()
			select {
			case ch <- result{s, err}:
			case <-ctx.Done():
				if s != nil {
					_ = s.Close()
				}
				l.Release()
			}
		}()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case r := <-ch:
			if r.err == nil {
				return r.session, l, nil
			}
			l.Release()
			if attempt != 0 || !errors.Is(r.err, io.EOF) && !errors.Is(r.err, net.ErrClosed) {
				return nil, nil, r.err
			}
			_ = l.Client.Close()
		}
	}
	panic("unreachable")
}

func (p *Pool) reap() {
	idle := time.Duration(p.config.Defaults.IdleTimeout)
	ticker := time.NewTicker(max(time.Millisecond, min(idle/2, time.Second)))
	defer ticker.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case now := <-ticker.C:
			p.mu.Lock()
			for key, e := range p.entries {
				select {
				case <-e.ready:
					if e.active == 0 && now.Sub(e.last) >= idle {
						delete(p.entries, key)
						e.close()
					}
				default:
				}
			}
			p.mu.Unlock()
		}
	}
}

func (p *Pool) Close() {
	p.cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.entries {
		e.close()
	}
}
