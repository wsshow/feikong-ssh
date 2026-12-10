// Package credential stores passwords for verified SSH destinations.
package credential

import (
	"bytes"
	"crypto/rand"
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
	"github.com/gofrs/flock"
)

const Directory = "credentials"

type Account struct {
	User, Address, Fingerprint string
	ref                        string
}

func ForHost(h config.Host, fingerprint string) Account {
	if ip, err := netip.ParseAddr(h.Hostname); err == nil {
		h.Hostname = ip.String()
	} else {
		h.Hostname = strings.ToLower(h.Hostname)
	}
	return Account{h.User, h.Address(), fingerprint, h.PasswordRef}
}

func (a Account) SavePrompt() string {
	return fmt.Sprintf("Save SSH password for %s@%s in .fkssh for future connections, including MCP? [y/N]", a.User, a.Address)
}

func (a Account) id() string {
	binding := a.Fingerprint
	if a.ref != "" {
		binding = "import:" + a.ref
	}
	hash := sha256.Sum256([]byte(a.User + "\x00" + a.Address + "\x00" + binding))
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
	if a.ref == "" {
		return loadRecord(dir, id)
	}
	if a.Fingerprint == "" {
		return nil, errors.New("missing verified SSH fingerprint")
	}
	// Serialize the first binding with other clients and interactive password updates.
	lock := flock.New(filepath.Join(dir, id+".lock"), flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return nil, err
	}
	defer lock.Close()
	record, err := loadRecord(dir, id)
	if err != nil {
		return nil, err
	}
	defer clear(record)
	fp, password, ok := bytes.Cut(record, []byte{'\n'})
	if !ok || len(password) == 0 {
		return nil, errors.New("invalid imported SSH credential")
	}
	if len(fp) == 0 {
		if err := a.writeImported(dir, password); err != nil {
			return nil, err
		}
	} else if string(fp) != a.Fingerprint {
		return nil, errors.New("saved SSH password belongs to a different host key")
	}
	return bytes.Clone(password), nil
}

func loadRecord(dir, id string) ([]byte, error) {
	data, err := readPrivate(filepath.Join(dir, id))
	if err != nil {
		return nil, err
	}
	return unseal(dir, id, data)
}

// Stage writes a fresh encrypted record. The alias gains access only when
// its reference is published in the config. A failed import discards it.
func Stage(dataDir string, h *config.Host, password []byte) (discard func() error, err error) {
	h.PasswordRef = rand.Text()
	a := ForHost(*h, h.HostKeyFingerprint)
	dir, err := prepareDirectory(dataDir)
	if err != nil {
		return nil, err
	}
	if err := a.writeImported(dir, password); err != nil {
		return nil, err
	}
	return func() error { return os.Remove(filepath.Join(dir, a.id())) }, nil
}

func (a Account) writeImported(dir string, password []byte) error {
	record := append([]byte(a.Fingerprint+"\n"), password...)
	defer clear(record)
	return writeRecord(dir, a.id(), record)
}

func (a Account) Save(dataDir string, password []byte) error {
	if len(password) == 0 || a.Fingerprint == "" {
		return errors.New("missing SSH password or verified fingerprint")
	}
	dir, err := prepareDirectory(dataDir)
	if err != nil {
		return err
	}
	if a.ref == "" {
		return writeRecord(dir, a.id(), password)
	}
	lock := flock.New(filepath.Join(dir, a.id()+".lock"), flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Close()
	return a.writeImported(dir, password)
}

func prepareDirectory(dataDir string) (string, error) {
	dir := filepath.Join(dataDir, Directory)
	if err := config.PrivateDir(dataDir); err != nil {
		return "", err
	}
	if err := checkParent(dataDir); err != nil {
		return "", err
	}
	if err := config.PrivateDir(dir); err != nil {
		return "", err
	}
	if err := checkPrivate(dir, true); err != nil {
		return "", err
	}
	return dir, nil
}

func writeRecord(dir, id string, password []byte) error {
	data, err := seal(dir, id, password)
	if err != nil {
		return err
	}
	return config.AtomicWrite(filepath.Join(dir, id), data)
}

// ReplaceImported rotates an offline password in its current record. If no
// explicit pin is configured, retain the key bound by the first verified use.
func (a Account) ReplaceImported(dataDir string, password []byte) error {
	if a.ref == "" || len(password) == 0 {
		return errors.New("missing imported password reference or password")
	}
	dir, err := prepareDirectory(dataDir)
	if err != nil {
		return err
	}
	id := a.id()
	lock := flock.New(filepath.Join(dir, id+".lock"), flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Close()
	if a.Fingerprint == "" {
		record, err := loadRecord(dir, id)
		defer clear(record)
		if err == nil {
			fp, _, ok := bytes.Cut(record, []byte{'\n'})
			if !ok {
				return errors.New("invalid imported SSH credential")
			}
			a.Fingerprint = string(fp)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return a.writeImported(dir, password)
}

// Remove forgets a single record. Keep an imported alias's reference so that
// deleting it cannot reactivate an older fingerprint-bound login password.
func (a Account) Remove(dataDir string) error {
	if a.ref == "" && a.Fingerprint == "" {
		return errors.New("missing SSH fingerprint")
	}
	dir := filepath.Join(dataDir, Directory)
	if err := checkParent(dataDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := checkPrivate(dir, true); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	id := a.id()
	// A concurrent first load of an imported password may write its fingerprint.
	lock := flock.New(filepath.Join(dir, id+".lock"), flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Close()
	err := os.Remove(filepath.Join(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
