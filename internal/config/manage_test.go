package config

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDirectDestinations(t *testing.T) {
	for target, want := range map[string]string{
		"nist@192.168.11.133": "192.168.11.133:22", "nist@node.example:2201": "node.example:2201", "nist@[::1]:2222": "[::1]:2222", "nist@::1": "[::1]:22", "nist@[::1]": "[::1]:22",
	} {
		user, host, p, err := destination(target)
		h := Host{Hostname: host, Port: 22}
		if p != nil {
			h.Port = *p
		}
		if err != nil || user != "nist" || h.Address() != want {
			t.Errorf("%s resolved to %s %s, %v", target, user, h.Address(), err)
		}
	}
	for _, target := range []string{"@host", "me@", "me@host:", "me@host:0", "me@host:65536", "me@[::1", "me@a@host", "me@a/b", "me@a b", "me@[abc]"} {
		if _, _, _, err := destination(target); err == nil {
			t.Errorf("accepted %q", target)
		}
	}
}

func TestHasSavedDestination(t *testing.T) {
	dir := t.TempDir()
	sshFile := filepath.Join(dir, "ssh.conf")
	if err := os.WriteFile(sshFile, []byte("Host imported\n  HostName Lab.Example\n  User nist\n  Port 2222\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "fkssh.toml")
	data := "[openssh]\nconfig_path = " + strconv.Quote(sshFile) + "\n[hosts.lab]\nhostname = '2001:db8::1'\nuser = 'nist'\n"
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]bool{
		"nist@[2001:0db8::1]:22": true,
		"nist@lab":               true,
		"nist@lab.example:2222":  true,
		"Nist@lab":               false,
		"nist@lab:2222":          false,
		"nist@lab.example":       false,
		"nist@new.example":       false,
	} {
		if err := c.PrepareLogin(target); err != nil {
			t.Fatal(err)
		}
		h, err := c.Host(target)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.HasSavedDestination(h); got != want {
			t.Errorf("HasSavedDestination(%q) = %t, want %t", target, got, want)
		}
	}
}

func TestHostEdits(t *testing.T) {
	for name, format := range map[string]string{
		"section": "[hosts.'lab.one']\nhostname='a' # address\nreadonly=true\nremote_path_prefixes=['/srv']\n",
		"dotted":  "hosts.'lab.one'.hostname='a' # address\nhosts.'lab.one'.readonly=true\nhosts.'lab.one'.remote_path_prefixes=['/srv']\n",
		"inline":  "hosts = {'lab.one' = {hostname='a', readonly=true,remote_path_prefixes=['/srv']}} # address\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "custom.toml")
			src := "# keep me\n" + format + "\n[openssh]\nread_config=false\n"
			if err := os.WriteFile(path, []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
			c, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			stale, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.SaveHost("lab.one", "nist@node:2222", "", true); err != nil {
				t.Fatal(err)
			}
			if err = c.SaveHost("new", "nist@host", "", false); err != nil {
				t.Fatal(err)
			}
			if err = c.SaveHost("new", "nist@other", "", false); err == nil {
				t.Fatal("overwrote alias")
			}
			if err = stale.DeleteHost("lab.one"); err == nil {
				t.Fatal("stale save succeeded")
			}
			reloaded, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			h, err := reloaded.Host("lab.one")
			if err != nil || h.User != "nist" || h.Port != 2222 || h.Hostname != "node" || !h.Readonly || len(h.RemotePathPrefixes) != 1 {
				t.Fatalf("edited host: %+v, %v", h, err)
			}
			data, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(data), "# keep me") || !strings.Contains(string(data), "# address") {
				t.Fatal("lost comments")
			}
			if err = c.DeleteHost("lab.one"); err != nil {
				t.Fatal(err)
			}
			reloaded, err = Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = reloaded.Host("lab.one"); err == nil {
				t.Fatal("deletion not persisted")
			}
			if _, err = reloaded.Host("new"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEditImportedHost(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fkssh.toml")
	ssh := filepath.Join(dir, "ssh.conf")
	original := "Host lab\n  HostName original.example\n  User ops\n  Port 2200\n"
	if err := os.WriteFile(ssh, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[openssh]\nconfig_path = "+strconv.Quote(ssh)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.SaveHost("lab", "dev@temporary.example:2222", "", true); err != nil {
		t.Fatal(err)
	}
	h, err := cfg.Host("lab")
	if err != nil || h.User != "dev" || h.Port != 2222 || !cfg.Managed("lab") {
		t.Fatalf("override: %+v %v", h, err)
	}
	if err = cfg.DeleteHost("lab"); err != nil {
		t.Fatal(err)
	}
	h, err = cfg.Host("lab")
	if err != nil || h.Hostname != "original.example" || h.User != "ops" || cfg.Managed("lab") {
		t.Fatalf("restored: %+v %v", h, err)
	}
	contents, err := os.ReadFile(ssh)
	if err != nil || string(contents) != original {
		t.Fatal("OpenSSH file changed")
	}
}

func TestSaveConnectedHostKeepsOriginalSettings(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.toml")
	sshFile := filepath.Join(dir, "ssh.conf")
	if err := os.WriteFile(sshFile, []byte("Host saved-*\n  IdentityFile ~/.ssh/other\n  ProxyJump unrelated\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("[openssh]\nconfig_path = "+strconv.Quote(sshFile)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []Host{
		{Alias: "saved-direct", Hostname: "127.0.0.1", User: "nist", Port: 22, Jump: []string{}},
		{Alias: "saved-jump", Hostname: "fe80::1%home", User: "nist", Port: 2201, IdentityFile: filepath.Join(dir, "%r-key"), Jump: []string{"bastion"}, Readonly: true, RemotePathPrefixes: []string{"/srv"}},
	} {
		if err := c.SaveConnectedHost(h.Alias, h); err != nil {
			t.Fatal(err)
		}
		fresh, err := Load(file)
		if err != nil {
			t.Fatal(err)
		}
		got, err := fresh.Host(h.Alias)
		if err != nil {
			t.Fatal(err)
		}
		if got.Address() != h.Address() || got.User != h.User || got.IdentityFile != h.IdentityFile || got.Readonly != h.Readonly || !slices.Equal(got.Jump, h.Jump) || !slices.Equal(got.RemotePathPrefixes, h.RemotePathPrefixes) {
			t.Fatalf("saved %+v, want %+v", got, h)
		}
	}
}

func TestInventoryPreviewOnFreshHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FKSSH_CONFIG", "")
	cfg, err := LoadPreview("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ParseInventory(strings.NewReader("lab ops@offline.example\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.Dir); !os.IsNotExist(err) {
		t.Fatal("preview created local state", err)
	}
}
