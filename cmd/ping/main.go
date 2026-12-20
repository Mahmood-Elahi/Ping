// Command ping runs offline validation, job search and dashboard synchronization.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/Mahmood-Elahi/Ping/internal/ping"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := ping.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
