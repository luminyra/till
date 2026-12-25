// Command till takes the payments of apps through Stripe and keeps their
// customers' credit in a double-entry ledger.
//
//	till -config till.toml        serve
//	till check -config till.toml  validate the configuration, the plans'
//	                              prices at Stripe and the key of the App
//	                              Store when they answer, and exit
//	till customer close APP [ID...] [-yes] -config till.toml
//	                              list the customers whom ward deleted without
//	                              till hearing of it, and with -yes stop
//	                              charging them, for good
//	till customer settle APP ID... [-yes] -config till.toml
//	                              settle deleted customers who wait for a
//	                              person in GET /closures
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

	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/rpc"
	"github.com/luminyra/till/internal/till"
	"github.com/luminyra/ward/sdk/leavers"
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
	case "customer":
		return customers(ctx, args[1:], stdout, lookup)
	case "key":
		_, err := fmt.Fprintln(stdout, newKey())
		return err
	case "version":
		_, err := fmt.Fprintln(stdout, srv.Version())
		return err
	}
	return till.Run(ctx, args, till.Options{Version: srv.Version(), Lookup: lookup})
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
	if err := till.CheckAppStore(ctx, cfg, stdout); err != nil {
		return srv.UsageError(err)
	}
	_, err = fmt.Fprintf(stdout, "configuration ok: %d apps\n", len(cfg.Apps))
	return err
}

// customers takes "close APP [ID...]" or "settle APP ID...", and the flags
// after them.
func customers(ctx context.Context, args []string, stdout io.Writer, lookup func(string) (string, bool)) error {
	usage := srv.UsageError(errors.New("usage: till customer close APP [ID...] [-yes] [flags]\n       till customer settle APP ID... [-yes] [flags]"))
	if len(args) == 0 || args[0] != "close" && args[0] != "settle" {
		return usage
	}
	app, ids, yes, flags, err := leavers.Args(args[1:])
	if err != nil || args[0] == "settle" && len(ids) == 0 {
		return usage
	}
	cfg, err := till.Load(flags, lookup, stdout)
	if err != nil {
		return err
	}
	if args[0] == "settle" {
		return till.SettleCustomers(ctx, cfg, app, ids, yes, stdout)
	}
	return till.CloseCustomers(ctx, cfg, app, ids, yes, stdout)
}

// newKey returns a till key: the prefix and 32 random characters.
func newKey() string { return rpc.KeyPrefix + rand.Text() }
