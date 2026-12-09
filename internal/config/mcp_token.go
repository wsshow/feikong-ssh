package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/gofrs/flock"
)

// StoredMCPToken loads the per-user HTTP credential, creating it on first use.
func (c *Config) StoredMCPToken() (token, path string, err error) {
	if err := PrivateDir(c.Dir); err != nil {
		return "", "", err
	}
	dir, err := os.Stat(c.Dir)
	if err != nil {
		return "", "", err
	}
	if runtime.GOOS != "windows" && dir.Mode().Perm()&0022 != 0 {
		return "", "", fmt.Errorf("%s must not be group- or world-writable", c.Dir)
	}
	path = filepath.Join(c.Dir, "mcp.token")
	lock := flock.New(path+".lock", flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return "", "", err
	}
	defer lock.Close()

	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		var key [32]byte
		rand.Read(key[:])
		token = hex.EncodeToString(key[:])
		return token, path, AtomicWrite(path, []byte(token+"\n"))
	}
	if err != nil {
		return "", "", err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return "", "", fmt.Errorf("%s must be a private regular file", path)
	}
	if info.Size() > 65 {
		return "", "", fmt.Errorf("invalid MCP token file %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	token = strings.TrimSuffix(string(data), "\n")
	if key, err := hex.DecodeString(token); err != nil || len(key) != 32 {
		return "", "", fmt.Errorf("invalid MCP token file %s", path)
	}
	return token, path, nil
}
