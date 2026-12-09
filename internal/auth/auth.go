package auth

import (
	"context"
	"errors"
	"net"
	"os"
	"time"

	"feikong-ssh/internal/config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type Secret func(ctx context.Context, prompt string) ([]byte, error)

func Methods(ctx context.Context, host config.Host, prompt Secret) ([]ssh.AuthMethod, func()) {
	var sock net.Conn
	var diagnostic error
	methods := []ssh.AuthMethod{ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		var signers []ssh.Signer
		var agentSigners []ssh.Signer
		agentCtx, cancel := context.WithTimeout(ctx, time.Second)
		sock, diagnostic = dialAgent(agentCtx)
		cancel()
		if diagnostic == nil {
			deadline := time.Now().Add(3 * time.Second)
			if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
				deadline = d
			}
			_ = sock.SetDeadline(deadline)
			agentSigners, diagnostic = agent.NewClient(sock).Signers()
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
	})}
	if prompt != nil {
		methods = append(methods, ssh.PasswordCallback(func() (string, error) {
			secret, err := prompt(ctx, host.User+"@"+host.Hostname+" password: ")
			defer clear(secret)
			return string(secret), err
		}))
	}
	return methods, func() {
		if sock != nil {
			_ = sock.Close()
		}
	}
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
