package config

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	"github.com/creachadair/tomledit"
	"github.com/creachadair/tomledit/parser"
	"github.com/pelletier/go-toml/v2"
)

// EnsureMCPToken serializes first-time setup with other configuration edits.
func (c *Config) EnsureMCPToken() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var token string
	err := withLockedConfig(c.File, func(filename string, data []byte) error {
		var current struct {
			MCP struct {
				Token string `toml:"token"`
			}
		}
		if err := toml.Unmarshal(data, &current); err != nil {
			return err
		}
		token = current.MCP.Token
		if token != "" {
			return nil
		}
		doc, err := tomledit.Parse(bytes.NewReader(data))
		if err != nil {
			return err
		}
		var key [32]byte
		rand.Read(key[:])
		token = hex.EncodeToString(key[:])
		value, err := parser.ParseValue(strconv.Quote(token))
		if err != nil {
			return err
		}
		if err := setField(doc, parser.Key{"mcp", "token"}, value); err != nil {
			return err
		}
		var out bytes.Buffer
		if err := tomledit.Format(&out, doc); err != nil {
			return err
		}
		if err := AtomicWrite(filename, out.Bytes()); err != nil {
			return err
		}
		if sha256.Sum256(data) == c.digest {
			c.digest = sha256.Sum256(out.Bytes())
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}
