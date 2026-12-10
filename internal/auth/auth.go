package auth

import (
	"context"
	"errors"
	"net"
	"os"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/policy"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type Secret func(ctx context.Context, prompt string) ([]byte, error)

// Attempt owns the agent connection and any password entered during one handshake.
type Attempt struct {
	Methods         []ssh.AuthMethod
	EnteredPassword []byte
	agentConn       net.Conn
}

func (a *Attempt) Close() {
	clear(a.EnteredPassword)
	if a.agentConn != nil {
		_ = a.agentConn.Close()
	}
}

func NewAttempt(ctx context.Context, host config.Host, prompt Secret, saved func() ([]byte, error)) *Attempt {
	a := &Attempt{}
	publicKeys := ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		// If auth switches methods, a previous password may have been rejected.
		clear(a.EnteredPassword)
		a.EnteredPassword = nil
		var signers []ssh.Signer
		var agentSigners []ssh.Signer
		agentCtx, cancel := context.WithTimeout(ctx, time.Second)
		sock, err := dialAgent(agentCtx)
		a.agentConn = sock
		cancel()
		if err == nil {
			deadline := time.Now().Add(3 * time.Second)
			if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
				deadline = d
			}
			_ = sock.SetDeadline(deadline)
			agentSigners, _ = agent.NewClient(sock).Signers()
		}
		if host.IdentityFile != "" {
			data, err := os.ReadFile(host.IdentityFile)
			if err == nil {
				signer, err := ssh.ParsePrivateKey(data)
				var missing *ssh.PassphraseMissingError
				if errors.As(err, &missing) && prompt != nil && !agentHas(agentSigners, missing.PublicKey) {
					secret, promptErr := prompt(ctx, "Passphrase for "+host.IdentityFile+" (Enter to skip): ")
					if promptErr == nil && len(secret) > 0 {
						signer, err = ssh.ParsePrivateKeyWithPassphrase(data, secret)
					}
					clear(secret)
				}
				if err == nil {
					signers = append(signers, signer)
				}
			}
		}
		return append(signers, agentSigners...), nil
	})
	// Read only after SSH verifies the host key and requests password auth.
	var checkedStore bool
	password := ssh.PasswordCallback(func() (string, error) {
		if !checkedStore {
			checkedStore = true
			secret, err := saved()
			if err == nil {
				defer clear(secret)
				return string(secret), nil
			}
			if prompt == nil && !errors.Is(err, os.ErrNotExist) {
				return "", policy.Wrap("auth_failed", err)
			}
		}
		if prompt == nil {
			return "", policy.Fail("auth_failed", "no saved SSH password; use fkssh hosts password set to save one")
		}
		secret, err := prompt(ctx, host.User+"@"+host.Hostname+" password: ")
		clear(a.EnteredPassword)
		if err != nil {
			clear(secret)
			a.EnteredPassword = nil
			return "", err
		}
		a.EnteredPassword = secret
		return string(secret), nil
	})
	var passwordMethod ssh.AuthMethod = password
	if prompt != nil {
		passwordMethod = ssh.RetryableAuthMethod(password, 2)
	}
	a.Methods = []ssh.AuthMethod{publicKeys, passwordMethod}
	return a
}

func agentHas(signers []ssh.Signer, key ssh.PublicKey) bool {
	if key == nil {
		return false
	}
	fp := ssh.FingerprintSHA256(key)
	for _, signer := range signers {
		if ssh.FingerprintSHA256(signer.PublicKey()) == fp {
			return true
		}
	}
	return false
}
