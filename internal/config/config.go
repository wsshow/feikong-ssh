package config

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/sshconfig"
	"github.com/gofrs/flock"
	"github.com/pelletier/go-toml/v2"
)

//go:embed default.toml
var defaults []byte

type Duration time.Duration

func (d *Duration) UnmarshalText(s []byte) error {
	t, err := time.ParseDuration(string(s))
	if err == nil && t <= 0 {
		return fmt.Errorf("duration must be positive")
	}
	*d = Duration(t)
	return err
}

type Defaults struct {
	ConnectTimeout   Duration `toml:"connect_timeout"`
	CommandTimeout   Duration `toml:"command_timeout"`
	IdleTimeout      Duration `toml:"idle_timeout"`
	MaxOutputBytes   int64    `toml:"max_output_bytes"`
	MaxFileBytes     int64    `toml:"max_file_bytes"`
	MaxJumpHops      int      `toml:"max_jump_hops"`
	MaxShellSessions int      `toml:"max_shell_sessions"`
	MaxForwards      int      `toml:"max_forwards"`
	ShellBufferBytes int      `toml:"shell_buffer_bytes"`
	Readonly         bool
}

type Host struct {
	Alias              string   `json:"alias" toml:"-"`
	Hostname           string   `json:"hostname" toml:"hostname"`
	Port               int      `json:"port" toml:"port"`
	User               string   `json:"user" toml:"user"`
	IdentityFile       string   `json:"-" toml:"identity_file"`
	PasswordRef        string   `json:"-" toml:"password_ref,omitempty"`
	HostKeyFingerprint string   `json:"-" toml:"host_key_fingerprint,omitempty"`
	Jump               []string `json:"jump" toml:"jump"`
	RemotePathPrefixes []string `json:"-" toml:"remote_path_prefixes"`
	Readonly           bool     `json:"readonly" toml:"readonly"`
}

type override struct {
	Hostname           *string
	Port               *int
	User               *string
	IdentityFile       *string `toml:"identity_file"`
	PasswordRef        string  `toml:"password_ref"`
	HostKeyFingerprint string  `toml:"host_key_fingerprint"`
	Jump               *[]string
	RemotePathPrefixes []string `toml:"remote_path_prefixes"`
	Readonly           bool
}

type Config struct {
	Home, Dir, File string `toml:"-"`
	Defaults        Defaults
	OpenSSH         struct {
		ReadConfig bool   `toml:"read_config"`
		ConfigPath string `toml:"config_path"`
	}
	Policy struct {
		AllowRemove            bool     `toml:"allow_remove"`
		AllowRemoteForward     bool     `toml:"allow_remote_forward"`
		AllowNonLoopbackListen bool     `toml:"allow_non_loopback_listen"`
		LocalPathPrefixes      []string `toml:"local_path_prefixes"`
		DenyCommands           []string `toml:"deny_commands"`
	}
	MCP struct {
		HTTPAddr string `toml:"http_addr"`
		TokenEnv string `toml:"token_env"`
		Token    string `toml:"token" json:"-"`
	}
	Overrides map[string]override `toml:"hosts"`
	mu        sync.RWMutex
	digest    [sha256.Size]byte
	hosts     map[string]Host
	openSSH   *sshconfig.Config
	user      string
}

var reserved = strings.Fields("ssh exec cp ls forward hosts job mcp tui version help supervise completion")

func Reserved(name string) bool { return slices.Contains(reserved, name) }

func Load(explicit string) (*Config, error) { return load(explicit, true) }

// LoadPreview uses built-in defaults if the default config has yet to be created.
func LoadPreview(explicit string) (*Config, error) { return load(explicit, false) }

func load(explicit string, create bool) (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	c := &Config{Home: home, Dir: filepath.Join(home, ".fkssh"), hosts: make(map[string]Host)}
	if explicit == "" {
		explicit = os.Getenv("FKSSH_CONFIG")
	}
	var data []byte
	if explicit == "" {
		c.File = filepath.Join(c.Dir, "config.toml")
		if create {
			data, err = c.readDefault()
		} else {
			data, err = os.ReadFile(c.File)
			if errors.Is(err, os.ErrNotExist) {
				data, err = defaults, nil
			}
		}
	} else {
		c.File, err = filepath.Abs(c.Expand(explicit))
		if err == nil {
			data, err = os.ReadFile(c.File)
		}
	}
	if err != nil {
		return nil, err
	}
	return c.decode(data)
}

// decode populates a fresh configuration before it becomes visible to callers.
func (c *Config) decode(data []byte) (*Config, error) {
	c.digest = sha256.Sum256(data)
	if err := toml.Unmarshal(defaults, c); err != nil {
		return nil, err
	}
	if account, err := user.Current(); err == nil {
		c.user = account.Username
		if _, name, ok := strings.Cut(c.user, "\\"); ok {
			c.user = name
		}
	}
	if err := toml.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("%s: %w", c.File, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", c.File, err)
	}
	names := make(map[string]bool)
	if c.OpenSSH.ReadConfig {
		var err error
		c.openSSH, err = sshconfig.Load(c.Expand(c.OpenSSH.ConfigPath), c.Home)
		if err != nil {
			return nil, err
		}
		for _, name := range c.openSSH.Aliases() {
			if name != "supervise" {
				names[name] = true
			}
		}
	}
	for name := range c.Overrides {
		if Reserved(name) {
			return nil, fmt.Errorf("reserved host alias %q", name)
		}
		names[name] = true
	}
	for name := range names {
		if !validAlias(name) {
			return nil, fmt.Errorf("invalid host alias %q", name)
		}
		h, err := c.resolve(name, c.Overrides[name])
		if err != nil {
			return nil, err
		}
		c.hosts[name] = h
	}
	return c, nil
}

func (c *Config) readDefault() ([]byte, error) {
	data, err := os.ReadFile(c.File)
	if !errors.Is(err, os.ErrNotExist) {
		return data, err
	}
	if err := PrivateDir(c.Dir); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(c.Dir, "config.lock"), flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return nil, err
	}
	defer lock.Close()
	data, err = os.ReadFile(c.File)
	if !errors.Is(err, os.ErrNotExist) {
		return data, err
	}
	if err := AtomicWrite(c.File, defaults); err != nil {
		return nil, err
	}
	return defaults, nil
}

func (c *Config) validate() error {
	d := c.Defaults
	if d.MaxOutputBytes < 1 || d.MaxOutputBytes >= int64(^uint(0)>>1) ||
		d.MaxFileBytes < 1 || d.MaxFileBytes == int64(^uint64(0)>>1) ||
		d.MaxJumpHops < 1 || d.MaxShellSessions < 1 || d.MaxForwards < 1 || d.ShellBufferBytes < 1 {
		return fmt.Errorf("limits must be positive and within the supported range")
	}
	for _, p := range c.Policy.LocalPathPrefixes {
		if !filepath.IsAbs(c.Expand(p)) {
			return fmt.Errorf("local path prefix %q must be absolute", p)
		}
	}
	if _, _, err := net.SplitHostPort(c.MCP.HTTPAddr); err != nil {
		return fmt.Errorf("invalid MCP HTTP address: %w", err)
	}
	if c.MCP.TokenEnv == "" || strings.ContainsAny(c.MCP.TokenEnv, "\x00=") {
		return fmt.Errorf("invalid MCP token environment variable")
	}
	return nil
}

func ValidFingerprint(pin string) bool {
	raw, ok := strings.CutPrefix(pin, "SHA256:")
	digest, err := base64.RawStdEncoding.Strict().DecodeString(raw)
	return ok && err == nil && len(digest) == sha256.Size
}

func (c *Config) resolve(name string, o override) (Host, error) {
	if o.HostKeyFingerprint != "" && !ValidFingerprint(o.HostKeyFingerprint) {
		return Host{}, fmt.Errorf("invalid SHA256 host key fingerprint for %q", name)
	}
	h := Host{Alias: name, Hostname: name, User: c.user, Port: 22, Jump: []string{}, PasswordRef: o.PasswordRef, HostKeyFingerprint: o.HostKeyFingerprint,
		RemotePathPrefixes: o.RemotePathPrefixes, Readonly: c.Defaults.Readonly || o.Readonly}
	get := func(key string) string {
		if c.openSSH != nil {
			return c.openSSH.Get(name, key)
		}
		return ""
	}
	h.Hostname = value(o.Hostname, get("hostname"), name)
	h.Hostname = strings.NewReplacer("%%", "%", "%h", name).Replace(h.Hostname)
	h.User = value(o.User, get("user"), c.user)
	if o.Port != nil {
		h.Port = *o.Port
	} else if p := get("port"); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil {
			return h, fmt.Errorf("host %q has invalid port: %w", name, err)
		}
		h.Port = port
	}
	h.IdentityFile = value(o.IdentityFile, get("identityfile"), "")
	if strings.EqualFold(h.IdentityFile, "none") {
		h.IdentityFile = ""
	}
	if h.IdentityFile != "" {
		h.IdentityFile = c.Expand(strings.NewReplacer("%%", "%", "%d", c.Home, "%n", name,
			"%h", h.Hostname, "%r", h.User, "%u", c.user, "%p", strconv.Itoa(h.Port)).Replace(h.IdentityFile))
	}
	if o.Jump != nil {
		h.Jump = *o.Jump
	} else if jump := get("proxyjump"); jump != "" && !strings.EqualFold(jump, "none") {
		for _, part := range strings.Split(jump, ",") {
			h.Jump = append(h.Jump, strings.TrimSpace(part))
		}
	}
	if h.Hostname == "" || strings.ContainsAny(h.Hostname, " \t\r\n/\\@") || h.Port < 1 || h.Port > 65535 || h.User == "" {
		return h, fmt.Errorf("invalid connection settings for host %q", name)
	}
	h.Hostname = strings.TrimPrefix(strings.TrimSuffix(h.Hostname, "]"), "[")
	for _, p := range h.RemotePathPrefixes {
		if !path.IsAbs(p) || strings.ContainsRune(p, 0) {
			return h, fmt.Errorf("host %q remote path prefix %q must be absolute", name, p)
		}
	}
	return h, nil
}

func value(explicit *string, ssh, fallback string) string {
	if explicit != nil {
		return *explicit
	}
	if ssh != "" {
		return ssh
	}
	return fallback
}

func (c *Config) Expand(p string) string {
	if p == "~" {
		return c.Home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		return filepath.Join(c.Home, p[2:])
	}
	return p
}

func (c *Config) Host(alias string) (Host, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if h, ok := c.hosts[alias]; ok {
		return h, nil
	}
	return Host{}, policy.Fail("host_not_found", "unknown host alias %q", alias)
}

func (c *Config) Hosts() []Host {
	c.mu.RLock()
	defer c.mu.RUnlock()
	names := make([]string, 0, len(c.hosts))
	for name := range c.hosts {
		names = append(names, name)
	}
	slices.Sort(names)
	hosts := make([]Host, 0, len(names))
	for _, name := range names {
		hosts = append(hosts, c.hosts[name])
	}
	return hosts
}

func (h Host) Address() string { return net.JoinHostPort(h.Hostname, strconv.Itoa(h.Port)) }

func (c *Config) Chain(alias string) ([]Host, error) {
	target, err := c.Host(alias)
	if err != nil {
		return nil, err
	}
	chain := make([]Host, 0, len(target.Jump)+1)
	seen := make(map[string]bool)
	var visit func(Host) error
	visit = func(h Host) error {
		if seen[h.Alias] {
			return policy.Fail("jump_cycle", "repeated host %q in jump chain", h.Alias)
		}
		seen[h.Alias] = true
		if len(seen)-1 > c.Defaults.MaxJumpHops {
			return policy.Fail("jump_too_long", "jump chain exceeds %d hops", c.Defaults.MaxJumpHops)
		}
		for _, ref := range h.Jump {
			jump, err := c.jump(ref)
			if err != nil {
				return err
			}
			if err := visit(jump); err != nil {
				return err
			}
		}
		chain = append(chain, h)
		return nil
	}
	if err := visit(target); err != nil {
		return nil, err
	}
	return chain, nil
}

func (c *Config) jump(ref string) (Host, error) {
	if h, err := c.Host(ref); err == nil {
		return h, nil
	}
	if !strings.Contains(ref, "@") {
		return Host{}, policy.Fail("host_not_found", "unknown jump alias %q", ref)
	}
	user, name, port, err := destination(ref)
	if err != nil {
		return Host{}, policy.Fail("host_not_found", "invalid jump address %q", ref)
	}
	if h, err := c.Host(name); err == nil {
		h.User = user
		if port != nil {
			h.Port = *port
		}
		return h, nil
	}
	h := Host{Hostname: name, User: user, Port: 22}
	if port != nil {
		h.Port = *port
	}
	h.Alias = user + "@" + h.Address()
	return h, nil
}
