//go:build !windows

package auth

import (
	"context"
	"net"
	"os"
)

func dialAgent(ctx context.Context) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", os.Getenv("SSH_AUTH_SOCK"))
}
