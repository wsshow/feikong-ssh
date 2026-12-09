package config

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"feikong-ssh/internal/policy"
)

func validAlias(name string) bool {
	return name != "" && !strings.ContainsAny(name, " \t\r\n/\\@:*?") && strings.IndexFunc(name, unicode.IsControl) < 0
}

// destination parses user@hostname, user@hostname:port and IPv6 literals.
// An omitted port allows the matching configuration to supply the default.
func destination(target string) (user, host string, port *int, err error) {
	user, addr, ok := strings.Cut(target, "@")
	invalid := func() (string, string, *int, error) {
		return "", "", nil, policy.Fail("invalid_target", "expected user@host or user@host:port (use [IPv6]:port for IPv6 with a port)")
	}
	if !ok || user == "" || addr == "" || strings.ContainsAny(addr, "@/\\") || strings.ContainsAny(user, "/") || strings.IndexFunc(target, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return invalid()
	}
	host = addr
	if name, p, e := net.SplitHostPort(addr); e == nil {
		n, e := strconv.ParseUint(p, 10, 16)
		if e != nil || n == 0 {
			return invalid()
		}
		v := int(n)
		port = &v
		host = name
	} else if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		host = addr[1 : len(addr)-1]
	}
	if host == "" || strings.ContainsAny(host, "[]*?") {
		return invalid()
	}
	if strings.HasPrefix(addr, "[") || strings.Contains(host, ":") {
		ip, e := netip.ParseAddr(host)
		if e != nil || !ip.Is6() {
			return invalid()
		}
	}
	return user, host, port, nil
}

// PrepareLogin makes an explicit destination available only in this interactive
// client's in-memory host registry. Server tools continue to use Host directly.
func (c *Config) PrepareLogin(target string) error {
	if !strings.Contains(target, "@") {
		_, err := c.Host(target)
		return err
	}
	user, name, port, err := destination(target)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	o := c.Overrides[name]
	o.User = &user
	if port != nil {
		o.Port = port
	}
	h, err := c.resolve(name, o)
	if err != nil {
		return fmt.Errorf("invalid SSH destination: %w", err)
	}
	h.Alias = target
	c.hosts[target] = h
	return nil
}

// HasSavedDestination checks fkssh and OpenSSH aliases against the effective
// destination of a direct login. Temporary user@host entries are not aliases.
func (c *Config) HasSavedDestination(target Host) bool {
	hostname := canonicalHostname(target.Hostname)
	c.mu.RLock()
	defer c.mu.RUnlock()
	for alias, saved := range c.hosts {
		if !strings.Contains(alias, "@") && saved.User == target.User && saved.Port == target.Port &&
			canonicalHostname(saved.Hostname) == hostname {
			return true
		}
	}
	return false
}

func canonicalHostname(name string) string {
	if addr, err := netip.ParseAddr(name); err == nil {
		return addr.Unmap().String()
	}
	return strings.ToLower(name)
}
