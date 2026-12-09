package job

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"feikong-ssh/internal/audit"
	"feikong-ssh/internal/config"
	remoteexec "feikong-ssh/internal/exec"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
	"github.com/gofrs/flock"
)

type State string

const (
	Running   State = "running"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"
	Lost      State = "lost"
)

type Meta struct {
	ID              string     `json:"job_id"`
	State           State      `json:"state"`
	Host            string     `json:"host"`
	Command         string     `json:"command"`
	CWD             string     `json:"cwd,omitempty"`
	PID             int        `json:"pid"`
	CancelRequested bool       `json:"cancel_requested"`
	ExitCode        *int       `json:"exit_code"`
	ErrorCode       string     `json:"error_code,omitempty"`
	StdoutTruncated bool       `json:"stdout_truncated"`
	StderrTruncated bool       `json:"stderr_truncated"`
	Started         time.Time  `json:"started_at"`
	Finished        *time.Time `json:"finished_at,omitempty"`
}

type Manager struct {
	config  *config.Config
	runner  remoteexec.Runner
	audit   *audit.Logger
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	running sync.WaitGroup
}

func New(c *config.Config, runner remoteexec.Runner, logger *audit.Logger) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{config: c, runner: runner, audit: logger, ctx: ctx, cancel: cancel}
}

func (m *Manager) dir() string { return filepath.Join(m.config.Dir, "jobs") }

func validID(id string) bool {
	if len(id) < 26 || len(id) > 64 {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '2' || r > '7')
	}) < 0
}

func (m *Manager) existing(id string) (string, error) {
	if !validID(id) {
		return "", policy.Fail("not_supported", "invalid job ID")
	}
	dir := filepath.Join(m.dir(), id)
	st, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", policy.Fail("not_supported", "unknown job %q", id)
	}
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", policy.Fail("path_denied", "invalid job directory")
	}
	return dir, nil
}

func (m *Manager) Create(host, command, cwd string) (Meta, error) {
	if err := m.runner.Validate(host, command, cwd); err != nil {
		return Meta{}, err
	}
	for _, dir := range []string{m.config.Dir, m.dir()} {
		if err := config.PrivateDir(dir); err != nil {
			return Meta{}, err
		}
	}
	meta := Meta{ID: rand.Text(), State: Running, Host: host, Command: command, CWD: cwd, Started: time.Now().UTC()}
	dir := filepath.Join(m.dir(), meta.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		return Meta{}, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
		}
	}()
	for _, stream := range []string{"stdout", "stderr"} {
		f, err := os.OpenFile(filepath.Join(dir, stream), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return Meta{}, err
		}
		if err := f.Close(); err != nil {
			return Meta{}, err
		}
	}
	if err := save(dir, meta); err != nil {
		return Meta{}, err
	}
	complete = true
	return meta, nil
}

func save(dir string, meta Meta) error {
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return config.AtomicWrite(filepath.Join(dir, "meta.json"), append(data, '\n'))
}

// Every read-modify-write holds the same cross-process lock. A separate
// lock inode survives atomic replacement of meta.json.
func (m *Manager) update(id string, fn func(*Meta) (bool, error)) (Meta, error) {
	dir, err := m.existing(id)
	if err != nil {
		return Meta{}, err
	}
	lock := flock.New(filepath.Join(dir, "meta.lock"), flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return Meta{}, err
	}
	defer lock.Close()
	data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return Meta{}, err
	}
	var meta Meta
	if err := json.Unmarshal(data, &meta); err != nil {
		return Meta{}, err
	}
	dirty, err := fn(&meta)
	if err == nil && dirty {
		err = save(dir, meta)
	}
	return meta, err
}

func (m *Manager) changed(meta *Meta) bool {
	if meta.State != Running {
		return false
	}
	if meta.PID == 0 {
		if time.Since(meta.Started) < time.Duration(m.config.Defaults.ConnectTimeout)+5*time.Second {
			return false
		}
	} else if processAlive(meta.PID) {
		return false
	}
	now := time.Now().UTC()
	meta.State, meta.Finished = Lost, &now
	return true
}

func (m *Manager) Status(id string) (Meta, error) {
	return m.update(id, func(meta *Meta) (bool, error) { return m.changed(meta), nil })
}

func (m *Manager) List() ([]Meta, error) {
	list := []Meta{}
	dirs, err := os.ReadDir(m.dir())
	if errors.Is(err, fs.ErrNotExist) {
		return list, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() || !validID(d.Name()) {
			continue
		}
		meta, err := m.Status(d.Name())
		if errors.Is(err, fs.ErrNotExist) {
			// A concurrent Create has not published its metadata yet.
			continue
		}
		if err != nil {
			return nil, err
		}
		list = append(list, meta)
	}
	slices.SortFunc(list, func(a, b Meta) int { return b.Started.Compare(a.Started) })
	return list, nil
}

func (m *Manager) Cancel(id string) (Meta, error) {
	return m.update(id, func(meta *Meta) (bool, error) {
		if m.changed(meta) {
			return true, nil
		}
		if meta.State == Running && !meta.CancelRequested {
			meta.CancelRequested = true
			return true, nil
		}
		return false, nil
	})
}

func (m *Manager) claim(id string) (Meta, error) {
	return m.update(id, func(meta *Meta) (bool, error) {
		if meta.State != Running || meta.PID != 0 {
			return false, policy.Fail("not_supported", "job %q already has an owner or has ended", id)
		}
		meta.PID = os.Getpid()
		return true, nil
	})
}

func (m *Manager) finish(id string, result remoteexec.Result, runErr error) (Meta, error) {
	return m.update(id, func(meta *Meta) (bool, error) {
		if meta.State != Running {
			return false, nil
		}
		now := time.Now().UTC()
		meta.Finished = &now
		meta.StdoutTruncated, meta.StderrTruncated = result.StdoutTruncated, result.StderrTruncated
		switch {
		case meta.CancelRequested || errors.Is(runErr, context.Canceled):
			meta.State = Cancelled
		case runErr != nil:
			meta.State, meta.ErrorCode = Failed, policy.Code(runErr)
		case result.ExitCode == 0:
			meta.State, meta.ExitCode = Succeeded, &result.ExitCode
		default:
			meta.State, meta.ExitCode = Failed, &result.ExitCode
		}
		return true, nil
	})
}

// FailStart finalizes a job only if a detached owner has not claimed it yet.
func (m *Manager) FailStart(id string, cause error) error {
	_, err := m.update(id, func(meta *Meta) (bool, error) {
		if meta.PID != 0 || meta.State != Running {
			return false, nil
		}
		now := time.Now().UTC()
		meta.State, meta.ErrorCode, meta.Finished = Failed, policy.Code(cause), &now
		return true, nil
	})
	return err
}

func (m *Manager) Start(host, command, cwd string) (Meta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return Meta{}, io.ErrClosedPipe
	}
	meta, err := m.Create(host, command, cwd)
	if err != nil {
		return Meta{}, err
	}
	meta, err = m.claim(meta.ID)
	if err != nil {
		return Meta{}, err
	}
	m.running.Go(func() { _ = m.run(m.ctx, meta, "mcp", pool.Prompts{}, nil) })
	return meta, nil
}

func (m *Manager) Supervise(ctx context.Context, id string, prompts pool.Prompts, ready func(error) error) error {
	meta, err := m.claim(id)
	if err != nil {
		_ = ready(err)
		return err
	}
	return m.run(ctx, meta, "cli", prompts, ready)
}

func (m *Manager) run(parent context.Context, meta Meta, entry string, prompts pool.Prompts, ready func(error) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if meta.CancelRequested {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			current, err := m.Status(meta.ID)
			if err == nil && current.CancelRequested {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	defer func() { cancel(); <-done }()
	result, runErr := m.execute(ctx, meta, prompts, ready)
	final, err := m.finish(meta.ID, result, runErr)
	auditErr := m.audit.Record(entry, meta.Host, "job_run", meta.Command, meta.CWD, meta.Started,
		errors.Join(runErr, err), final.State != Succeeded)
	return errors.Join(err, auditErr)
}

func (m *Manager) execute(ctx context.Context, meta Meta, prompts pool.Prompts, ready func(error) error) (remoteexec.Result, error) {
	var l *pool.Lease
	if ready != nil {
		var err error
		l, err = m.runner.Pool.Acquire(ctx, meta.Host, prompts)
		notifyErr := ready(err)
		if l != nil {
			defer l.Release()
		}
		if err = errors.Join(err, notifyErr); err != nil {
			return remoteexec.Result{}, err
		}
	}
	dir := filepath.Join(m.dir(), meta.ID)
	stdout, err := os.OpenFile(filepath.Join(dir, "stdout"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return remoteexec.Result{}, err
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(filepath.Join(dir, "stderr"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return remoteexec.Result{}, err
	}
	defer stderr.Close()
	result, err := m.runner.Run(ctx, prompts, meta.Host, meta.Command, meta.CWD, -1, stdout, stderr)
	return result, errors.Join(err, stdout.Sync(), stderr.Sync())
}

type Output struct {
	Stdout       string `json:"stdout"`
	Stderr       string `json:"stderr"`
	StdoutOffset int64  `json:"stdout_offset"`
	StderrOffset int64  `json:"stderr_offset"`
}

func (m *Manager) Output(id string, stdoutOffset, stderrOffset, limit int64) (Output, error) {
	if stdoutOffset < 0 || stderrOffset < 0 || limit < 0 {
		return Output{}, policy.Fail("policy_denied", "offsets and limit must be nonnegative")
	}
	dir, err := m.existing(id)
	if err != nil {
		return Output{}, err
	}
	if limit == 0 || limit > m.config.Defaults.MaxOutputBytes {
		limit = m.config.Defaults.MaxOutputBytes
	}
	stdout, so, err := read(filepath.Join(dir, "stdout"), stdoutOffset, limit)
	if err != nil {
		return Output{}, err
	}
	stderr, se, err := read(filepath.Join(dir, "stderr"), stderrOffset, limit)
	return Output{stdout, stderr, so, se}, err
}

func read(path string, offset, limit int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", offset, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", offset, err
	}
	if offset > st.Size() {
		return "", offset, nil
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", offset, err
	}
	content, err := io.ReadAll(io.LimitReader(f, limit))
	return string(content), offset + int64(len(content)), err
}

func (m *Manager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancel()
}

func (m *Manager) Close() {
	m.Shutdown()
	m.running.Wait()
}
