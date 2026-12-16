// Command till takes the payments of apps through Stripe and keeps their
// customers' credit in a double-entry ledger.
//
//	till -config till.toml        serve
//	till check -config till.toml  validate the configuration, and the plans'
//	                              prices at Stripe when it answers, and exit
//	till key                      print a new till key for an app's backend
//	till version                  print the version
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/rpc"
	"github.com/luminyra/till/internal/till"
)

func main() {
	srv.Main(func(ctx context.Context) error { return run(ctx, os.Args[1:], os.Stdout, nil) })
}

func run(ctx context.Context, args []string, stdout io.Writer, lookup func(string) (string, bool)) error {
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "check":
		return check(ctx, args[1:], stdout, lookup)
	case "key":
		_, err := fmt.Fprintln(stdout, newKey())
		return err
	case "version":
		_, err := fmt.Fprintln(stdout, version())
		return err
	}
	return till.Run(ctx, args, till.Options{Version: version(), Lookup: lookup})
}

func check(ctx context.Context, args []string, stdout io.Writer, lookup func(string) (string, bool)) error {
	cfg, err := till.Load(args, lookup, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	if err != nil {
		return err
	}
	if err := till.CheckPlans(ctx, cfg, stdout); err != nil {
		return srv.UsageError(err)
	}
	_, err = fmt.Fprintf(stdout, "configuration ok: %d apps\n", len(cfg.Apps))
	return err
}

// newKey returns a till key: the prefix and 32 random characters.
func newKey() string { return rpc.KeyPrefix + rand.Text() }

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "devel"
}
