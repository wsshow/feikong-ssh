// Package credential stores passwords for verified SSH destinations.
package credential

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"feikong-ssh/internal/config"
)

const Directory = "credentials"

type Account struct {
	User, Address, Fingerprint string
}

func ForHost(h config.Host, fingerprint string) Account {
	if ip, err := netip.ParseAddr(h.Hostname); err == nil {
		h.Hostname = ip.String()
	} else {
		h.Hostname = strings.ToLower(h.Hostname)
	}
	return Account{h.User, h.Address(), fingerprint}
}

func (a Account) SavePrompt() string {
	return fmt.Sprintf("Save SSH password for %s@%s in .fkssh for future connections, including MCP? [y/N]", a.User, a.Address)
}

func (a Account) id() string {
	hash := sha256.Sum256([]byte(a.User + "\x00" + a.Address + "\x00" + a.Fingerprint))
	return hex.EncodeToString(hash[:])
}

// Other users must not be able to replace the credential directory itself.
func checkParent(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || (runtime.GOOS != "windows" && st.Mode().Perm()&0022 != 0) {
		return fmt.Errorf("credential parent %s must be a directory writable only by its owner", dir)
	}
	return nil
}

func checkPrivate(path string, directory bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if directory && !st.IsDir() || !directory && !st.Mode().IsRegular() {
		return fmt.Errorf("invalid credential path %s", path)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("credential path %s grants access to other users", path)
	}
	return nil
}

func readPrivate(path string) ([]byte, error) {
	if err := checkPrivate(path, false); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func (a Account) Load(dataDir string) ([]byte, error) {
	if err := checkParent(dataDir); err != nil {
		return nil, err
	}
	dir := filepath.Join(dataDir, Directory)
	if err := checkPrivate(dir, true); err != nil {
		return nil, err
	}
	id := a.id()
	data, err := readPrivate(filepath.Join(dir, id))
	if err != nil {
		return nil, err
	}
	return unseal(dir, id, data)
}

func (a Account) Save(dataDir string, password []byte) error {
	if len(password) == 0 || a.Fingerprint == "" {
		return errors.New("missing SSH password or verified fingerprint")
	}
	dir := filepath.Join(dataDir, Directory)
	if err := config.PrivateDir(dataDir); err != nil {
		return err
	}
	if err := checkParent(dataDir); err != nil {
		return err
	}
	if err := config.PrivateDir(dir); err != nil {
		return err
	}
	if err := checkPrivate(dir, true); err != nil {
		return err
	}
	id := a.id()
	data, err := seal(dir, id, password)
	if err != nil {
		return err
	}
	return config.AtomicWrite(filepath.Join(dir, id), data)
}
