package sshconfig

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Config is the read-only subset of OpenSSH user configuration used by fkssh.
// Included aliases and the surrounding Host scope are preserved together.
type Config struct {
	blocks  []*block
	aliases map[string]bool
}

type block struct {
	scope  [][]string
	values map[string]string
}

func Load(filename, home string) (*Config, error) {
	c := &Config{aliases: make(map[string]bool)}
	err := c.read(filename, home, nil, 0)
	if errors.Is(err, os.ErrNotExist) {
		var pe *os.PathError
		if errors.As(err, &pe) && pe.Path == filename {
			return c, nil
		}
	}
	return c, err
}

func (c *Config) addBlock(scope [][]string) *block {
	b := &block{scope: scope, values: make(map[string]string)}
	c.blocks = append(c.blocks, b)
	return b
}

func fields(s string) []string {
	var words []string
	var word strings.Builder
	var quote rune
	escaped, started := false, false
	flush := func() {
		if started {
			words = append(words, word.String())
			word.Reset()
			started = false
		}
	}
	for _, r := range s {
		switch {
		case escaped:
			if !unicode.IsSpace(r) && !strings.ContainsRune(`\\"'#`, r) {
				word.WriteRune('\\')
			}
			word.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			started = true
			escaped = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			started = true
			quote = r
		case r == '#':
			flush()
			return words
		case unicode.IsSpace(r) || r == '=' && len(words) == 0:
			flush()
		default:
			started = true
			word.WriteRune(r)
		}
	}
	if escaped {
		word.WriteRune('\\')
	}
	flush()
	if len(words) > 1 && words[1] == "=" {
		words = append(words[:1], words[2:]...)
	} else if len(words) > 1 && strings.HasPrefix(words[1], "=") {
		words[1] = strings.TrimPrefix(words[1], "=")
	}
	return words
}

func (c *Config) read(filename, home string, scope [][]string, depth int) error {
	if depth > 16 {
		return fmt.Errorf("OpenSSH Include nesting exceeds 16")
	}
	f, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer f.Close()
	current := c.addBlock(scope)
	s := bufio.NewScanner(f)
	for s.Scan() {
		words := fields(s.Text())
		if len(words) < 2 {
			continue
		}
		key, args := strings.ToLower(words[0]), words[1:]
		switch key {
		case "host":
			current = c.addBlock(append(append([][]string(nil), scope...), args))
			for _, name := range args {
				if name != "" && !strings.ContainsAny(name, "*?!") && current.matches(name) {
					c.aliases[name] = true
				}
			}
		case "match":
			// Ignore conditional directives, including Match exec.
			current = nil
		case "include":
			if current == nil {
				continue
			}
			includeScope := current.scope
			for _, pattern := range args {
				if strings.HasPrefix(pattern, "~/") || strings.HasPrefix(pattern, "~\\") {
					pattern = filepath.Join(home, pattern[2:])
				} else if !filepath.IsAbs(pattern) {
					pattern = filepath.Join(home, ".ssh", pattern)
				}
				matches, err := filepath.Glob(pattern)
				if err != nil {
					return err
				}
				for _, match := range matches {
					if err := c.read(match, home, includeScope, depth+1); err != nil {
						return err
					}
				}
			}
			// Resume the same Host scope after the include, while retaining
			// directive order for OpenSSH's first-value-wins rule.
			current = c.addBlock(includeScope)
		case "hostname", "user", "port", "identityfile", "proxyjump":
			if current != nil {
				values := current.values
				if _, found := values[key]; !found {
					values[key] = args[0]
				}
			}
		}
	}
	return s.Err()
}

func (c *Config) Aliases() []string {
	names := make([]string, 0, len(c.aliases))
	for name := range c.aliases {
		names = append(names, name)
	}
	return names
}

func (c *Config) Get(alias, key string) string {
	for _, block := range c.blocks {
		if value, found := block.values[key]; found && block.matches(alias) {
			return value
		}
	}
	return ""
}

func (b *block) matches(alias string) bool {
	alias = strings.ToLower(alias)
	for _, group := range b.scope {
		match := false
		for _, p := range group {
			if strings.HasPrefix(p, "!") {
				if matches(strings.ToLower(p[1:]), alias) {
					return false
				}
			} else if matches(strings.ToLower(p), alias) {
				match = true
			}
		}
		if !match {
			return false
		}
	}
	return true
}

// OpenSSH Host patterns use only * and ? as wildcards.
func matches(pattern, value string) bool {
	star, retry := "", ""
	hasStar := false
	for len(value) > 0 || len(pattern) > 0 {
		switch {
		case strings.HasPrefix(pattern, "*"):
			pattern = pattern[1:]
			star, retry, hasStar = pattern, value, true
		case len(value) > 0 && len(pattern) > 0 && (pattern[0] == '?' || pattern[0] == value[0]):
			pattern, value = pattern[1:], value[1:]
		case hasStar && len(retry) > 0:
			retry = retry[1:]
			pattern, value = star, retry
		default:
			return false
		}
	}
	return true
}
