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
