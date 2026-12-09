package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// PrivateDir checks the final component so app-owned subdirectories are never
// followed into another directory, including ~/.ssh.
func PrivateDir(dir string) error {
	err := os.Mkdir(dir, 0700)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not an application data directory", dir)
	}
	return nil
}

// TransferDirs prepares the configured MCP transfer roots and resolves them
// before a caller checks a server-local path against the allowlist.
func (c *Config) TransferDirs() ([]string, error) {
	var roots []string
	for _, prefix := range c.Policy.LocalPathPrefixes {
		dir := filepath.Clean(c.Expand(prefix))
		var err error
		if dir == filepath.Join(c.Dir, "files") {
			if err = PrivateDir(c.Dir); err == nil {
				err = PrivateDir(dir)
			}
		} else {
			err = os.MkdirAll(dir, 0700)
		}
		if err != nil {
			return nil, fmt.Errorf("prepare MCP transfer directory %q: %w", dir, err)
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, err
		}
		roots = append(roots, root)
	}
	return roots, nil
}

func AtomicWrite(filename string, data []byte) error {
	return atomicWrite(filename, data, 0600)
}

func atomicWrite(filename string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(filename), ".fkssh-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), filename)
}
