package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestEnsureMCPToken(t *testing.T) {
	for name, mcp := range map[string]string{
		"section": "[mcp]\ntoken = '' # token comment",
		"inline":  "mcp = {http_addr='localhost:8080'}",
		"dotted":  "mcp.http_addr='localhost:8080'",
		"missing": "",
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "custom.toml")
			if err := os.WriteFile(file, []byte(mcp+"\n# keep\n[openssh]\nread_config=false\n"), 0644); err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			var tokens [4]string
			for i := range tokens {
				cfg, err := Load(file)
				if err != nil {
					t.Fatal(err)
				}
				wg.Go(func() {
					var err error
					tokens[i], err = cfg.EnsureMCPToken()
					if err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			fresh, err := Load(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, token := range tokens {
				if len(token) != 64 || token != fresh.MCP.Token {
					t.Fatal("concurrent starts did not share the saved token")
				}
			}
			fi, err := os.Stat(file)
			if err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0600) {
				t.Fatal("token configuration is not private", err)
			}
			data, err := os.ReadFile(file)
			if err != nil || !strings.Contains(string(data), "# keep") || (name == "section" && !strings.Contains(string(data), "# token comment")) {
				t.Fatal("lost configuration comments", err)
			}
		})
	}
}
