package config

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"feikong-ssh/internal/policy"

	"github.com/creachadair/tomledit"
	"github.com/creachadair/tomledit/parser"
	"github.com/gofrs/flock"
	"github.com/pelletier/go-toml/v2"
)

func (c *Config) Managed(alias string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.Overrides[alias]
	return ok
}

func (c *Config) SaveHost(alias, target, key string, edit bool) error {
	user, hostname, port, err := destination(target)
	if err != nil {
		return err
	}
	number := 22
	if port != nil {
		number = *port
	}
	return c.editHost(alias, edit, func(doc *tomledit.Document, old Host) error {
		fields := []struct {
			name, value string
			changed     bool
		}{
			{"hostname", strconv.Quote(hostname), hostname != old.Hostname},
			{"user", strconv.Quote(user), user != old.User},
			{"port", strconv.Itoa(number), number != old.Port},
			{"identity_file", strconv.Quote(key), key != old.IdentityFile},
		}
		for _, f := range fields {
			if f.changed {
				value, err := parser.ParseValue(f.value)
				if err != nil {
					return err
				}
				if err := setHostField(doc, alias, f.name, value); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// SaveConnectedHost records the effective connection and policy, including settings
// inherited from the original destination that may not match the new alias.
func (c *Config) SaveConnectedHost(alias string, h Host) error {
	return c.editHost(alias, false, func(doc *tomledit.Document, _ Host) error {
		// Hostname and IdentityFile have already had their OpenSSH tokens expanded.
		h.Hostname = strings.ReplaceAll(h.Hostname, "%", "%%")
		h.IdentityFile = strings.ReplaceAll(h.IdentityFile, "%", "%%")
		data, err := toml.Marshal(h)
		if err != nil {
			return err
		}
		fields, err := tomledit.Parse(bytes.NewReader(data))
		if err != nil {
			return err
		}
		for _, item := range fields.Global.Items {
			kv := item.(*parser.KeyValue)
			if err := setHostField(doc, alias, kv.Name[0], kv.Value); err != nil {
				return err
			}
		}
		return nil
	})
}

func (c *Config) editHost(alias string, edit bool, change func(*tomledit.Document, Host) error) error {
	if !validAlias(alias) || Reserved(alias) {
		return policy.Fail("invalid_alias", "choose a valid, non-reserved alias")
	}
	return c.editHosts(func(doc *tomledit.Document) error {
		old, exists := c.hosts[alias]
		if !edit && exists {
			return policy.Fail("alias_exists", "alias %q already exists", alias)
		}
		if edit && !exists {
			return fmt.Errorf("host %q no longer exists", alias)
		}
		return change(doc, old)
	})
}

// setHostField keeps comments, unknown fields and policies on existing hosts,
// including hosts defined with dotted keys or inside an inline table.
func setHostField(doc *tomledit.Document, alias, field string, value parser.Value) error {
	key := parser.Key{"hosts", alias, field}
	if found := doc.First(key...); found != nil && found.IsMapping() {
		found.Value.X = value.X
		return nil
	}
	kv := &parser.KeyValue{Name: parser.Key{field}, Value: value}
	for n := 2; n >= 1; n-- {
		if parent := doc.First(key[:n]...); parent != nil {
			kv.Name = key[n:]
			if parent.IsSection() {
				parent.Items = append(parent.Items, kv)
				return nil
			}
			if inline, ok := parent.Value.X.(parser.Inline); ok {
				parent.Value.X = append(inline, kv)
				return nil
			}
			return fmt.Errorf("%s is not a table", key[:n])
		}
	}
	// An implicitly defined host may already use dotted keys in the global section.
	var implicit bool
	doc.Scan(func(k parser.Key, _ *tomledit.Entry) bool {
		implicit = key[:2].IsPrefixOf(k)
		return !implicit
	})
	if implicit {
		kv.Name = key
		doc.Global.Items = append(doc.Global.Items, kv)
	} else {
		doc.Sections = append(doc.Sections, &tomledit.Section{Heading: &parser.Heading{Name: key[:2]}, Items: []parser.Item{kv}})
	}
	return nil
}

func (c *Config) DeleteHost(alias string) error {
	return c.editHosts(func(doc *tomledit.Document) error {
		if _, ok := c.Overrides[alias]; !ok {
			return fmt.Errorf("%s is imported; remove it from your OpenSSH config", alias)
		}
		prefix := parser.Key{"hosts", alias}
		var entries []*tomledit.Entry
		doc.Scan(func(k parser.Key, e *tomledit.Entry) bool {
			if prefix.IsPrefixOf(k) {
				entries = append(entries, e)
			}
			return true
		})
		for i := len(entries) - 1; i >= 0; i-- {
			entries[i].Remove()
		}
		if len(entries) == 0 {
			return fmt.Errorf("host %q has no fkssh entry", alias)
		}
		return nil
	})
}

// Serialize writers, detect stale forms, and validate the complete replacement
// before publishing the new host list or replacing the active config file.
func (c *Config) editHosts(change func(*tomledit.Document) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	filename, err := filepath.EvalSymlinks(c.File)
	if err != nil {
		return err
	}
	lock := flock.New(filename+".lock", flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Close()
	data, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	if sha256.Sum256(data) != c.digest {
		return fmt.Errorf("configuration changed on disk; reload it before saving")
	}
	doc, err := tomledit.Parse(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if err = change(doc); err != nil {
		return err
	}
	var out bytes.Buffer
	if err = tomledit.Format(&out, doc); err != nil {
		return err
	}
	candidate := &Config{File: c.File, Dir: c.Dir, Home: c.Home, hosts: make(map[string]Host)}
	if _, err = candidate.decode(out.Bytes()); err != nil {
		return err
	}
	info, err := os.Stat(filename)
	if err != nil {
		return err
	}
	if err = atomicWrite(filename, out.Bytes(), info.Mode().Perm()); err != nil {
		return err
	}
	c.hosts, c.Overrides, c.openSSH, c.digest = candidate.hosts, candidate.Overrides, candidate.openSSH, candidate.digest
	return nil
}
