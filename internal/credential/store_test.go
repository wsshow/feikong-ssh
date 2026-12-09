package credential

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"feikong-ssh/internal/config"
)

func TestConcurrentSaveAndAccountBinding(t *testing.T) {
	dir := t.TempDir()
	accounts := []Account{{"alice", "server:22", "fingerprint", ""}, {"bob", "server:22", "fingerprint", ""}}
	password := []byte("distinctive-test-password")
	var group sync.WaitGroup
	for _, account := range accounts {
		group.Go(func() {
			if err := account.Save(dir, password); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	for _, account := range accounts {
		got, err := account.Load(dir)
		if err != nil || !bytes.Equal(got, password) {
			t.Fatal("could not recover saved password", err)
		}
	}
	otherKey := accounts[0]
	otherKey.Fingerprint = "replacement"
	if _, err := otherKey.Load(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credential found for a different host key: %v", err)
	}
	path := func(a Account) string { return filepath.Join(dir, Directory, a.id()) }
	data, err := os.ReadFile(path(accounts[0]))
	if err != nil || bytes.Contains(data, password) {
		t.Fatal("expected encrypted record", err)
	}
	if err := os.WriteFile(path(accounts[1]), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts[1].Load(dir); err == nil {
		t.Fatal("accepted a credential copied from another account")
	}
}

func TestImportedPasswordBindsToFirstVerifiedKey(t *testing.T) {
	dir := t.TempDir()
	h := config.Host{User: "alice", Hostname: "server", Port: 22}
	want := []byte("p\nass word")
	_, err := Stage(dir, &h, want)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ForHost(h, "").Load(dir); err == nil {
		t.Fatal("released password without verified fingerprint")
	}
	for range 2 {
		got, err := ForHost(h, "first key").Load(dir)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("failed to load verified password", err)
		}
	}
	if _, err := ForHost(h, "second key").Load(dir); err == nil {
		t.Fatal("released bound password to another key")
	}
	h.Port = 23
	if _, err := ForHost(h, "first key").Load(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("found password for different port", err)
	}
}
