package till

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/veto"
)

// AppStore is an In-App Purchase key of App Store Connect, with which till
// reads what customers of the apps that have an appstore section buy with
// StoreKit. It is configured once issuer_id is set.
type AppStore struct {
	// IssuerID and KeyID name the key; PrivateKey or PrivateKeyFile is it,
	// the .p8 file that App Store Connect gives once.
	IssuerID       string `toml:"issuer_id" env:"ISSUER_ID"`
	KeyID          string `toml:"key_id" env:"KEY_ID"`
	PrivateKey     string `toml:"private_key" env:"PRIVATE_KEY" secret:"true"`
	PrivateKeyFile string `toml:"private_key_file" env:"PRIVATE_KEY_FILE"`
	// Environment is production or sandbox: a till takes the purchases of
	// one. In the sandbox nobody pays.
	Environment string `toml:"environment" env:"ENVIRONMENT" default:"production"`
	// NotifyPath is where the App Store posts its notifications, version 2:
	// App Store Connect is given its public https URL.
	NotifyPath string `toml:"notify_path" env:"NOTIFY_PATH" default:"/appstore/notify"`
	// OCSPDisabled leaves out asking Apple whether it revoked the
	// certificates it signs with, for a till that cannot reach
	// http://ocsp.apple.com.
	OCSPDisabled bool `toml:"ocsp_disabled" env:"OCSP_DISABLED"`
	// BaseURL and RootCertFile replace Apple's API and Apple's root
	// certificates, both at once: they are for tests alone.
	BaseURL      string        `toml:"base_url" env:"BASE_URL"`
	RootCertFile string        `toml:"root_cert_file" env:"ROOT_CERT_FILE"`
	Timeout      time.Duration `toml:"timeout" env:"TIMEOUT" default:"30s"`
}

// Enabled reports whether the App Store is configured.
func (a AppStore) Enabled() bool { return a.IssuerID != "" || a.KeyID != "" }

func (a AppStore) environment() appstore.Environment {
	if a.Environment == "sandbox" {
		return appstore.Sandbox
	}
	return appstore.Production
}

// AppInStore is an app of till's in the App Store.
type AppInStore struct {
	// BundleID is its bundle ID, such as com.example.shop, which its iOS and
	// macOS versions share.
	BundleID string `toml:"bundle_id"`
	// AppleID is its Apple ID in App Store Connect, a number, needed in
	// production.
	AppleID int64 `toml:"apple_id"`
	// SubscriptionGroup is the ID of the subscription group that its plans'
	// products are in.
	SubscriptionGroup string `toml:"subscription_group"`
}

// Enabled reports whether the app is in the App Store.
func (a AppInStore) Enabled() bool { return a != AppInStore{} }

var (
	bundlePattern  = regexp.MustCompile(`^[A-Za-z0-9.-]{1,155}$`)
	productPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)
	groupPattern   = regexp.MustCompile(`^[0-9]{1,32}$`)
)

func (a AppStore) validate() error {
	if !a.Enabled() {
		return nil
	}
	var p veto.Collector
	if a.Environment != "production" && a.Environment != "sandbox" {
		p.Addf("environment", "must be production or sandbox")
	}
	_, err := a.config(nil, nil)
	p.Check("", err)
	if !strings.HasPrefix(a.NotifyPath, "/") {
		p.Addf("notify_path", "must be a path")
	}
	positive(&p, "timeout", a.Timeout)
	return p.Err()
}

// config reads the key, and the certificates of a test.
func (a AppStore) config(apps []App, hc *http.Client) (appstore.Config, error) {
	cfg := appstore.Config{IssuerID: a.IssuerID, KeyID: a.KeyID, Environment: a.environment(), BaseURL: a.BaseURL,
		SkipOCSP: a.OCSPDisabled, HTTP: hc}
	switch {
	case a.IssuerID == "":
		return cfg, bad("issuer_id", "is required")
	case a.KeyID == "":
		return cfg, bad("key_id", "is required")
	case (a.BaseURL == "") != (a.RootCertFile == ""):
		return cfg, bad("base_url", "goes with root_cert_file: both replace Apple, for tests alone")
	case a.BaseURL != "" && !httpURL(a.BaseURL):
		return cfg, bad("base_url", "must be an http or https URL")
	}
	data, err := pemOf(a.PrivateKey, a.PrivateKeyFile)
	if err != nil {
		return cfg, bad("private_key", "%s", err)
	}
	if cfg.PrivateKey, err = appstore.ParseKey(data); err != nil {
		return cfg, bad("private_key", "%s", err)
	}
	if a.RootCertFile != "" {
		// Whoever has such a root can make purchases up: never with Apple's
		// own API, which a production till reads.
		if u, err := url.Parse(a.BaseURL); err != nil || u.Hostname() == "apple.com" || strings.HasSuffix(u.Hostname(), ".apple.com") {
			return cfg, bad("root_cert_file", "is for tests: Apple's API is read with Apple's own roots")
		}
		data, err := os.ReadFile(a.RootCertFile)
		if err != nil {
			return cfg, bad("root_cert_file", "cannot read %s", a.RootCertFile)
		}
		if cfg.Roots, err = provider.ParseCertificates(data); err != nil {
			return cfg, bad("root_cert_file", "%s", err)
		}
	}
	for _, app := range apps {
		if app.AppStore.Enabled() {
			cfg.Apps = append(cfg.Apps, appstore.App{BundleID: app.AppStore.BundleID, AppleID: app.AppStore.AppleID})
		}
	}
	return cfg, nil
}

// validateAppStore checks the apps in the App Store and what sells their
// packs and plans.
func (c *Config) validateAppStore(p *veto.Collector) {
	bundles := map[string]bool{}
	for i, a := range c.Apps {
		field, in := at("apps", i), a.AppStore
		products := map[string]bool{}
		check := func(field string, list []string) {
			for j, id := range list {
				switch {
				case !productPattern.MatchString(id):
					p.Addf(at(field, j), "must be a product ID of App Store Connect")
				case products[id]:
					p.Addf(at(field, j), "is sold twice: a product sells one pack or plan")
				}
				products[id] = true
			}
		}
		for j, pack := range a.Packs {
			check(at(field+".packs", j)+".appstore_products", pack.AppStoreProducts)
		}
		plans := false
		for j, plan := range a.Plans {
			check(at(field+".plans", j)+".appstore_products", plan.AppStoreProducts)
			plans = plans || len(plan.AppStoreProducts) > 0
		}
		if !in.Enabled() {
			if len(products) > 0 {
				p.Addf(field+".appstore", "is required with appstore_products")
			}
			continue
		}
		if !c.AppStore.Enabled() {
			p.Addf(field+".appstore", "needs the section appstore, with the key that reads its purchases")
		}
		if !bundlePattern.MatchString(in.BundleID) {
			p.Addf(field+".appstore.bundle_id", "must be the app's bundle ID, such as com.example.shop")
		} else if bundles[in.BundleID] {
			p.Addf(field+".appstore.bundle_id", "is another app's")
		}
		bundles[in.BundleID] = true
		if in.AppleID < 0 || in.AppleID == 0 && c.AppStore.environment() == appstore.Production {
			p.Addf(field+".appstore.apple_id", "must be the app's Apple ID, a number, in production")
		}
		if (plans || in.SubscriptionGroup != "") && !groupPattern.MatchString(in.SubscriptionGroup) {
			p.Addf(field+".appstore.subscription_group", "must be the ID of the subscription group of the plans' products, a number")
		}
	}
	if c.AppStore.Enabled() && len(bundles) == 0 {
		p.Addf("apps.appstore", "at least one app must be in the App Store with appstore")
	}
}

// newAppStore returns the client of the App Store; nil without one.
func newAppStore(cfg Config, transport http.RoundTripper, retry resil.Retry, now func() time.Time) (*appstore.Client, error) {
	if !cfg.AppStore.Enabled() {
		return nil, nil
	}
	ac, err := cfg.AppStore.config(cfg.Apps, &http.Client{Timeout: cfg.AppStore.Timeout, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
	if err != nil {
		return nil, fmt.Errorf("appstore: %w", err)
	}
	ac.Retry, ac.Now = retry, now
	return appstore.New(ac)
}

// CheckAppStore reads the notification history of each app from the App
// Store Server API, which proves that Apple takes the key for it. When the
// App Store cannot be reached, it says so on out and checks nothing.
func CheckAppStore(ctx context.Context, cfg Config, out io.Writer) error {
	client, err := newAppStore(cfg, nil, resil.Retry{Attempts: 1}, nil)
	if err != nil || client == nil {
		return err
	}
	var errs []error
	n := 0
	for _, a := range cfg.Apps {
		if !a.AppStore.Enabled() {
			continue
		}
		now := time.Now()
		err := client.MissedNotifications(ctx, a.AppStore.BundleID, now.Add(-time.Minute), now, func(appstore.Notification, error) error { return nil })
		if err != nil && provider.Rejected(err) == nil && !provider.KeyRefused(err) {
			_, werr := fmt.Fprintf(out, "App Store not checked: it could not be reached: %v\n", err)
			return werr
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("App Store app %s: the key, its issuer or the bundle ID is refused: %w", a.AppStore.BundleID, err))
		}
		n++
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "App Store ok: %d apps in %s; the product IDs cannot be checked\n", n, strings.ToLower(string(client.Environment())))
	return err
}

// appStoreNotifications receives the App Store Server Notifications: the
// client verifies them, and the service reads what they are about. Apple
// sends one again, five times over six and a half days, unless the answer is
// from 200 to 206:
// https://developer.apple.com/documentation/appstoreservernotifications/responding-to-app-store-server-notifications.
type appStoreNotifications struct {
	client  *appstore.Client
	service *service.Service
	logger  *slog.Logger
}

func (h *appStoreNotifications) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventBytes))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	n, err := h.client.ParseNotification(ctx, body)
	if e, ok := errors.AsType[*appstore.EnvironmentError](err); ok {
		// Signed by Apple, for the till of the other environment.
		h.logger.WarnContext(ctx, "App Store notification of another environment ignored", slog.String("environment", string(e.Got)))
		w.WriteHeader(http.StatusOK)
		return
	}
	if errors.Is(err, appstore.ErrUntrusted) {
		h.logger.WarnContext(ctx, "App Store notification refused", slog.Any("error", err))
		http.Error(w, "invalid notification", http.StatusBadRequest)
		return
	}
	if err == nil {
		err = h.service.HandleAppStoreNotification(ctx, n)
	}
	if err != nil {
		level := slog.LevelError
		if errors.Is(err, ctx.Err()) || errors.Is(err, domain.ErrProviderUnavailable) {
			level = slog.LevelWarn
		}
		h.logger.Log(ctx, level, "App Store notification not handled", slog.String("notification", n.ID), slog.String("type", n.Type), slog.Any("error", err))
		http.Error(w, "notification not handled", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// plansOf reports whether any plan of the apps matches.
func plansOf(cfg Config, match func(Plan) bool) bool {
	return slices.ContainsFunc(cfg.Apps, func(a App) bool { return slices.ContainsFunc(a.Plans, match) })
}
