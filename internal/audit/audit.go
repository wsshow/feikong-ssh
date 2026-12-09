package audit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/policy"
)

type Logger struct {
	dir   string
	token string
	mu    sync.RWMutex
}

func New(c *config.Config) *Logger {
	token := os.Getenv(c.MCP.TokenEnv)
	if token == "" {
		token = c.MCP.Token
	}
	return &Logger{dir: c.Dir, token: token}
}

type record struct {
	Time       time.Time `json:"time"`
	Entry      string    `json:"entry"`
	Host       string    `json:"host,omitempty"`
	Action     string    `json:"action"`
	Command    string    `json:"command,omitempty"`
	Path       string    `json:"path,omitempty"`
	Result     string    `json:"result"`
	DurationMS int64     `json:"duration_ms"`
	ErrorCode  string    `json:"error_code,omitempty"`
}

var privateKey = regexp.MustCompile("(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*")

func (l *Logger) SetToken(token string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.token = token
}

func (l *Logger) Redact(s string) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	s = privateKey.ReplaceAllString(s, "[redacted]")
	if l.token != "" {
		s = strings.ReplaceAll(s, l.token, "[redacted]")
	}
	return s
}

func (l *Logger) Record(entry, host, action, command, path string, start time.Time, err error, failed bool) error {
	r := record{
		Time: start.UTC(), Entry: entry, Host: l.Redact(host), Action: action,
		Command: l.Redact(command), Path: l.Redact(path), Result: "ok",
		DurationMS: time.Since(start).Milliseconds(), ErrorCode: policy.Code(err),
	}
	if err != nil || failed {
		r.Result = "failed"
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	dir := filepath.Join(l.dir, "logs")
	if err := config.PrivateDir(l.dir); err != nil {
		return err
	}
	if err := config.PrivateDir(dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if st, err := root.Lstat("audit.log"); err == nil && !st.Mode().IsRegular() {
		return policy.Fail("path_denied", "audit.log must be a regular file")
	}
	f, err := root.OpenFile("audit.log", os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return errors.Join(err, f.Close())
}
