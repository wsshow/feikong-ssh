package integration

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"feikong-ssh/internal/policy"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type fixture struct {
	listener    net.Listener
	server      *ssh.ServerConfig
	key         ssh.PublicKey
	files       sftp.Handlers
	connections atomic.Int64
	direct      atomic.Int64
	pty         chan dimensions
	resize      chan dimensions
	mu          sync.Mutex
	transports  map[net.Conn]bool
}

type dimensions struct {
	Term                      string
	Cols, Rows, Width, Height uint32
}

func newFixture(t *testing.T, client ssh.PublicKey) *fixture {
	t.Helper()
	return newFixtureWithAuth(t, &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, offered ssh.PublicKey) (*ssh.Permissions, error) {
		if ssh.FingerprintSHA256(client) != ssh.FingerprintSHA256(offered) {
			return nil, errors.New("fixture key mismatch")
		}
		return nil, nil
	}})
}

func newFixtureWithAuth(t *testing.T, server *ssh.ServerConfig) *fixture {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	f := &fixture{
		listener: ln, files: sftp.InMemHandler(), pty: make(chan dimensions, 8), resize: make(chan dimensions, 8),
		transports: make(map[net.Conn]bool),
		server:     server,
	}
	signer, _ := keyPair(t)
	f.key = signer.PublicKey()
	f.server.AddHostKey(signer)
	for _, dir := range []string{"/allowed", "/outside", "/allowed-similar"} {
		check(t, f.files.FileCmd.Filecmd(sftp.NewRequest("Mkdir", dir)))
	}
	symlink := sftp.NewRequest("Symlink", "/outside")
	symlink.Target = "/allowed/escape"
	check(t, f.files.FileCmd.Filecmd(symlink))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.transports[conn] = true
			f.mu.Unlock()
			go f.serve(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
		f.disconnect()
	})
	return f
}

func (f *fixture) disconnect() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for conn := range f.transports {
		_ = conn.Close()
	}
}

func (f *fixture) serve(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		f.mu.Lock()
		delete(f.transports, conn)
		f.mu.Unlock()
	}()
	s, channels, requests, err := ssh.NewServerConn(conn, f.server)
	if err != nil {
		return
	}
	f.connections.Add(1)
	defer s.Close()
	go f.global(s, requests)
	for c := range channels {
		switch c.ChannelType() {
		case "direct-tcpip":
			go f.tunnel(c)
		case "session":
			go f.session(c)
		default:
			_ = c.Reject(ssh.UnknownChannelType, "unsupported test channel")
		}
	}
}

type tcpRequest struct {
	Host string
	Port uint32
}
type tcpChannel struct {
	Host       string
	Port       uint32
	Origin     string
	OriginPort uint32
}

func (f *fixture) global(conn *ssh.ServerConn, reqs <-chan *ssh.Request) {
	listeners := map[tcpRequest]net.Listener{}
	defer func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}()
	for r := range reqs {
		var request tcpRequest
		if ssh.Unmarshal(r.Payload, &request) != nil || request.Host != "127.0.0.1" {
			_ = r.Reply(false, nil)
			continue
		}
		switch r.Type {
		case "tcpip-forward":
			listener, err := net.Listen("tcp", net.JoinHostPort(request.Host, strconv.Itoa(int(request.Port))))
			if err != nil {
				_ = r.Reply(false, nil)
				continue
			}
			port := uint32(listener.Addr().(*net.TCPAddr).Port)
			var reply []byte
			if request.Port == 0 {
				reply = ssh.Marshal(struct{ Port uint32 }{port})
			}
			request.Port = port
			listeners[request] = listener
			_ = r.Reply(true, reply)
			go func() {
				for {
					client, err := listener.Accept()
					if err != nil {
						return
					}
					go func() {
						defer client.Close()
						p := client.RemoteAddr().(*net.TCPAddr)
						ch, requests, err := conn.OpenChannel("forwarded-tcpip", ssh.Marshal(tcpChannel{request.Host, request.Port, p.IP.String(), uint32(p.Port)}))
						if err == nil {
							defer ch.Close()
							go ssh.DiscardRequests(requests)
							bridge(ch, client)
						}
					}()
				}
			}()
		case "cancel-tcpip-forward":
			l, ok := listeners[request]
			if ok {
				_ = l.Close()
				delete(listeners, request)
			}
			_ = r.Reply(ok, nil)
		default:
			_ = r.Reply(false, nil)
		}
	}
}

func (f *fixture) tunnel(c ssh.NewChannel) {
	var info tcpChannel
	if err := ssh.Unmarshal(c.ExtraData(), &info); err != nil || info.Host != "127.0.0.1" && info.Host != "localhost" {
		_ = c.Reject(ssh.Prohibited, "fixture only accepts loopback addresses")
		return
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(info.Host, strconv.Itoa(int(info.Port))), time.Second)
	if err != nil {
		_ = c.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer conn.Close()
	f.direct.Add(1)
	channel, requests, err := c.Accept()
	if err == nil {
		defer channel.Close()
		go ssh.DiscardRequests(requests)
		bridge(channel, conn)
	}
}

func bridge(channel ssh.Channel, conn net.Conn) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(channel, conn)
		_ = channel.CloseWrite()
		close(done)
	}()
	_, _ = io.Copy(conn, channel)
	_ = conn.Close()
	<-done
}

func (f *fixture) session(c ssh.NewChannel) {
	channel, requests, err := c.Accept()
	if err != nil {
		return
	}
	defer channel.Close()
	for r := range requests {
		switch r.Type {
		case "subsystem":
			var sub struct{ Name string }
			ok := ssh.Unmarshal(r.Payload, &sub) == nil && sub.Name == "sftp"
			_ = r.Reply(ok, nil)
			if ok {
				server := sftp.NewRequestServer(channel, f.files)
				_ = server.Serve()
				_ = server.Close()
				return
			}
		case "exec":
			var data struct{ Command string }
			if ssh.Unmarshal(r.Payload, &data) != nil {
				_ = r.Reply(false, nil)
				return
			}
			_ = r.Reply(true, nil)
			f.execute(channel, requests, data.Command)
			return
		case "pty-req":
			var pty struct {
				Term                      string
				Cols, Rows, Width, Height uint32
				Modes                     string
			}
			err := ssh.Unmarshal(r.Payload, &pty)
			_ = r.Reply(err == nil, nil)
			if err == nil {
				f.pty <- dimensions{pty.Term, pty.Cols, pty.Rows, pty.Width, pty.Height}
			}
		case "shell":
			_ = r.Reply(true, nil)
			go func() {
				for req := range requests {
					if req.Type == "window-change" {
						var size struct{ Cols, Rows, Width, Height uint32 }
						if ssh.Unmarshal(req.Payload, &size) == nil {
							f.resize <- dimensions{Cols: size.Cols, Rows: size.Rows}
						}
					}
					_ = req.Reply(false, nil)
				}
			}()
			_, _ = io.WriteString(channel, "pty-ready\r\n")
			buf := make([]byte, 4096)
			for {
				n, err := channel.Read(buf)
				if n > 0 {
					_, _ = channel.Write(buf[:n])
					if strings.Contains(string(buf[:n]), "end-session") {
						exit(channel, 0)
						return
					}
				}
				if err != nil {
					return
				}
			}
		default:
			_ = r.Reply(false, nil)
		}
	}
}

func (f *fixture) execute(channel ssh.Channel, requests <-chan *ssh.Request, command string) {
	switch {
	case command == "emit", strings.Contains(command, "\nemit\n"):
		_, _ = io.WriteString(channel, "stdout-text")
		_, _ = io.WriteString(channel.Stderr(), "stderr-text")
		exit(channel, 7)
	case command == "big":
		_, _ = io.WriteString(channel, strings.Repeat("A", 2056))
		_, _ = io.WriteString(channel.Stderr(), strings.Repeat("B", 2056))
		exit(channel, 0)
	case command == "stream", command == "wait":
		if command == "stream" {
			_, _ = io.WriteString(channel, "abcdef")
			_, _ = io.WriteString(channel.Stderr(), "123456")
		}
		ssh.DiscardRequests(requests)
	default:
		_, _ = io.WriteString(channel, command)
		exit(channel, 0)
	}
}

func exit(channel ssh.Channel, code uint32) {
	_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
}

func keyPair(t *testing.T) (ssh.Signer, []byte) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	check(t, err)
	block, err := ssh.MarshalPrivateKey(key, "fkssh integration fixture")
	check(t, err)
	return signer, pem.EncodeToMemory(block)
}

type env struct {
	home, configFile, keyFile string
	a                         *core.App
	remote                    *fixture
}

func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FKSSH_CONFIG", "")
	t.Setenv("FKSSH_MCP_TOKEN", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	return home
}

func testEnv(t *testing.T, options string, chain bool) env {
	t.Helper()
	home := tempHome(t)
	dir := filepath.Join(home, ".fkssh")
	check(t, os.Mkdir(dir, 0700))
	signer, key := keyPair(t)
	keyFile := filepath.Join(dir, "fixture-key")
	check(t, os.WriteFile(keyFile, key, 0600))
	target := newFixture(t, signer.PublicKey())
	configFile := filepath.Join(dir, "fixture.toml")
	host := func(alias string, f *fixture, jumps string, readonly bool) string {
		addr := f.listener.Addr().(*net.TCPAddr)
		return fmt.Sprintf("\n[hosts.%s]\nhostname = %q\nport = %d\nuser = \"tester\"\nidentity_file = %q\nremote_path_prefixes = [\"/allowed\"]\nreadonly = %t\n%s\n",
			alias, addr.IP.String(), addr.Port, keyFile, readonly, jumps)
	}
	conf := "[openssh]\nread_config = false\n[defaults]\nmax_output_bytes = 1024\nmax_file_bytes = 4096\nshell_buffer_bytes = 128\n" + options + "\n"
	conf += host("target", target, "", false)
	conf += host("read-only", target, "", true)
	trusted := []*fixture{target}
	if chain {
		first, second := newFixture(t, signer.PublicKey()), newFixture(t, signer.PublicKey())
		conf += host("bastion-one", first, "", false)
		conf += host("bastion-two", second, "", false)
		conf += host("single-hop", target, "jump = [\"bastion-one\"]", false)
		conf += host("multi-hop", target, "jump = [\"bastion-one\", \"bastion-two\"]", false)
		conf += host("cycle-first", target, "jump = [\"cycle-second\"]", false)
		conf += host("cycle-second", target, "jump = [\"cycle-first\"]", false)
		names := []string{}
		for i := range 6 {
			name := fmt.Sprintf("hop-%d", i)
			conf += host(name, first, "", false)
			names = append(names, strconv.Quote(name))
		}
		conf += host("too-long", target, "jump = ["+strings.Join(names, ", ")+"]", false)
		trusted = append(trusted, first, second)
	}
	check(t, os.WriteFile(configFile, []byte(conf), 0600))
	var trust strings.Builder
	for _, f := range trusted {
		trust.WriteString(knownhosts.Line([]string{f.listener.Addr().String()}, f.key) + "\n")
	}
	check(t, os.WriteFile(filepath.Join(dir, "known_hosts"), []byte(trust.String()), 0600))
	cfg, err := config.Load(configFile)
	check(t, err)
	a := core.New(cfg, io.Discard)
	t.Cleanup(a.Close)
	return env{home, configFile, keyFile, a, target}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantCode(t *testing.T, err error, want string) {
	t.Helper()
	if got := policy.Code(err); got != want {
		t.Fatalf("error code %q (%v), want %q", got, err, want)
	}
}

func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition was not met")
}

var testBinary string
var binaryErr error
var build sync.Once

// Keep the Go build's home and caches independent of each test's temporary home.
var buildEnv = os.Environ()

func TestMain(m *testing.M) {
	temp, err := os.MkdirTemp("", "fkssh-tests-")
	if err != nil {
		panic(err)
	}
	testBinary = filepath.Join(temp, "fkssh")
	if runtime.GOOS == "windows" {
		testBinary += ".exe"
	}
	code := m.Run()
	_ = os.RemoveAll(temp)
	os.Exit(code)
}

func binaryPath(t *testing.T) string {
	t.Helper()
	build.Do(func() {
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", testBinary, "./cmd/fkssh")
		cmd.Dir = filepath.Join("..", "..")
		cmd.Env = buildEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			binaryErr = fmt.Errorf("build fixture: %w\n%s", err, out)
		}
	})
	check(t, binaryErr)
	return testBinary
}

func (e env) command(t *testing.T, args ...string) (*exec.Cmd, context.Context) {
	t.Helper()
	exe := binaryPath(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return exec.CommandContext(ctx, exe, append([]string{"--config", e.configFile}, args...)...), ctx
}
