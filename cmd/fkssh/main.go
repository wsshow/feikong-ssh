package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"feikong-ssh/internal/cli"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Main(ctx, version)
	stop()
	os.Exit(code)
}
