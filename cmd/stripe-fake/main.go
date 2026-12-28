// Command stripe-fake is a fake of the parts of Stripe's API that till
// calls, for running till on one machine without a Stripe account, as
// quay's examples/platform does. It is NOT Stripe and never moves money:
// do not point a production till at it, and do not give it a real key.
//
// It keeps everything in memory, and in the file of -state when it is given
// one; without it, it forgets everything when it stops. It serves:
//
//   - Stripe's API under /v1, for till, which calls it with -key;
//   - a payment page at /pay/<client secret> and a Checkout page at
//     /checkout/<session>, where people pay with a test card or decline;
//   - a control API under /fake, for scripts: confirm a PaymentIntent,
//     complete or expire a Checkout Session, renew a subscription, dispute
//     a payment, pay the balance out.
//
// When the state changes, through its pages, its control API or till's
// own calls (cancellations, refunds, subscriptions), it posts the events
// Stripe would to -webhook-url, signed with -webhook-secret.
//
//	stripe-fake -addr :12111 -public-url http://127.0.0.1:12111 \
//	  -webhook-url http://till:8080/stripe/webhook -webhook-secret whsec_... \
//	  -price price_demo_pro=1500:usd:month
//
// Every flag may come from a STRIPE_FAKE_ variable instead, such as
// STRIPE_FAKE_WEBHOOK_SECRET; STRIPE_FAKE_PRICES lists prices separated by
// commas.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr, nil); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "stripe-fake:", err)
		}
		os.Exit(2)
	}
}

// config is the command line.
type config struct {
	addr, publicURL, key      string
	stateFile                 string
	webhookURL, webhookSecret string
	webhookDelay              time.Duration
	prices                    []price
}

// price is a price that the fake has from the start.
type price struct {
	id, currency, interval string
	amount                 int64
	count                  int
}

// parsePrice reads id=amount:currency[:interval[:count]], such as
// price_pro=1500:usd:month; without an interval the price is one-time.
func parsePrice(s string) (price, error) {
	id, rest, ok := strings.Cut(strings.TrimSpace(s), "=")
	parts := strings.Split(rest, ":")
	if !ok || !strings.HasPrefix(id, "price_") || len(parts) < 2 || len(parts) > 4 {
		return price{}, fmt.Errorf("price %q: want price_<id>=amount:currency[:interval[:count]]", s)
	}
	p := price{id: id, currency: strings.ToLower(parts[1]), count: 1}
	var err error
	if p.amount, err = strconv.ParseInt(parts[0], 10, 64); err != nil || p.amount < 1 {
		return price{}, fmt.Errorf("price %q: the amount must be a positive integer of minor units", s)
	}
	if len(p.currency) != 3 {
		return price{}, fmt.Errorf("price %q: the currency must be an ISO 4217 code", s)
	}
	if len(parts) > 2 {
		p.interval = parts[2]
		switch p.interval {
		case "day", "week", "month", "year":
		default:
			return price{}, fmt.Errorf("price %q: the interval must be day, week, month or year", s)
		}
	}
	if len(parts) > 3 {
		if p.count, err = strconv.Atoi(parts[3]); err != nil || p.count < 1 {
			return price{}, fmt.Errorf("price %q: the interval count must be a positive integer", s)
		}
	}
	return p, nil
}

// priceList is a repeatable -price flag.
type priceList struct{ list *[]price }

func (l priceList) String() string { return "" }

func (l priceList) Set(s string) error {
	for part := range strings.SplitSeq(s, ",") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		p, err := parsePrice(part)
		if err != nil {
			return err
		}
		*l.list = append(*l.list, p)
	}
	return nil
}

func parse(args []string, getenv func(string) string, out io.Writer) (config, error) {
	env := func(name, def string) string {
		if v := getenv("STRIPE_FAKE_" + name); v != "" {
			return v
		}
		return def
	}
	var cfg config
	fs := flag.NewFlagSet("stripe-fake", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() {
		fmt.Fprintln(out, "Usage: stripe-fake [flags]\n\nA fake of Stripe's API for local platforms. It is NOT Stripe: never use it in production.")
		fs.PrintDefaults()
	}
	fs.StringVar(&cfg.addr, "addr", env("ADDR", ":12111"), "listen address")
	fs.StringVar(&cfg.publicURL, "public-url", env("PUBLIC_URL", "http://127.0.0.1:12111"), "the fake's URL as browsers reach it, which starts the Checkout URLs")
	fs.StringVar(&cfg.key, "key", env("KEY", stripetest.SecretKey), "the secret key the fake takes, sk_test_")
	fs.StringVar(&cfg.stateFile, "state", env("STATE", ""), "a file where the fake keeps its state, so that it knows its payments after a restart; empty keeps them in memory")
	fs.StringVar(&cfg.webhookURL, "webhook-url", env("WEBHOOK_URL", ""), "where to post events, such as http://till:8080/stripe/webhook; empty posts none")
	fs.StringVar(&cfg.webhookSecret, "webhook-secret", env("WEBHOOK_SECRET", ""), "the signing secret of the events, whsec_")
	delay, err := time.ParseDuration(env("WEBHOOK_DELAY", "500ms"))
	if err != nil {
		return cfg, fmt.Errorf("STRIPE_FAKE_WEBHOOK_DELAY: %w", err)
	}
	fs.DurationVar(&cfg.webhookDelay, "webhook-delay", delay, "how long after a change its events are posted, as Stripe takes a moment")
	if err := (priceList{&cfg.prices}).Set(env("PRICES", "")); err != nil {
		return cfg, fmt.Errorf("STRIPE_FAKE_PRICES: %w", err)
	}
	fs.Var(priceList{&cfg.prices}, "price", "a price, id=amount:currency[:interval[:count]], such as price_pro=1500:usd:month; repeatable")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("unexpected arguments %q", fs.Args())
	}
	return cfg, cfg.validate()
}

func (c config) validate() error {
	switch {
	case !strings.HasPrefix(c.key, "sk_test_"):
		return errors.New("-key must be a test key, sk_test_: the fake is not Stripe and takes no live or real key")
	case c.key != stripetest.SecretKey && looksReal(c.key):
		return errors.New("-key looks like a real Stripe test key; give the fake a made-up one, such as " + stripetest.SecretKey)
	case c.webhookURL != "" && !strings.HasPrefix(c.webhookSecret, "whsec_"):
		return errors.New("-webhook-secret must be a signing secret, whsec_, with -webhook-url")
	case !strings.HasPrefix(c.publicURL, "http://") && !strings.HasPrefix(c.publicURL, "https://"):
		return errors.New("-public-url must be an http or https URL")
	case c.webhookDelay < 0:
		return errors.New("-webhook-delay must not be negative")
	}
	return nil
}

// looksReal reports whether a key has the length of Stripe's own, which
// are over 100 characters, so that nobody hands the fake a real key by
// mistake.
func looksReal(key string) bool { return len(key) >= 90 }

// warning is printed at start.
const warning = `
  ***********************************************************************
  *  stripe-fake is NOT Stripe. It is a fake for local development.     *
  *  It moves no money, and must never stand in for Stripe in           *
  *  production.                                                        *
  ***********************************************************************
`

// run serves until ctx is done. ready, when not nil, receives the address
// it listens on.
func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer, ready chan<- string) error {
	cfg, err := parse(args, getenv, stderr)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	fmt.Fprint(stderr, warning)
	f, err := newFake(cfg, logger)
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: f.handler(), ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.deliver(ctx)
	}()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	logger.Info("stripe-fake listening", slog.String("addr", ln.Addr().String()), slog.String("public_url", cfg.publicURL),
		slog.String("webhook_url", cfg.webhookURL), slog.Int("prices", len(cfg.prices)))
	if ready != nil {
		ready <- ln.Addr().String()
	}
	err = srv.Serve(ln)
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
