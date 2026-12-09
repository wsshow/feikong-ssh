package auth

import (
	"context"
	"net"
	"os"

	"github.com/Microsoft/go-winio"
)

func dialAgent(ctx context.Context) (net.Conn, error) {
	pipe := os.Getenv("SSH_AUTH_SOCK")
	if pipe == "" {
		pipe = "\\\\.\\pipe\\openssh-ssh-agent"
	}
	return winio.DialPipeContext(ctx, pipe)
}
