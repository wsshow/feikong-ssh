package tui

import (
	"os"
	"path/filepath"
	"testing"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/credential"
)

func TestFailedBatchDiscardsStagedPasswords(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("[openssh]\nread_config=false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := c.PrepareImport("lab", "user@server", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := importBatch(c, []config.HostImport{entry, entry}, [][]byte{[]byte("first"), []byte("second")}); err == nil {
		t.Fatal("accepted a duplicate alias")
	}
	if len(c.Hosts()) != 0 {
		t.Fatal("partially published batch")
	}
	files, err := os.ReadDir(filepath.Join(c.Dir, credential.Directory))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Name() != "key" && f.Name() != "key.lock" {
			t.Fatal("left a staged credential after failure")
		}
	}
	if err := importBatch(c, []config.HostImport{entry}, [][]byte{[]byte("retry")}); err != nil {
		t.Fatal(err)
	}
}
