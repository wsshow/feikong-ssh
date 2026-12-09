package core

import (
	"errors"
	"fmt"
	"io"
	"time"

	"feikong-ssh/internal/audit"
	"feikong-ssh/internal/config"
	remoteexec "feikong-ssh/internal/exec"
	"feikong-ssh/internal/forward"
	"feikong-ssh/internal/job"
	"feikong-ssh/internal/pool"
	"feikong-ssh/internal/sftpclient"
	"feikong-ssh/internal/shell"
)

type App struct {
	Config      *config.Config
	Pool        *pool.Pool
	Exec        remoteexec.Runner
	Files       sftpclient.Service
	Jobs        *job.Manager
	Shells      *shell.Manager
	Forwards    *forward.Manager
	Audit       *audit.Logger
	diagnostics io.Writer
}

func New(c *config.Config, diagnostics io.Writer) *App {
	p := pool.New(c)
	exec := remoteexec.Runner{Config: c, Pool: p}
	logger := audit.New(c)
	return &App{
		Config: c, Pool: p, Exec: exec, Audit: logger, diagnostics: diagnostics,
		Files: sftpclient.Service{Config: c, Pool: p}, Jobs: job.New(c, exec, logger),
		Shells: shell.New(c, p), Forwards: forward.New(c, p),
	}
}

func (a *App) Close() {
	a.Jobs.Shutdown()
	a.Pool.Close()
	a.Forwards.Close()
	a.Shells.Close()
	a.Jobs.Close()
}

type Details struct {
	Host    string
	Command string
	Path    string
}

func (a *App) Record(entry, action string, d Details, start time.Time, err error, failed bool) error {
	if logErr := a.Audit.Record(entry, d.Host, action, d.Command, d.Path, start, err, failed); logErr != nil {
		fmt.Fprintln(a.diagnostics, "audit:", logErr)
		return errors.Join(err, logErr)
	}
	return err
}
