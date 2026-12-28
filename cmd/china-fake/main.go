// Command china-fake is a fake of the parts of Alipay's open platform and
// WeChat Pay's API v3 that till calls, so that till takes payments of the
// flows alipay_page, alipay_wap, alipay_app, wechat_native, wechat_h5,
// wechat_jsapi, wechat_mini_program and wechat_app on a development or test platform without a merchant account. It is NOT
// Alipay or WeChat Pay and never moves money: do not point a production
// till at it.
//
// It keeps trades in memory, and in the file of -state when it is given one;
// without it, it forgets them when it stops. It serves:
//
//   - Alipay's gateway at /gateway.do: the RSA2-signed methods till calls
//     (trade query, close, refund, refund query and daily bills), and, to a browser that
//     opens the URL till returned as redirect_url, a cashier page;
//   - WeChat Pay's API under /v3: Native, H5, JSAPI, Mini Program and app
//     orders, their query and close, daily bills, refunds and their query, signed both ways; the h5_url of
//     an H5 order is a page of the fake;
//   - a page at / that lists the trades, each with a button to pay it;
//   - a control API under /fake, for scripts, that pays a trade, also one
//     of an app's signed order, and refunds one as the merchant's console
//     does.
//
// When a trade is paid, or a WeChat Pay refund succeeds, it posts the
// signed asynchronous notification the provider would, to the notify_url
// of the trade or, with -till-url, to the same path on till.
//
// It signs with keys of its own, which it makes in -keys-dir on its first
// start and reads on the next, so that till trusts the fake across
// restarts. The directory also gets till.toml, the sections of till's
// configuration that point Alipay and WeChat Pay at the fake.
//
//	china-fake -addr :12112 -public-url http://127.0.0.1:12112 \
//	  -keys-dir ./china-fake -till-url http://127.0.0.1:8080
//
// Every flag may come from a CHINA_FAKE_ variable instead, such as
// CHINA_FAKE_TILL_URL.
package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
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
	"strings"
	"syscall"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr, nil); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "china-fake:", err)
		}
		os.Exit(2)
	}
}

// config is the command line.
type config struct {
	addr, publicURL, keysDir, tillURL string
	notifyDelay                       time.Duration
	refundStatus                      string
	stateFile                         string
}

func parse(args []string, getenv func(string) string, out io.Writer) (config, error) {
	env := func(name, def string) string {
		if v := getenv("CHINA_FAKE_" + name); v != "" {
			return v
		}
		return def
	}
	var cfg config
	fs := flag.NewFlagSet("china-fake", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() {
		fmt.Fprintln(out, "Usage: china-fake [flags]\n\nA fake of Alipay and WeChat Pay for development and test platforms.\nIt is NOT Alipay or WeChat Pay: never use it in production.")
		fs.PrintDefaults()
	}
	fs.StringVar(&cfg.addr, "addr", env("ADDR", ":12112"), "listen address")
	fs.StringVar(&cfg.publicURL, "public-url", env("PUBLIC_URL", "http://127.0.0.1:12112"), "the fake's URL as browsers and till reach it")
	fs.StringVar(&cfg.keysDir, "keys-dir", env("KEYS_DIR", "china-fake"), "where the fake keeps its keys and writes till.toml; made on the first start")
	fs.StringVar(&cfg.stateFile, "state", env("STATE", ""), "a file where the fake keeps its state, so that it knows its trades after a restart; empty keeps them in memory")
	fs.StringVar(&cfg.tillURL, "till-url", env("TILL_URL", ""), "till's HTTP listener, such as http://127.0.0.1:8080: notifications go to the notify_url's path there; empty posts to the notify_url itself")
	delay, err := time.ParseDuration(env("NOTIFY_DELAY", "500ms"))
	if err != nil {
		return cfg, fmt.Errorf("CHINA_FAKE_NOTIFY_DELAY: %w", err)
	}
	fs.DurationVar(&cfg.notifyDelay, "notify-delay", delay, "how long after a change its notification is posted")
	fs.StringVar(&cfg.refundStatus, "wechatpay-refund-status", env("WECHATPAY_REFUND_STATUS", "SUCCESS"),
		"the status a new WeChat Pay refund takes: SUCCESS, notified at once, or PROCESSING, which stays so")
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
	case !webURL(c.publicURL):
		return errors.New("-public-url must be an http or https URL")
	case c.tillURL != "" && !webURL(c.tillURL):
		return errors.New("-till-url must be an http or https URL")
	case c.keysDir == "":
		return errors.New("-keys-dir is required")
	case c.notifyDelay < 0:
		return errors.New("-notify-delay must not be negative")
	case c.refundStatus != "SUCCESS" && c.refundStatus != "PROCESSING":
		return errors.New("-wechatpay-refund-status must be SUCCESS or PROCESSING")
	}
	return nil
}

func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// The files of -keys-dir. The first four are the keys of the parties the
// fake plays; the last two what till is given of them.
const (
	alipayKeyFile         = "alipay-private.pem"
	wechatpayKeyFile      = "wechatpay-private.pem"
	alipayAppKeyFile      = "alipay-app-private.pem"
	wechatpayMerchantFile = "wechatpay-merchant-private.pem"
	alipayPublicFile      = "alipay-public.pem"
	wechatpayPublicFile   = "wechatpay-public.pem"
	tillConfigFile        = "till.toml"
)

// keySet is the fake's keys.
type keySet struct {
	alipay, app, wechat, merchant *rsa.PrivateKey
}

// loadKeys reads the keys of dir, making those it lacks, and writes the
// public keys and till.toml.
func loadKeys(dir string) (keySet, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return keySet{}, err
	}
	var ks keySet
	for file, key := range map[string]**rsa.PrivateKey{
		alipayKeyFile: &ks.alipay, alipayAppKeyFile: &ks.app, wechatpayKeyFile: &ks.wechat, wechatpayMerchantFile: &ks.merchant,
	} {
		k, err := privateKey(filepath.Join(dir, file))
		if err != nil {
			return keySet{}, err
		}
		*key = k
	}
	for file, key := range map[string]*rsa.PublicKey{alipayPublicFile: &ks.alipay.PublicKey, wechatpayPublicFile: &ks.wechat.PublicKey} {
		der, err := x509.MarshalPKIXPublicKey(key)
		if err != nil {
			return keySet{}, err
		}
		if err := os.WriteFile(filepath.Join(dir, file), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o644); err != nil {
			return keySet{}, err
		}
	}
	return ks, nil
}

// privateKey reads a key, or makes it when the file does not exist.
func privateKey(path string) (*rsa.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		k, err := provider.ParsePrivateKey(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return k, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
}

// useKeys makes the fakes sign with ks. The fakes' keys are the process's,
// set once: another set is refused.
func useKeys(ks keySet) error {
	alipaytest.UseKeys(ks.app, ks.alipay)
	wechatpaytest.UseKeys(ks.merchant, ks.wechat)
	if !alipaytest.AppPrivateKey().Equal(ks.app) || !alipaytest.AlipayPrivateKey().Equal(ks.alipay) ||
		!wechatpaytest.MerchantKey().Equal(ks.merchant) || !wechatpaytest.PublicKey().Equal(&ks.wechat.PublicKey) {
		return errors.New("the process already signs with other keys")
	}
	return nil
}

// tillConfig returns the sections of till.toml that point Alipay and WeChat
// Pay at the fake. till wants https notify URLs; the fake posts to their
// path on -till-url, so they need not reach till.
func tillConfig(cfg config) string {
	dir, err := filepath.Abs(cfg.keysDir)
	if err != nil {
		dir = cfg.keysDir
	}
	base := strings.TrimSuffix(cfg.publicURL, "/")
	return fmt.Sprintf(`# What to enter in till's console for Alipay and WeChat Pay at china-fake,
# which wrote this file, or to move with till import beside [[apps]]. till's
# channels.allow_networks has to name the fake's network. NOT for production:
# china-fake moves no money.

[alipay]
app_id = %[1]q
seller_id = %[2]q
private_key_file = %[3]q
public_key_file = %[4]q
gateway = %[5]q
flows = ["alipay_page", "alipay_wap", "alipay_app"]
bills = { enabled = true }
notify_url = "https://till.localhost/alipay/notify"

[wechatpay]
mch_id = %[6]q
app_id = %[7]q
jsapi_app_id = %[8]q
mini_program_app_id = %[15]q
mobile_app_id = %[16]q
merchant_serial = %[9]q
private_key_file = %[10]q
apiv3_key = %[11]q
public_key_id = %[12]q
public_key_file = %[13]q
base_url = %[14]q
notify_url = "https://till.localhost/wechatpay/notify"
bills = { enabled = true }
`, alipaytest.AppID, alipaytest.SellerID, filepath.Join(dir, alipayAppKeyFile), filepath.Join(dir, alipayPublicFile), base+"/gateway.do",
		wechatpaytest.MerchantID, wechatpaytest.AppID, wechatpaytest.JSAPIAppID, wechatpaytest.MerchantSerial,
		filepath.Join(dir, wechatpayMerchantFile), wechatpaytest.APIv3Key, wechatpaytest.PublicKeyID, filepath.Join(dir, wechatpayPublicFile), base,
		wechatpaytest.MiniProgramAppID, wechatpaytest.MobileAppID)
}

// warning is printed at start.
const warning = `
  ***********************************************************************
  *  china-fake is NOT Alipay or WeChat Pay. It is a fake for           *
  *  development and test platforms. It moves no money, and must never  *
  *  stand in for them in production.                                   *
  ***********************************************************************
`

// run serves until ctx is done. ready, when not nil, receives the address
// it listens on.
func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer, ready chan<- string) error {
	cfg, err := parse(args, getenv, stderr)
	if err != nil {
		return err
	}
	ks, err := loadKeys(cfg.keysDir)
	if err != nil {
		return fmt.Errorf("keys: %w", err)
	}
	if err := useKeys(ks); err != nil {
		return fmt.Errorf("keys: %w", err)
	}
	if err := os.WriteFile(filepath.Join(cfg.keysDir, tillConfigFile), []byte(tillConfig(cfg)), 0o644); err != nil {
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
	logger.Info("china-fake listening", slog.String("addr", ln.Addr().String()), slog.String("public_url", cfg.publicURL),
		slog.String("till_url", cfg.tillURL), slog.String("till_config", filepath.Join(cfg.keysDir, tillConfigFile)))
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
