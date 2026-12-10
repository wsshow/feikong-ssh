package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/credential"
	"golang.org/x/crypto/ssh"
)

func runHosts(t *testing.T, e env, input string, success bool, args ...string) string {
	t.Helper()
	cmd, _ := e.command(t, append([]string{"hosts"}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	var out, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	err := cmd.Run()
	if (err == nil) != success {
		t.Fatalf("hosts %v: %v, %s", args, err, diagnostics.String())
	}
	if !success && out.Len() == 0 {
		return diagnostics.String()
	}
	return out.String()
}

func TestOfflineCLIForMCP(t *testing.T) {
	e := testEnv(t, "", false)
	const secret = "  offline fixture pass  "
	f := newFixtureWithAuth(t, &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if c.User() == "tester" && string(p) == secret {
			return nil, nil
		}
		return nil, fmt.Errorf("invalid fixture credentials")
	}})
	target := "tester@" + f.listener.Addr().String()
	pin := ssh.FingerprintSHA256(f.key)
	runHosts(t, e, secret+"\r\n", true, "add", "offline", target, "--password-stdin", "--fingerprint", pin)
	runHosts(t, e, "", false, "add", "offline", target)
	if f.connections.Load() != 0 {
		t.Fatal("add opened SSH connection")
	}
	s, ctx := stdio(t, e)
	call(t, ctx, s, "ping", map[string]any{"host": "offline"}, "")
	verify := func(ok bool, code string) {
		t.Helper()
		var result struct {
			Connected   bool
			ErrorCode   string `json:"error_code"`
			Fingerprint string
		}
		check(t, json.Unmarshal([]byte(runHosts(t, e, "", ok, "check", "offline", "--json")), &result))
		if result.Connected != ok || result.ErrorCode != code || ok && result.Fingerprint != pin {
			t.Fatalf("unexpected check: %+v", result)
		}
	}
	verify(true, "")
	runHosts(t, e, "different\n", true, "password", "set", "offline", "--password-stdin")
	verify(false, "auth_failed")
	runHosts(t, e, secret, true, "password", "set", "offline", "--password-stdin")
	verify(true, "")
	runHosts(t, e, "", true, "password", "remove", "offline")
	verify(false, "auth_failed")
	runHosts(t, e, secret, true, "password", "set", "offline", "--password-stdin")
	runHosts(t, e, "", true, "edit", "offline", "--fingerprint=")
	verify(false, "host_key_unknown")
	runHosts(t, e, "", true, "edit", "offline", "--fingerprint", ssh.FingerprintSHA256(e.remote.key))
	verify(false, "host_key_mismatch")
	for _, path := range []string{e.configFile, filepath.Join(e.a.Config.Dir, "logs", "audit.log")} {
		data, err := os.ReadFile(path)
		check(t, err)
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("plaintext password in", path)
		}
	}
}

func TestCLIInventoryAndHostEdits(t *testing.T) {
	e := testEnv(t, "", false)
	before, err := os.ReadFile(e.configFile)
	check(t, err)
	inv := "batch ops@[::1]:2222\nread-only\n"
	preview := runHosts(t, e, inv, true, "import", "-", "--dry-run")
	if !strings.Contains(preview, "ops@[::1]:2222") {
		t.Fatal(preview)
	}
	failure := runHosts(t, e, "a tester@localhost\na tester@other\n", false, "import", "-")
	if !strings.Contains(failure, "line 2") {
		t.Fatal(failure)
	}
	after, err := os.ReadFile(e.configFile)
	check(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("failed batch or dry run changed config")
	}
	runHosts(t, e, inv, true, "import", "-")
	runHosts(t, e, "", true, "edit", "read-only", "-i", "~/new-key", "--jump", "batch,target")
	var show struct {
		IdentityFile string `json:"identity_file"`
		Jump         []string
		Readonly     bool
		Prefixes     []string `json:"remote_path_prefixes"`
	}
	check(t, json.Unmarshal([]byte(runHosts(t, e, "", true, "show", "read-only", "--json")), &show))
	if show.IdentityFile != filepath.Join(e.home, "new-key") || strings.Join(show.Jump, ",") != "batch,target" || !show.Readonly || strings.Join(show.Prefixes, ",") != "/allowed" {
		t.Fatalf("bad partial edit: %+v", show)
	}
	runHosts(t, e, "", true, "edit", "read-only", "--jump=")
	runHosts(t, e, "", true, "remove", "batch")
	if strings.Contains(runHosts(t, e, "", true, "list", "--json"), "batch") {
		t.Fatal("batch still listed")
	}
	if !strings.Contains(runHosts(t, e, "", true), "ALIAS") {
		t.Fatal("missing original hosts table")
	}
}

func TestCLIRemoveLoginPassword(t *testing.T) {
	e := testEnv(t, "", false)
	h, err := e.a.Config.Host("target")
	check(t, err)
	a := credential.ForHost(h, ssh.FingerprintSHA256(e.remote.key))
	check(t, a.Save(e.a.Config.Dir, []byte("fixture-login-password")))
	runHosts(t, e, "", true, "password", "remove", "target")
	if _, err := a.Load(e.a.Config.Dir); !os.IsNotExist(err) {
		t.Fatal("login password still present", err)
	}
	cfg, err := config.Load(e.configFile)
	check(t, err)
	if _, err := cfg.Host("target"); err != nil {
		t.Fatal("removed host too", err)
	}
}

func TestCLIKeyAndJump(t *testing.T) {
	e := testEnv(t, "", true)
	runHosts(t, e, "", true, "add", "via", "tester@"+e.remote.listener.Addr().String(), "-i", e.keyFile, "--jump", "bastion-one,bastion-two")
	output := runHosts(t, e, "", true, "check", "via", "--json")
	if !strings.Contains(output, ssh.FingerprintSHA256(e.remote.key)) {
		t.Fatal(output)
	}
}
