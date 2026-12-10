package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/core"
	"feikong-ssh/internal/credential"
	"feikong-ssh/internal/hostkey"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func (c *client) hostsCommand() *cobra.Command {
	hosts := &cobra.Command{Use: "hosts", Short: "List and manage SSH hosts", Args: cobra.NoArgs, RunE: c.hosts}
	list := &cobra.Command{Use: "list", Short: "List configured SSH hosts", Args: cobra.NoArgs, RunE: c.hosts}
	for _, cmd := range []*cobra.Command{hosts, list} {
		cmd.Flags().Bool("json", false, "output JSON")
	}
	show := &cobra.Command{Use: "show <alias>", Short: "Show the effective host settings", Args: cobra.ExactArgs(1), RunE: c.showHost}
	show.Flags().Bool("json", false, "output JSON")
	check := &cobra.Command{Use: "check <alias>", Short: "Check SSH authentication without prompts or a shell", Args: cobra.ExactArgs(1), RunE: c.checkHost}
	check.Flags().Bool("json", false, "output JSON")
	remove := &cobra.Command{Use: "remove <alias>", Short: "Remove the fkssh host entry or override", Args: cobra.ExactArgs(1), RunE: c.hostChange("remove_host", func(cmd *cobra.Command, args []string) error {
		if err := c.app.Config.DeleteHost(args[0]); err != nil {
			return err
		}
		if _, err := c.app.Config.Host(args[0]); err == nil {
			fmt.Fprintln(cmd.OutOrStdout(), "OpenSSH entry restored:", args[0])
		}
		return nil
	})}
	hosts.AddCommand(list, show, check, remove, c.addHostCommand(), c.editHostCommand(), c.passwordCommand(), c.importCommand())
	return hosts
}

const reloadHint = "Restart any running fkssh MCP server to use the updated settings."

func (c *client) hostChange(action string, change func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		start := time.Now()
		err := change(cmd, args)
		if err == nil {
			fmt.Fprintln(cmd.ErrOrStderr(), reloadHint)
		}
		return c.app.Record("cli", action, core.Details{Host: args[0]}, start, err, false)
	}
}

type hostOptions struct {
	key, pin string
	jumps    []string
}

func (o *hostOptions) flags(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&o.key, "identity-file", "i", "", "SSH private key path")
	cmd.Flags().StringSliceVar(&o.jumps, "jump", nil, "ordered jump hosts, separated by commas (empty to clear)")
	cmd.Flags().StringVar(&o.pin, "fingerprint", "", "verified SHA256 host key fingerprint")
}

func (o *hostOptions) apply(cmd *cobra.Command, h *config.HostImport) {
	if cmd.Flags().Changed("identity-file") {
		h.IdentityOverride = &o.key
	}
	if cmd.Flags().Changed("jump") {
		h.JumpOverride = append([]string{}, o.jumps...)
	}
	if cmd.Flags().Changed("fingerprint") {
		h.HostKeyFingerprint = o.pin
	}
}

func (c *client) addHostCommand() *cobra.Command {
	var options hostOptions
	var ask, stdin bool
	cmd := &cobra.Command{Use: "add <alias> <user@host[:port]>", Short: "Save a host offline", Args: cobra.ExactArgs(2), RunE: c.hostChange("add_host", func(cmd *cobra.Command, args []string) error {
		if args[1] == "" {
			return fmt.Errorf("expected a non-empty SSH destination")
		}
		entry, err := c.app.Config.PrepareImport(args[0], args[1], options.pin)
		if err != nil {
			return err
		}
		options.apply(cmd, &entry)
		var password []byte
		if ask || stdin {
			password, err = hostPassword(cmd, args[0], stdin)
			if err != nil {
				return err
			}
			defer clear(password)
		}
		err = credential.ImportHosts(c.app.Config, []config.HostImport{entry}, [][]byte{password})
		if err == nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Saved host %q.\n", entry.Alias)
		}
		return err
	})}
	options.flags(cmd)
	cmd.Flags().BoolVar(&ask, "ask-password", false, "prompt for a password without echo")
	cmd.Flags().BoolVar(&stdin, "password-stdin", false, "read the password from stdin")
	cmd.MarkFlagsMutuallyExclusive("ask-password", "password-stdin")
	return cmd
}

func (c *client) editHostCommand() *cobra.Command {
	var options hostOptions
	cmd := &cobra.Command{Use: "edit <alias> [user@host[:port]]", Short: "Update selected host settings", Args: cobra.RangeArgs(1, 2), RunE: c.hostChange("edit_host", func(cmd *cobra.Command, args []string) error {
		entry, err := c.app.Config.PrepareImport(args[0], "", "")
		if err != nil {
			return err
		}
		if len(args) == 2 {
			if err := entry.SetDestination(args[1]); err != nil {
				return err
			}
		} else if !cmd.Flags().Changed("identity-file") && !cmd.Flags().Changed("jump") && !cmd.Flags().Changed("fingerprint") {
			return fmt.Errorf("supply a destination or a setting to edit")
		}
		options.apply(cmd, &entry)
		return c.app.Config.ImportHosts([]config.HostImport{entry})
	})}
	options.flags(cmd)
	return cmd
}

func hostPassword(cmd *cobra.Command, alias string, stdin bool) ([]byte, error) {
	var p []byte
	if stdin {
		if f, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			return nil, fmt.Errorf("pipe a password to --password-stdin or use the hidden prompt")
		}
		data, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			clear(data)
			return nil, err
		}
		p = bytes.TrimSuffix(data, []byte("\n"))
		if len(p) < len(data) {
			p = bytes.TrimSuffix(p, []byte("\r"))
		}
		if bytes.ContainsAny(p, "\r\n") {
			clear(data)
			return nil, fmt.Errorf("expected one password on stdin")
		}
	} else {
		var err error
		p, err = promptHostPassword(cmd, alias, "")
		if err != nil {
			return nil, err
		}
	}
	if len(p) == 0 {
		return nil, fmt.Errorf("empty password")
	}
	return p, nil
}

func promptHostPassword(cmd *cobra.Command, alias, hint string) ([]byte, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, fmt.Errorf("password entry requires a terminal; use hosts password set --password-stdin for scripts")
	}
	v, err := readTerminal(cmd.Context(), "SSH password for "+alias+hint+": ", true)
	if err != nil {
		return nil, err
	}
	return []byte(v), nil
}

func (c *client) passwordCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "password", Short: "Manage saved SSH passwords"}
	var stdin bool
	set := &cobra.Command{Use: "set <alias>", Short: "Save a password offline", Args: cobra.ExactArgs(1), RunE: c.hostChange("set_password", func(cmd *cobra.Command, args []string) error {
		entry, err := c.app.Config.PrepareImport(args[0], "", "")
		if err != nil {
			return err
		}
		p, err := hostPassword(cmd, args[0], stdin)
		if err != nil {
			return err
		}
		defer clear(p)
		if entry.PasswordRef != "" {
			return credential.ForHost(entry.Host, entry.HostKeyFingerprint).ReplaceImported(c.app.Config.Dir, p)
		}
		return credential.ImportHosts(c.app.Config, []config.HostImport{entry}, [][]byte{p})
	})}
	set.Flags().BoolVar(&stdin, "password-stdin", false, "read the password from stdin")
	var pin string
	remove := &cobra.Command{Use: "remove <alias>", Short: "Forget the active saved SSH password", Args: cobra.ExactArgs(1), RunE: c.hostChange("remove_password", func(cmd *cobra.Command, args []string) error {
		cfg := c.app.Config
		h, err := cfg.Host(args[0])
		if err != nil {
			return err
		}
		if pin != "" && !config.ValidFingerprint(pin) {
			return fmt.Errorf("expected a SHA256 host key fingerprint")
		}
		if h.PasswordRef != "" {
			return credential.ForHost(h, "").Remove(cfg.Dir)
		}
		pins := []string{pin}
		if pin == "" {
			pins, err = hostkey.KnownFingerprints(cfg, h)
			if err != nil {
				return err
			}
			if h.HostKeyFingerprint != "" {
				pins = append(pins, h.HostKeyFingerprint)
			}
			if len(pins) == 0 {
				return fmt.Errorf("legacy password lookup needs the previously verified --fingerprint")
			}
		}
		for _, fp := range pins {
			if err := credential.ForHost(h, fp).Remove(cfg.Dir); err != nil {
				return err
			}
		}
		return nil
	})}
	remove.Flags().StringVar(&pin, "fingerprint", "", "previously verified fingerprint of a login-saved password")
	cmd.AddCommand(set, remove)
	return cmd
}

func (c *client) showHost(cmd *cobra.Command, args []string) error {
	start := time.Now()
	cfg := c.app.Config
	h, err := cfg.Host(args[0])
	if err == nil {
		source := cfg.HostSource(h.Alias)
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			err = printJSON(cmd.OutOrStdout(), struct {
				config.Host
				Source       string   `json:"source"`
				IdentityFile string   `json:"identity_file"`
				Fingerprint  string   `json:"host_key_fingerprint"`
				Prefixes     []string `json:"remote_path_prefixes"`
			}{h, source, h.IdentityFile, h.HostKeyFingerprint, h.RemotePathPrefixes})
		} else {
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s (%s)\nDestination: %s@%s\nIdentity file: %s\nJump: %s\nHost key fingerprint: %s\nReadonly: %t\nRemote path prefixes: %s\n", h.Alias, source, h.User, h.Address(), h.IdentityFile, strings.Join(h.Jump, ", "), h.HostKeyFingerprint, h.Readonly, strings.Join(h.RemotePathPrefixes, ", "))
		}
	}
	return c.app.Record("cli", "show_host", core.Details{Host: args[0]}, start, err, false)
}

func (c *client) checkHost(cmd *cobra.Command, args []string) error {
	start := time.Now()
	l, err := c.app.Pool.Acquire(cmd.Context(), args[0], pool.Prompts{})
	result := map[string]any{"host": args[0], "connected": err == nil, "duration_ms": time.Since(start).Milliseconds()}
	if err != nil {
		result["error_code"] = policy.Code(err)
		result["error"] = err.Error()
	} else {
		defer l.Release()
		result["fingerprint"] = l.Fingerprint
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		err = errors.Join(err, printJSON(cmd.OutOrStdout(), result))
	} else if err == nil {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Connected to %s (%s)\n", args[0], l.Fingerprint)
	}
	return c.app.Record("cli", "check_host", core.Details{Host: args[0]}, start, err, false)
}

func (c *client) importCommand() *cobra.Command {
	var preview, ask bool
	cmd := &cobra.Command{Use: "import <file|->", Short: "Import a host inventory offline", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		r := cmd.InOrStdin()
		if args[0] != "-" {
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()
			r = f
		} else if ask && !preview {
			return fmt.Errorf("use an inventory file with --ask-password")
		}
		entries, err := c.app.Config.ParseInventory(r)
		if err != nil {
			return err
		}
		if preview {
			for _, h := range entries {
				op := "add"
				if h.Existing {
					op = "existing"
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s@%s\n", op, h.Alias, h.User, h.Address()); err != nil {
					return err
				}
			}
			return nil
		}
		start := time.Now()
		passwords := make([][]byte, len(entries))
		if ask {
			defer func() {
				for _, p := range passwords {
					clear(p)
				}
			}()
			for i, h := range entries {
				passwords[i], err = promptHostPassword(cmd, h.Alias, " (Enter to keep existing authentication)")
				if err != nil {
					return err
				}
			}
		}
		err = credential.ImportHosts(c.app.Config, entries, passwords)
		if err == nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Imported %d entries.\n", len(entries))
			fmt.Fprintln(cmd.ErrOrStderr(), reloadHint)
		}
		return c.app.Record("cli", "import_hosts", core.Details{}, start, err, false)
	}}
	cmd.Flags().BoolVar(&preview, "dry-run", false, "validate and preview without writing")
	cmd.Flags().BoolVar(&ask, "ask-password", false, "prompt for each password without echo")
	return cmd
}
