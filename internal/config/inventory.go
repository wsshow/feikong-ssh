package config

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// ParseInventory validates the offline inventory used by both the CLI and TUI.
func (c *Config) ParseInventory(r io.Reader) ([]HostImport, error) {
	scanner := bufio.NewScanner(r)
	var hosts []HostImport
	seen := make(map[string]bool)
	for line := 1; scanner.Scan(); line++ {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		var target, pin string
		switch len(fields) {
		case 1:
		case 2:
			if strings.HasPrefix(fields[1], "SHA256:") {
				pin = fields[1]
			} else {
				target = fields[1]
			}
		case 3:
			target, pin = fields[1], fields[2]
		default:
			return nil, fmt.Errorf("line %d: expected alias [user@host[:port]] [SHA256:fingerprint]", line)
		}
		h, err := c.PrepareImport(fields[0], target, pin)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if seen[h.Alias] {
			return nil, fmt.Errorf("line %d: duplicate alias %q", line, h.Alias)
		}
		seen[h.Alias] = true
		hosts = append(hosts, h)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("enter at least one host")
	}
	return hosts, nil
}
