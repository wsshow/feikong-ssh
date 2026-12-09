package integration

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/hostkey"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestConfigAndOpenSSH(t *testing.T) {
	home := tempHome(t)
	sshDir := filepath.Join(home, ".ssh")
	check(t, os.Mkdir(sshDir, 0700))
	check(t, os.Mkdir(filepath.Join(sshDir, "conf.d"), 0700))
	configFile := filepath.Join(sshDir, "config")
	base := []byte("Include conf.d/*.conf\n\nHost prod-* !prod-excluded\n  User inherited\n  Port 2201\n\nMatch exec \"printf should-not-run\"\n  HostName unwanted\n\nHost strict\n  HostName strict.example.org\n")
	check(t, os.WriteFile(configFile, base, 0600))
	includedFile := filepath.Join(sshDir, "conf.d", "hosts.conf")
	included := []byte("Host bastion\n  HostName jump.example.org\nHost prod-one\n  HostName ssh.example.org\n  IdentityFile ~/.ssh/%n\n  ProxyJump bastion,other@127.0.0.1:2224\n")
	check(t, os.WriteFile(includedFile, included, 0600))

	c, err := config.Load("")
	check(t, err)
	generated, err := os.ReadFile(c.File)
	check(t, err)
	if len(generated) == 0 || c.Defaults.MaxOutputBytes != 1048576 || time.Duration(c.Defaults.IdleTimeout) != 10*time.Minute {
		t.Fatalf("incorrect generated default: %+v", c.Defaults)
	}
	if runtime.GOOS != "windows" {
		for name, mode := range map[string]os.FileMode{c.Dir: 0700, c.File: 0600} {
			st, err := os.Stat(name)
			check(t, err)
			if got := st.Mode().Perm(); got != mode {
				t.Fatalf("%s mode %o want %o", name, got, mode)
			}
		}
	}
	host, err := c.Host("prod-one")
	check(t, err)
	if host.Hostname != "ssh.example.org" || host.User != "inherited" || host.Port != 2201 ||
		len(host.Jump) != 2 || host.IdentityFile != filepath.Join(sshDir, "prod-one") {
		t.Fatalf("unexpected merged host: %+v", host)
	}
	chain, err := c.Chain("prod-one")
	check(t, err)
	if len(chain) != 3 || chain[1].User != "other" || chain[1].Port != 2224 {
		t.Fatalf("unexpected jump chain: %+v", chain)
	}
	_, err = c.Host("prod-unknown")
	wantCode(t, err, "host_not_found")

	override := []byte("[defaults]\nreadonly = true\n[hosts.prod-one]\nport = 22\njump = []\nhostname = 'overridden.example.org'\n")
	check(t, os.WriteFile(c.File, override, 0600))
	c, err = config.Load("")
	check(t, err)
	host, err = c.Host("prod-one")
	check(t, err)
	if host.Hostname != "overridden.example.org" || host.Port != 22 || len(host.Jump) != 0 || !host.Readonly || host.User != "inherited" {
		t.Fatalf("explicit overrides lost: %+v", host)
	}
	for name, want := range map[string][]byte{c.File: override, configFile: base, includedFile: included} {
		got, err := os.ReadFile(name)
		check(t, err)
		if string(got) != string(want) {
			t.Fatalf("%s changed on read", name)
		}
	}
	explicit := filepath.Join(home, "explicit.toml")
	if _, err := config.Load(explicit); !os.IsNotExist(err) {
		t.Fatalf("missing explicit config: %v", err)
	}
	t.Setenv("FKSSH_CONFIG", explicit)
	if _, err := config.Load(""); !os.IsNotExist(err) {
		t.Fatalf("missing environment config: %v", err)
	}
	check(t, os.WriteFile(explicit, []byte("[hosts.ssh]\nuser = 'test'\n"), 0600))
	if _, err := config.Load(""); err == nil {
		t.Fatal("reserved config name accepted")
	}
	c, err = config.Load(c.File)
	check(t, err)
	if c.File == explicit {
		t.Fatal("explicit path did not take precedence over environment")
	}
}

func TestHostKey(t *testing.T) {
	home := tempHome(t)
	c, err := config.Load("")
	check(t, err)
	sshDir := filepath.Join(home, ".ssh")
	check(t, os.Mkdir(sshDir, 0700))
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	known, other := addr.String(), "127.0.0.2:2223"
	signer, _ := keyPair(t)
	changed, _ := keyPair(t)
	systemFile := filepath.Join(sshDir, "known_hosts")
	systemData := knownhosts.Line([]string{known}, signer.PublicKey()) + "\n"
	check(t, os.WriteFile(systemFile, []byte(systemData), 0600))
	verify := hostkey.Callback(context.Background(), c, "", nil, func(string) {})
	check(t, verify(known, addr, signer.PublicKey()))
	wantCode(t, verify(other, addr, signer.PublicKey()), "host_key_unknown")
	wantCode(t, verify(known, addr, changed.PublicKey()), "host_key_mismatch")
	count := 0
	trust := hostkey.Callback(context.Background(), c, "", func(_ context.Context, address, fingerprint string) (bool, error) {
		count++
		if address != other || fingerprint != ssh.FingerprintSHA256(signer.PublicKey()) {
			return false, fmt.Errorf("incorrect trust prompt %s %s", address, fingerprint)
		}
		return true, nil
	}, func(string) {})
	check(t, trust(other, addr, signer.PublicKey()))
	check(t, verify(other, addr, signer.PublicKey()))
	wantCode(t, trust(other, addr, changed.PublicKey()), "host_key_mismatch")
	if count != 1 {
		t.Fatalf("trust prompted %d times", count)
	}
	data, err := os.ReadFile(systemFile)
	check(t, err)
	if string(data) != systemData {
		t.Fatal("OpenSSH known_hosts was modified")
	}
	appData, err := os.ReadFile(filepath.Join(c.Dir, "known_hosts"))
	check(t, err)
	if string(appData) != knownhosts.Line([]string{other}, signer.PublicKey())+"\n" {
		t.Fatalf("unexpected fkssh known_hosts: %s", appData)
	}
}
