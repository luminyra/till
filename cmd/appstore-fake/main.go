// Command appstore-fake is a fake of the parts of Apple's App Store that
// till calls, so that till takes In-App Purchases on a development or test
// platform without an app in the App Store. It is NOT the App Store and never
// moves money: do not point a production till at it. A till trusts it only
// when it is given the fake's own root certificate.
//
// It keeps purchases in memory, and in the file of -state when it is given
// one; without it, it forgets them when it stops. It serves:
//
//   - the App Store Server API under /inApps, as till calls it: transactions,
//     subscription statuses, transaction history and notification history;
//   - the OCSP responder of its certificates at /ocsp;
//   - a control API under /fake, for scripts: it buys as StoreKit does and
//     returns the signed transaction that the app would hand to till, renews,
//     fails, expires and changes subscriptions, and refunds as Apple does.
//
// Whenever something changes it posts the notification that Apple would,
// version 2 and signed, to -notify-url.
//
// Its keys and root certificate are in -keys-dir, made on the first start and
// read on the next. The directory also gets till.toml, the section of till's
// configuration that points the App Store at the fake.
//
//	appstore-fake -addr :12113 -public-url http://127.0.0.1:12113 \
//	  -keys-dir ./appstore-fake -notify-url http://127.0.0.1:8080/appstore/notify \
//	  -product points.100=1990:USD -product pro.month=9990:USD:720h
//
// Every flag may come from an APPSTORE_FAKE_ variable instead, such as
// APPSTORE_FAKE_NOTIFY_URL.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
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
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/domain"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr, nil); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "appstore-fake:", err)
		}
		os.Exit(2)
	}
}

// product is a product of the fake's App Store Connect.
type product struct {
	price    int64
	currency string
	// period is of a subscription; zero for a consumable.
	period time.Duration
}

// products are given as id=milliunits:CUR or id=milliunits:CUR:period.
type products map[string]product

func (p products) String() string { return "" }

func (p products) Set(s string) error {
	id, rest, ok := strings.Cut(s, "=")
	parts := strings.Split(rest, ":")
	if !ok || id == "" || len(parts) < 2 || len(parts) > 3 || !domain.ValidCurrency(parts[1]) {
		return errors.New("must be id=milliunits:CUR, or id=milliunits:CUR:period for a subscription")
	}
	price, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || price < 0 {
		return errors.New("the price must be in thousandths of the currency's unit")
	}
	out := product{price: price, currency: parts[1]}
	if len(parts) == 3 {
		if out.period, err = time.ParseDuration(parts[2]); err != nil || out.period <= 0 {
			return errors.New("the period must be a duration, such as 720h")
		}
	}
	p[id] = out
	return nil
}

// config is the command line.
type config struct {
	addr, publicURL, keysDir, notifyURL string
	stateFile                           string
	notifyDelay                         time.Duration
	products                            products
}

func parse(args []string, getenv func(string) string, out io.Writer) (config, error) {
	env := func(name, def string) string {
		if v := getenv("APPSTORE_FAKE_" + name); v != "" {
			return v
		}
		return def
	}
	cfg := config{products: products{}}
	fs := flag.NewFlagSet("appstore-fake", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() {
		fmt.Fprintln(out, "Usage: appstore-fake [flags]\n\nA fake of Apple's App Store for development and test platforms.\nIt is NOT the App Store: never use it in production.")
		fs.PrintDefaults()
	}
	fs.StringVar(&cfg.addr, "addr", env("ADDR", ":12113"), "listen address")
	fs.StringVar(&cfg.publicURL, "public-url", env("PUBLIC_URL", "http://127.0.0.1:12113"), "the fake's URL as till reaches it")
	fs.StringVar(&cfg.keysDir, "keys-dir", env("KEYS_DIR", "appstore-fake"), "where the fake keeps its keys and writes till.toml; made on the first start")
	fs.StringVar(&cfg.stateFile, "state", env("STATE", ""), "a file where the fake keeps its state, so that it knows its purchases after a restart; empty keeps them in memory")
	fs.StringVar(&cfg.notifyURL, "notify-url", env("NOTIFY_URL", ""), "till's notify_path, such as http://127.0.0.1:8080/appstore/notify; empty posts nothing, and till finds the notifications in the history")
	delay, err := time.ParseDuration(env("NOTIFY_DELAY", "500ms"))
	if err != nil {
		return cfg, fmt.Errorf("APPSTORE_FAKE_NOTIFY_DELAY: %w", err)
	}
	fs.DurationVar(&cfg.notifyDelay, "notify-delay", delay, "how long after a change its notification is posted")
	for p := range strings.SplitSeq(env("PRODUCTS", ""), ",") {
		if p = strings.TrimSpace(p); p != "" {
			if err := cfg.products.Set(p); err != nil {
				return cfg, fmt.Errorf("APPSTORE_FAKE_PRODUCTS: %s: %w", p, err)
			}
		}
	}
	fs.Var(cfg.products, "product", "a product for sale, id=milliunits:CUR, with :period for a subscription; may be repeated")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	switch {
	case fs.NArg() > 0:
		return cfg, fmt.Errorf("unexpected arguments %q", fs.Args())
	case !webURL(cfg.publicURL):
		return cfg, errors.New("-public-url must be an http or https URL")
	case cfg.notifyURL != "" && !webURL(cfg.notifyURL):
		return cfg, errors.New("-notify-url must be an http or https URL")
	case cfg.keysDir == "":
		return cfg, errors.New("-keys-dir is required")
	case cfg.notifyDelay < 0:
		return cfg, errors.New("-notify-delay must not be negative")
	}
	return cfg, nil
}

func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// The files of -keys-dir: the key that till calls with, the root certificate
// that it trusts and that one's key, and the section of its configuration.
const (
	apiKeyFile     = "AuthKey.p8"
	rootFile       = "root.pem"
	rootKeyFile    = "root-private.pem"
	tillConfigFile = "till.toml"
)

// loadKeys reads the keys of dir, or makes them all when it has none.
func loadKeys(dir string) (*ecdsa.PrivateKey, appstoretest.Root, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, appstoretest.Root{}, err
	}
	read := map[string][]byte{}
	for _, name := range []string{apiKeyFile, rootFile, rootKeyFile} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, appstoretest.Root{}, err
		}
		if err == nil {
			read[name] = data
		}
	}
	if len(read) == 0 {
		return makeKeys(dir)
	}
	key, err := appstore.ParseKey(read[apiKeyFile])
	if err != nil {
		return nil, appstoretest.Root{}, fmt.Errorf("%s: %w", apiKeyFile, err)
	}
	rootKey, err := appstore.ParseKey(read[rootKeyFile])
	if err != nil {
		return nil, appstoretest.Root{}, fmt.Errorf("%s: %w", rootKeyFile, err)
	}
	certs, err := provider.ParseCertificates(read[rootFile])
	if err != nil {
		return nil, appstoretest.Root{}, fmt.Errorf("%s: %w", rootFile, err)
	}
	return key, appstoretest.Root{Cert: certs[0], Key: rootKey}, nil
}

func makeKeys(dir string) (*ecdsa.PrivateKey, appstoretest.Root, error) {
	key, root := appstoretest.NewKey(), appstoretest.NewRoot()
	for name, data := range map[string][]byte{apiKeyFile: appstoretest.KeyPEM(key), rootKeyFile: appstoretest.KeyPEM(root.Key),
		rootFile: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Cert.Raw})} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return nil, root, err
		}
	}
	// As the next start reads it.
	cert, err := x509.ParseCertificate(root.Cert.Raw)
	root.Cert = cert
	return key, root, err
}

// tillConfig returns the section of till.toml that points the App Store at
// the fake.
func tillConfig(cfg config) string {
	dir, err := filepath.Abs(cfg.keysDir)
	if err != nil {
		dir = cfg.keysDir
	}
	return fmt.Sprintf(`# What to enter in till's console for the App Store at appstore-fake, which
# wrote this file, or to move with till import beside [[apps]]. till's
# channels.allow_networks has to name the fake's network. NOT for production:
# nobody pays appstore-fake.
#
# The app that sells in it needs:
#
#   appstore = { bundle_id = %q, subscription_group = %q }
#
# and its packs and plans appstore_products with the IDs of -product.

[appstore]
issuer_id = %q
key_id = %q
private_key_file = %q
environment = "sandbox"
base_url = %q
root_cert_file = %q
`, appstoretest.BundleID, appstoretest.Group, appstoretest.IssuerID, appstoretest.KeyID, filepath.Join(dir, apiKeyFile),
		strings.TrimSuffix(cfg.publicURL, "/"), filepath.Join(dir, rootFile))
}

// warning is printed at start.
const warning = `
  ***********************************************************************
  *  appstore-fake is NOT Apple's App Store. It is a fake for           *
  *  development and test platforms. Nobody pays it, and it must never  *
  *  stand in for Apple in production.                                  *
  ***********************************************************************
`

// run serves until ctx is done. ready, when not nil, receives the address
// it listens on.
func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer, ready chan<- string) error {
	cfg, err := parse(args, getenv, stderr)
	if err != nil {
		return err
	}
	key, root, err := loadKeys(cfg.keysDir)
	if err != nil {
		return fmt.Errorf("keys: %w", err)
	}
	if err := os.WriteFile(filepath.Join(cfg.keysDir, tillConfigFile), []byte(tillConfig(cfg)), 0o644); err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	fmt.Fprint(stderr, warning)
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return err
	}
	f, err := newFake(cfg, appstoretest.Unstarted(root, key, cfg.publicURL), logger)
	if err != nil {
		return fmt.Errorf("state: %w", err)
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
	logger.Info("appstore-fake listening", slog.String("addr", ln.Addr().String()), slog.String("public_url", cfg.publicURL),
		slog.String("notify_url", cfg.notifyURL), slog.String("till_config", filepath.Join(cfg.keysDir, tillConfigFile)))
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
