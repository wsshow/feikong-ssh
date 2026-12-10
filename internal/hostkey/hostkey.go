package hostkey

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"os"
	"path/filepath"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/policy"
	"github.com/gofrs/flock"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type Confirm func(ctx context.Context, address, fingerprint string) (bool, error)

func Callback(ctx context.Context, c *config.Config, pin string, confirm Confirm, verified func(string)) ssh.HostKeyCallback {
	ownFile := filepath.Join(c.Dir, "known_hosts")
	files := []string{ownFile, filepath.Join(c.Home, ".ssh", "known_hosts")}
	return func(address string, remote net.Addr, key ssh.PublicKey) error {
		fingerprint := ssh.FingerprintSHA256(key)
		if pin != "" && fingerprint != pin {
			return policy.Fail("host_key_mismatch", "host key does not match the configured fingerprint for %s", address)
		}
		check := func() error { return verify(files, address, remote, key) }
		err := check()
		if policy.Code(err) == "host_key_unknown" && pin != "" {
			err = nil
		} else if policy.Code(err) == "host_key_unknown" && confirm != nil {
			ok, promptErr := confirm(ctx, address, fingerprint)
			if promptErr != nil {
				return promptErr
			}
			if ok {
				err = trust(c.Dir, ownFile, address, key, check)
			}
		}
		if err == nil {
			verified(fingerprint)
		}
		return err
	}
}

func verify(files []string, address string, remote net.Addr, key ssh.PublicKey) error {
	mismatch := false
	var loadErr error
	for _, file := range files {
		check, err := knownhosts.New(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			loadErr = errors.Join(loadErr, err)
			continue
		}
		err = check(address, remote, key)
		if err == nil {
			return nil
		}
		var ke *knownhosts.KeyError
		var revoked *knownhosts.RevokedError
		switch {
		case errors.As(err, &revoked):
			mismatch = true
		case errors.As(err, &ke):
			mismatch = mismatch || len(ke.Want) != 0
		default:
			return err
		}
	}
	if mismatch {
		return policy.Fail("host_key_mismatch", "host key mismatch for %s", address)
	}
	if loadErr != nil {
		return loadErr
	}
	return policy.Fail("host_key_unknown", "unknown host key for %s (%s)", address, ssh.FingerprintSHA256(key))
}

func trust(dir, filename, address string, key ssh.PublicKey, check func() error) error {
	if err := config.PrivateDir(dir); err != nil {
		return err
	}
	lock := flock.New(filename+".lock", flock.SetPermissions(0600))
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Close()
	if err := check(); policy.Code(err) != "host_key_unknown" {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if st, err := root.Lstat("known_hosts"); err == nil && !st.Mode().IsRegular() {
		return policy.Fail("path_denied", "known_hosts must be a regular file")
	}
	f, err := root.OpenFile("known_hosts", os.O_RDWR|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	line := knownhosts.Line([]string{address}, key) + "\n"
	if st.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			line = "\n" + line
		}
	}
	if _, err := f.WriteString(line); err != nil {
		return err
	}
	return f.Sync()
}

// KnownFingerprints looks up legacy password bindings offline. Ask the same
// known_hosts matcher used by SSH so hashed names and port patterns work too.
func KnownFingerprints(c *config.Config, h config.Host) ([]string, error) {
	probe, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		return nil, err
	}
	var fingerprints []string
	for _, file := range []string{filepath.Join(c.Dir, "known_hosts"), filepath.Join(c.Home, ".ssh", "known_hosts")} {
		check, err := knownhosts.New(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		err = check(h.Address(), &net.TCPAddr{Port: h.Port}, probe)
		var mismatch *knownhosts.KeyError
		if !errors.As(err, &mismatch) {
			if err != nil {
				return nil, err
			}
			fingerprints = append(fingerprints, ssh.FingerprintSHA256(probe))
			continue
		}
		for _, k := range mismatch.Want {
			fingerprints = append(fingerprints, ssh.FingerprintSHA256(k.Key))
		}
	}
	return fingerprints, nil
}
