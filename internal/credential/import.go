package credential

import (
	"errors"
	"fmt"

	"feikong-ssh/internal/config"
)

// ImportHosts publishes password references only after all credentials have been staged.
func ImportHosts(c *config.Config, hosts []config.HostImport, passwords [][]byte) (err error) {
	if passwords != nil && len(passwords) != len(hosts) {
		return fmt.Errorf("expected one password entry per host")
	}
	var discard []func() error
	defer func() {
		if err != nil {
			for _, remove := range discard {
				err = errors.Join(err, remove())
			}
		}
	}()
	entries := append([]config.HostImport(nil), hosts...)
	for i := range entries {
		if passwords == nil || len(passwords[i]) == 0 {
			continue
		}
		remove, err := Stage(c.Dir, &entries[i].Host, passwords[i])
		if err != nil {
			return fmt.Errorf("save credential for %s: %w", entries[i].Alias, err)
		}
		discard = append(discard, remove)
	}
	return c.ImportHosts(entries)
}
