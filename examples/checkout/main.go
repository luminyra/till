// Command checkout is a small shop to try paying in: it takes orders, credit
// and plans through till. Stripe Checkout is opened at the URL returned by
// till, so the configured Stripe test mode handles the payment flow.
//
//	DEMO_TILL_KEY=till_sk_... checkout -addr 127.0.0.1:8094 \
//	  -url https://shop.example.com/demo -console https://deck.example.com \
//	  -till 127.0.0.1:9090 -issuer https://auth.example.com -client-id pay-console
//
// Its client ID may be the console's: register -url and /callback among the
// app's redirect URIs in ward.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	ward "github.com/luminyra/ward/sdk/go"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr, nil); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "checkout:", err)
		}
		os.Exit(2)
	}
}

// config is the command line.
type config struct {
	addr string
	// url is the shop's own URL as browsers reach it, with its path, and
	// console the web console's.
	url, console string
	// till is till's gRPC address, and key the app's.
	till, key string
	// issuer is ward's public URL, ward where the shop reaches it, clientID
	// the shop's app there and role what its people need in it.
	issuer, ward, clientID, role string
}

func parse(args []string, getenv func(string) string, out io.Writer) (config, error) {
	var cfg config
	fs := flag.NewFlagSet("checkout", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&cfg.addr, "addr", "127.0.0.1:8094", "listen address")
	fs.StringVar(&cfg.url, "url", "http://localhost:8094", "the shop's URL as browsers reach it; it serves what is under its path")
	fs.StringVar(&cfg.console, "console", "", "the base URL of Deck, for links to payments")
	fs.StringVar(&cfg.till, "till", "127.0.0.1:9090", "till's gRPC address")
	fs.StringVar(&cfg.issuer, "issuer", "", "ward's public URL")
	fs.StringVar(&cfg.ward, "ward", "", "where the shop reaches ward; -issuer by default")
	fs.StringVar(&cfg.clientID, "client-id", "", "the ID of the app in ward that people sign in to")
	fs.StringVar(&cfg.role, "role", "till.admin", "the role in that app that people need")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("unexpected arguments %q", fs.Args())
	}
	cfg.key = getenv("DEMO_TILL_KEY")
	for _, u := range []*string{&cfg.url, &cfg.console, &cfg.issuer, &cfg.ward} {
		*u = strings.TrimSuffix(*u, "/")
	}
	cfg.ward = cmp.Or(cfg.ward, cfg.issuer)
	return cfg, cfg.validate()
}

func (c config) validate() error {
	for name, u := range map[string]string{"url": c.url, "issuer": c.issuer, "ward": c.ward} {
		if !webURL(u) {
			return fmt.Errorf("-%s must be an http or https URL", name)
		}
	}
	for name, u := range map[string]string{"console": c.console} {
		if u != "" && !webURL(u) {
			return fmt.Errorf("-%s must be an http or https URL", name)
		}
	}
	switch {
	case !strings.HasPrefix(c.key, "till_sk_"):
		return errors.New("DEMO_TILL_KEY must be a key of the app in till, till_sk_")
	case c.clientID == "":
		return errors.New("-client-id is required")
	case c.role == "":
		return errors.New("-role is required: the shop is not for everybody")
	}
	return nil
}

func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.RawQuery == "" && u.Fragment == ""
}

// bearer sends the app's key with every call.
type bearer string

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(b)}, nil
}

// RequireTransportSecurity lets the key go over the machine's own network in
// the clear. Between machines, call till with TLS.
func (bearer) RequireTransportSecurity() bool { return false }

// run serves until ctx is done. ready, when not nil, receives the address
// it listens on.
func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer, ready chan<- string) error {
	cfg, err := parse(args, getenv, stderr)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	verifier, err := ward.NewVerifier(ward.VerifierConfig{Issuer: cfg.issuer, Apps: []string{cfg.clientID}, JWKSURL: cfg.ward + "/.well-known/jwks.json"})
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(cfg.till, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithPerRPCCredentials(bearer(cfg.key)))
	if err != nil {
		return err
	}
	defer conn.Close()
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return err
	}
	s := &shop{config: cfg, log: logger, verifier: verifier, client: &http.Client{Timeout: 15 * time.Second},
		payments: paymentv1.NewPaymentServiceClient(conn), subscriptions: paymentv1.NewSubscriptionServiceClient(conn)}
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	logger.Info("checkout listening", slog.String("addr", ln.Addr().String()), slog.String("url", cfg.url))
	if ready != nil {
		ready <- ln.Addr().String()
	}
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-stopped
	return nil
}
