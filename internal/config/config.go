package config

import (
	_ "embed"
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
	Hostname           string   `json:"hostname"`
	Port               int      `json:"port"`
	User               string   `json:"user"`
	IdentityFile       string   `json:"-" toml:"identity_file"`
	Jump               []string `json:"jump"`
	RemotePathPrefixes []string `json:"-" toml:"remote_path_prefixes"`
	Readonly           bool     `json:"readonly"`
}

type override struct {
	Hostname           *string
	Port               *int
	User               *string
	IdentityFile       *string `toml:"identity_file"`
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
	}
	Overrides map[string]override `toml:"hosts"`
	hosts     map[string]Host
	openSSH   *sshconfig.Config
	user      string
}

var reserved = strings.Fields("ssh exec cp ls forward hosts job mcp tui version help supervise completion")

func Reserved(name string) bool { return slices.Contains(reserved, name) }

func Load(explicit string) (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	c := &Config{Home: home, Dir: filepath.Join(home, ".fkssh"), hosts: make(map[string]Host)}
	if err := toml.Unmarshal(defaults, c); err != nil {
		return nil, err
	}
	if account, err := user.Current(); err == nil {
		c.user = account.Username
		if _, name, ok := strings.Cut(c.user, "\\"); ok {
			c.user = name
		}
	}
	if explicit == "" {
		explicit = os.Getenv("FKSSH_CONFIG")
	}
	var data []byte
	if explicit == "" {
		c.File = filepath.Join(c.Dir, "config.toml")
		data, err = c.readDefault()
	} else {
		c.File, err = filepath.Abs(c.Expand(explicit))
		if err == nil {
			data, err = os.ReadFile(c.File)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := toml.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("%s: %w", c.File, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", c.File, err)
	}
	names := make(map[string]bool)
	if c.OpenSSH.ReadConfig {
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

func (c *Config) resolve(name string, o override) (Host, error) {
	h := Host{Alias: name, Hostname: name, User: c.user, Port: 22, Jump: []string{},
		RemotePathPrefixes: o.RemotePathPrefixes, Readonly: c.Defaults.Readonly || o.Readonly}
	if strings.ContainsAny(name, " \t\r\n/\\@:*?") || name == "" {
		return h, fmt.Errorf("invalid host alias %q", name)
	}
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
	if h, ok := c.hosts[alias]; ok {
		return h, nil
	}
	return Host{}, policy.Fail("host_not_found", "unknown host alias %q", alias)
}

func (c *Config) Hosts() []Host {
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
	if h, ok := c.hosts[ref]; ok {
		return h, nil
	}
	user, addr, ok := strings.Cut(ref, "@")
	if !ok || user == "" || addr == "" || strings.ContainsAny(ref, " \t\r\n/\\") {
		return Host{}, policy.Fail("host_not_found", "unknown jump alias %q", ref)
	}
	name, port := strings.Trim(addr, "[]"), 22
	if host, p, err := net.SplitHostPort(addr); err == nil {
		name = host
		port, err = strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 || name == "" {
			return Host{}, policy.Fail("host_not_found", "invalid jump address %q", ref)
		}
	} else if strings.Contains(name, ":") && net.ParseIP(name) == nil {
		return Host{}, policy.Fail("host_not_found", "invalid jump address %q", ref)
	}
	if h, ok := c.hosts[name]; ok {
		h.User = user
		if addr != name {
			h.Port = port
		}
		return h, nil
	}
	return Host{Alias: user + "@" + net.JoinHostPort(name, strconv.Itoa(port)), Hostname: name, User: user, Port: port}, nil
}
