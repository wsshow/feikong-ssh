package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"feikong-ssh/internal/credential"
	"feikong-ssh/internal/forward"
	"feikong-ssh/internal/job"
	"feikong-ssh/internal/mcpserver"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
	"feikong-ssh/internal/sftpclient"
	"feikong-ssh/internal/shell"
	"feikong-ssh/internal/tui"
	"github.com/muesli/cancelreader"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type status int

func (s status) Error() string { return fmt.Sprintf("remote exit %d", s) }

type client struct {
	configPath string
	verbose    bool
	version    string
	app        *core.App
}

func Main(ctx context.Context, version string) int {
	c := &client{version: version}
	cmd := c.root()
	err := cmd.ExecuteContext(ctx)
	if c.app != nil {
		c.app.Close()
	}
	var code status
	switch {
	case err == nil:
		return 0
	case errors.As(err, &code):
		if code < 0 {
			return 1
		}
		return int(code)
	case errors.Is(err, context.Canceled):
		return 130
	default:
		fmt.Fprintf(os.Stderr, "%s: %v\n", policy.Code(err), err)
		return 1
	}
}

func (c *client) load(cmd *cobra.Command) error {
	load := config.Load
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		load = config.LoadPreview
	}
	cfg, err := load(c.configPath)
	if err != nil {
		return err
	}
	c.app = core.New(cfg, cmd.ErrOrStderr())
	if c.verbose && cmd.Name() != "mcp" {
		fmt.Fprintln(cmd.ErrOrStderr(), "configuration:", cfg.File)
	}
	return nil
}

func (c *client) root() *cobra.Command {
	root := &cobra.Command{
		Use: "fkssh [host]", Short: "SSH client and MCP server",
		Args: cobra.MaximumNArgs(1), SilenceUsage: true, SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Name() == "version" || cmd == cmd.Root() && len(args) == 0 {
				return nil
			}
			if cmd.Name() == "tui" && !shell.Terminal(os.Stdin, os.Stdout) {
				return policy.Fail("not_supported", "fkssh tui requires a terminal; use fkssh hosts or fkssh job list")
			}
			return c.load(cmd)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return c.login(cmd.Context(), args[0], "cli", terminalPrompts())
		},
	}
	root.PersistentFlags().StringVar(&c.configPath, "config", "", "TOML configuration file")
	root.PersistentFlags().BoolVarP(&c.verbose, "verbose", "v", false, "print diagnostics to stderr")
	root.AddCommand(
		&cobra.Command{Use: "version", Short: "Print the fkssh version", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), c.version)
			return err
		}},
		&cobra.Command{Use: "ssh <alias|user@host[:port]>", Short: "Open an interactive SSH session", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			return c.login(cmd.Context(), args[0], "cli", terminalPrompts())
		}},
		&cobra.Command{Use: "exec <host> -- <command> [args...]", Short: "Execute a remote command", Args: commandArgs, RunE: c.exec},
		c.hostsCommand(),
		&cobra.Command{Use: "ls <host>:<path>", Short: "List a remote directory", Args: cobra.ExactArgs(1), RunE: c.ls},
		c.cpCommand(), c.forwardCommand(), c.jobCommand(), c.mcpCommand(),
		&cobra.Command{Use: "tui", Short: "Browse hosts, jobs, and forwards in a terminal", Args: cobra.NoArgs, RunE: c.runTUI},
	)
	return root
}

func commandArgs(cmd *cobra.Command, args []string) error {
	if len(args) < 2 || cmd.ArgsLenAtDash() != 1 {
		return fmt.Errorf("expected <host> -- <command> [args...]")
	}
	return nil
}

func (c *client) login(ctx context.Context, host, entry string, p pool.Prompts) error {
	start := time.Now()
	if err := c.app.Config.PrepareLogin(host); err != nil {
		return c.app.Record(entry, "ssh", core.Details{Host: host}, start, err, false)
	}
	var passwords []acceptedPassword
	defer func() {
		for _, item := range passwords {
			clear(item.password)
		}
	}()
	p.PasswordAccepted = func(account credential.Account, password []byte) {
		passwords = append(passwords, acceptedPassword{account, bytes.Clone(password)})
	}
	onConnected := func(ctx context.Context, h config.Host) {
		if entry == "cli" && strings.Contains(host, "@") {
			c.offerSaveHost(ctx, h)
		}
		for _, item := range passwords {
			c.offerSavePassword(ctx, item)
			clear(item.password)
		}
	}
	code, err := shell.Interactive(ctx, c.app.Pool, p, host, os.Stdin, os.Stdout, os.Stderr, onConnected)
	err = c.app.Record(entry, "ssh", core.Details{Host: host}, start, err, code != 0)
	if err == nil && code != 0 {
		return status(code)
	}
	return err
}

type acceptedPassword struct {
	account  credential.Account
	password []byte
}

func (c *client) offerSavePassword(ctx context.Context, item acceptedPassword) {
	answer, err := readTerminal(ctx, item.account.SavePrompt()+" ", false)
	answer = strings.ToLower(strings.TrimSpace(answer))
	if err != nil || (answer != "y" && answer != "yes") {
		return
	}
	if err := item.account.Save(c.app.Config.Dir, item.password); err != nil {
		fmt.Fprintln(os.Stderr, "Could not save SSH password:", err)
	}
}

func (c *client) offerSaveHost(ctx context.Context, host config.Host) {
	if c.app.Config.HasSavedDestination(host) {
		return
	}
	for {
		alias, err := readTerminal(ctx, "Save this host? Enter an alias, or press Enter to skip: ", false)
		if err != nil {
			return
		}
		alias = strings.TrimSpace(alias)
		if alias == "" {
			return
		}
		start := time.Now()
		err = c.app.Config.SaveConnectedHost(alias, host)
		c.app.Record("cli", "save_host", core.Details{Host: alias}, start, err, false)
		if err == nil {
			fmt.Fprintf(os.Stderr, "Saved %s. Select it in fkssh tui.\n", alias)
			return
		}
		fmt.Fprintln(os.Stderr, "Could not save host:", err)
		if code := policy.Code(err); code != "invalid_alias" && code != "alias_exists" {
			return
		}
	}
}

func (c *client) exec(cmd *cobra.Command, args []string) error {
	start := time.Now()
	host, command := args[0], policy.CommandFromArgs(args[1:])
	res, err := c.app.Exec.Run(cmd.Context(), terminalPrompts(), host, command, "", 0, cmd.OutOrStdout(), cmd.ErrOrStderr())
	err = c.app.Record("cli", "exec", core.Details{Host: host, Command: command}, start, err, res.ExitCode != 0)
	if res.StdoutTruncated || res.StderrTruncated {
		fmt.Fprintln(cmd.ErrOrStderr(), "output truncated at the configured byte limit")
	}
	if err == nil && res.ExitCode != 0 {
		return status(res.ExitCode)
	}
	return err
}

func (c *client) hosts(cmd *cobra.Command, _ []string) error {
	start := time.Now()
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		err := printJSON(cmd.OutOrStdout(), c.app.Config.Hosts())
		return c.app.Record("cli", "list_hosts", core.Details{}, start, err, false)
	}
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ALIAS\tHOSTNAME\tUSER\tPORT\tJUMP")
	for _, host := range c.app.Config.Hosts() {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", host.Alias, host.Hostname, host.User, host.Port, strings.Join(host.Jump, ","))
	}
	return c.app.Record("cli", "list_hosts", core.Details{}, start, tw.Flush(), false)
}

func (c *client) cpCommand() *cobra.Command {
	var recursive bool
	cmd := &cobra.Command{Use: "cp <src> <dst>", Short: "Copy files between this machine and an SSH host", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			start := time.Now()
			fromHost, from, fromRemote := sftpclient.SplitEndpoint(args[0])
			toHost, to, toRemote := sftpclient.SplitEndpoint(args[1])
			d := core.Details{}
			var err error
			switch {
			case fromRemote && !toRemote:
				d.Host, d.Path = fromHost, from
				err = c.app.Files.Download(cmd.Context(), terminalPrompts(), fromHost, from, to, recursive, false)
			case toRemote && !fromRemote:
				d.Host, d.Path = toHost, to
				err = c.app.Files.Upload(cmd.Context(), terminalPrompts(), toHost, from, to, recursive, false)
			default:
				err = policy.Fail("not_supported", "cp requires one local path and one <host>:<path>")
			}
			return c.app.Record("cli", "cp", d, start, err, false)
		}}
	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "copy directories recursively")
	return cmd
}

func (c *client) ls(cmd *cobra.Command, args []string) error {
	start := time.Now()
	host, path, remote := sftpclient.SplitEndpoint(args[0])
	var err error
	if !remote {
		err = policy.Fail("not_supported", "ls requires <host>:<path>")
	} else {
		var list []sftpclient.FileInfo
		list, err = c.app.Files.List(cmd.Context(), terminalPrompts(), host, path)
		if err == nil {
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			for _, item := range list {
				fmt.Fprintf(tw, "%s\t%d\t%q\n", item.Mode, item.Size, item.Name)
			}
			err = tw.Flush()
		}
	}
	return c.app.Record("cli", "list_dir", core.Details{Host: host, Path: path}, start, err, false)
}

func (c *client) forwardCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "forward", Short: "Manage SSH port forwards"}
	for _, mode := range []string{forward.Local, forward.Remote, forward.Dynamic} {
		nargs, use := 3, mode+" <host> <listen> <target>"
		if mode == forward.Dynamic {
			nargs, use = 2, mode+" <host> <listen>"
		}
		cmd.AddCommand(&cobra.Command{Use: use, Short: "Start a " + mode + " forward in the foreground", Args: cobra.ExactArgs(nargs), RunE: func(cmd *cobra.Command, args []string) error {
			start := time.Now()
			target := ""
			if mode != forward.Dynamic {
				target = args[2]
			}
			f, err := c.app.Forwards.Start(cmd.Context(), terminalPrompts(), args[0], mode, args[1], target)
			d := core.Details{Host: args[0], Path: args[1]}
			err = c.app.Record("cli", "forward_"+mode, d, start, err, false)
			if err != nil {
				return err
			}
			if err := printJSON(cmd.OutOrStdout(), f); err != nil {
				return err
			}
			select {
			case <-cmd.Context().Done():
				start := time.Now()
				err := c.app.Forwards.Stop(f.ID)
				return c.app.Record("cli", "forward_close", d, start, err, false)
			case <-c.app.Forwards.Done(f.ID):
				return nil
			}
		}})
	}
	cmd.AddCommand(&cobra.Command{Use: "list", Short: "List forwards in this process", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		start := time.Now()
		err := printJSON(cmd.OutOrStdout(), c.app.Forwards.List())
		return c.app.Record("cli", "forward_list", core.Details{}, start, err, false)
	}})
	return cmd
}

func (c *client) jobCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "job", Short: "Manage remote background jobs"}
	var stdoutOffset, stderrOffset int64
	var interactive bool
	output := &cobra.Command{Use: "output <job-id>", Short: "Read saved output beginning at the supplied offsets", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		start := time.Now()
		res, err := c.app.Jobs.Output(args[0], stdoutOffset, stderrOffset, 0)
		if err == nil {
			_, outErr := io.WriteString(cmd.OutOrStdout(), res.Stdout)
			_, errErr := io.WriteString(cmd.ErrOrStderr(), res.Stderr)
			err = errors.Join(outErr, errErr)
		}
		return c.jobRecord("job_output", args[0], start, err)
	}}
	output.Flags().Int64Var(&stdoutOffset, "stdout-offset", 0, "byte offset in stdout")
	output.Flags().Int64Var(&stderrOffset, "stderr-offset", 0, "byte offset in stderr")
	supervise := &cobra.Command{Use: "supervise <job-id>", Hidden: true, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			prompts, ready := job.SupervisionPipes(os.Stdin, os.Stdout, interactive)
			return c.app.Jobs.Supervise(cmd.Context(), args[0], prompts, ready)
		}}
	supervise.Flags().BoolVar(&interactive, "prompt", false, "relay terminal authentication over startup pipes")
	cmd.AddCommand(
		&cobra.Command{Use: "start <host> -- <command> [args...]", Short: "Start a detached remote job", Args: commandArgs, RunE: c.jobStart},
		&cobra.Command{Use: "list", Short: "List background jobs", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			start := time.Now()
			jobs, err := c.app.Jobs.List()
			if err == nil {
				err = printJSON(cmd.OutOrStdout(), jobs)
			}
			return c.app.Record("cli", "job_list", core.Details{}, start, err, false)
		}},
		&cobra.Command{Use: "status <job-id>", Short: "Show a job's state", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			start := time.Now()
			meta, err := c.app.Jobs.Status(args[0])
			if err == nil {
				err = printJSON(cmd.OutOrStdout(), meta)
			}
			return c.jobRecord("job_status", args[0], start, err)
		}},
		&cobra.Command{Use: "cancel <job-id>", Short: "Request cancellation of a job", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			start := time.Now()
			meta, err := c.app.Jobs.Cancel(args[0])
			if err == nil {
				err = printJSON(cmd.OutOrStdout(), meta)
			}
			return c.jobRecord("job_cancel", args[0], start, err)
		}},
		output, supervise,
	)
	return cmd
}

func (c *client) jobStart(cmd *cobra.Command, args []string) error {
	start := time.Now()
	d := core.Details{Host: args[0], Command: policy.CommandFromArgs(args[1:])}
	meta, err := c.app.Jobs.Create(d.Host, d.Command, "")
	if err == nil {
		ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration(c.app.Config.Defaults.ConnectTimeout)+5*time.Second)
		defer cancel()
		err = job.Spawn(ctx, c.app.Config.File, meta.ID, terminalPrompts())
		if err != nil {
			err = errors.Join(err, c.app.Jobs.FailStart(meta.ID, err))
		}
	}
	if err := c.app.Record("cli", "job_start", d, start, err, false); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), meta.ID)
	return err
}

func (c *client) jobRecord(action, id string, start time.Time, err error) error {
	meta, _ := c.app.Jobs.Status(id)
	return c.app.Record("cli", action, core.Details{Host: meta.Host, Path: id}, start, err, false)
}

func printJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func (c *client) mcpCommand() *cobra.Command {
	const defaultHTTP = "configured-address"
	var address string
	cmd := &cobra.Command{Use: "mcp [--http [address]]", Short: "Serve the SSH tools over MCP", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := mcpserver.New(c.app, c.version, cmd.ErrOrStderr(), c.verbose)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("http") {
				if len(args) != 0 {
					return fmt.Errorf("unexpected MCP argument %q", args[0])
				}
				return mcpserver.RunStdio(cmd.Context(), s, c.app.Config.Defaults.MaxFileBytes)
			}
			if address == defaultHTTP {
				address = c.app.Config.MCP.HTTPAddr
				if len(args) == 1 {
					address = args[0]
				}
			} else if len(args) != 0 {
				return fmt.Errorf("unexpected MCP argument %q", args[0])
			}
			return mcpserver.RunHTTP(cmd.Context(), s, c.app, address, cmd.ErrOrStderr())
		}}
	cmd.Flags().StringVar(&address, "http", "", "serve Streamable HTTP at this address (defaults to mcp.http_addr)")
	cmd.Flags().Lookup("http").NoOptDefVal = defaultHTTP
	return cmd
}

func (c *client) runTUI(cmd *cobra.Command, _ []string) error {
	host, lease, err := tui.Run(cmd.Context(), c.app, os.Stdin, os.Stdout)
	if lease != nil {
		defer lease.Release()
	}
	if err == nil && host != "" {
		return c.login(cmd.Context(), host, "tui", terminalPrompts())
	}
	return err
}

func readTerminal(ctx context.Context, prompt string, secret bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	state, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return "", err
	}
	defer term.Restore(int(os.Stdin.Fd()), state)
	in, err := cancelreader.NewReader(os.Stdin)
	if err != nil {
		return "", err
	}
	defer in.Close()
	stop := context.AfterFunc(ctx, func() { in.Cancel() })
	defer stop()
	t := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{in, os.Stderr}, prompt)
	var value string
	if secret {
		value, err = t.ReadPassword(prompt)
	} else {
		value, err = t.ReadLine()
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return value, err
}

func terminalPrompts() pool.Prompts {
	if !shell.Terminal(os.Stdin, os.Stdout) {
		return pool.Prompts{}
	}
	var mu sync.Mutex
	read := func(ctx context.Context, prompt string, secret bool) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return readTerminal(ctx, prompt, secret)
	}
	return pool.Prompts{
		Confirm: func(ctx context.Context, addr, fp string) (bool, error) {
			answer, err := read(ctx, fmt.Sprintf("Trust host %s with fingerprint %s? [y/N] ", addr, fp), false)
			answer = strings.ToLower(strings.TrimSpace(answer))
			return answer == "y" || answer == "yes", err
		},
		Secret: func(ctx context.Context, question string) ([]byte, error) {
			value, err := read(ctx, question, true)
			return []byte(value), err
		},
	}
}
