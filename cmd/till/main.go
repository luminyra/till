// Command till takes the payments of apps through Stripe, Alipay, WeChat Pay
// and the App Store, and keeps their customers' credit in a double-entry ledger.
//
//	till -config till.toml        serve
//	till check -config till.toml  validate the configuration, ask the
//	                              providers whether they take the keys in the
//	                              database, compare the plans with Stripe's
//	                              prices, and exit
//	till import OLD.toml [-yes] -config till.toml
//	                              move the providers and the apps of an old
//	                              configuration file into the database, once
//	till test-data delete [-yes] -config till.toml
//	                              delete the payments, subscriptions and credit
//	                              of a till that took no real money
//	till customer close APP [ID...] [-yes] -config till.toml
//	                              list the customers whom ward deleted without
//	                              till hearing of it, and with -yes stop
//	                              charging them, for good
//	till customer settle APP ID... [-yes] -config till.toml
//	                              settle deleted customers who wait for a
//	                              person in GET /closures
//	till keygen                   print a new key for [secrets]
//	till version                  print the version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/luminyra/seal/safe"
	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/till"
	"github.com/luminyra/ward/sdk/go/leavers"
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
	case "import":
		return till.Import(ctx, args[1:], till.Options{Lookup: lookup}, stdout)
	case "test-data":
		return testData(ctx, args[1:], stdout, lookup)
	case "keygen":
		_, err := fmt.Fprintln(stdout, safe.GenerateKey())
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
	if err := till.Check(ctx, cfg, stdout); err != nil {
		return srv.UsageError(err)
	}
	_, err = fmt.Fprintln(stdout, "configuration ok")
	return err
}

// testData takes "delete", -yes and the flags after them.
func testData(ctx context.Context, args []string, stdout io.Writer, lookup func(string) (string, bool)) error {
	if len(args) == 0 || args[0] != "delete" {
		return srv.UsageError(errors.New("usage: till test-data delete [-yes] [flags]"))
	}
	yes, flags := false, []string{}
	for _, a := range args[1:] {
		if a == "-yes" || a == "--yes" {
			yes = true
		} else {
			flags = append(flags, a)
		}
	}
	cfg, err := till.Load(flags, lookup, stdout)
	if err != nil {
		return err
	}
	return till.DeleteTestData(ctx, cfg, yes, stdout)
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
