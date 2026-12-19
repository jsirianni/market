// Command market screens and explains US stocks using private local snapshots.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/jsirianni/market/internal/cli"
)

var exit = os.Exit

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	exit(code)
}
