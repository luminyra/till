// Package providers knows what the settings of each payment provider mean:
// which there are and which of them are secrets, whether they are valid, how to
// call the provider with them, and whose account they are of. The settings come
// from the database, where operators change them in the console, so that every
// connection made with them goes through a guard that refuses the addresses of
// internal networks.
package providers

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/trans/client"
	"github.com/luminyra/veto"
)

// Account is the merchant's account at a provider that settings are of.
type Account struct {
	// ID tells it from the provider's others: Stripe's acct_, the ID of
	// Alipay's application, WeChat Pay's mchid, or the issuer ID of App Store
	// Connect.
	ID string
	// Name is what the provider calls the merchant, when it says.
	Name string
	// Live says that real money moves. A sandbox, a test key and a fake are not.
	Live bool
	// Simulated says that the address is not the provider's own, as a fake's.
	Simulated bool
}

// Options are what the providers are called with.
type Options struct {
	// Allow lists the internal networks that may be called all the same, such
	// as that of the fakes.
	Allow []netip.Prefix
	// PublicURL is till's address on the internet, which the callbacks are
	// under, such as https://pay.example.com.
	PublicURL string
	// Transport wraps the guarded transport, such as to trace it.
	Transport func(http.RoundTripper) http.RoundTripper
	// Retry returns how the calls of a provider are retried.
	Retry func(name string) resil.Retry
	// Timeout bounds each request. Zero is 30 seconds.
	Timeout time.Duration
	Now     func() time.Time
}

// Providers opens the providers with their settings.
type Providers struct {
	Options
	http *http.Client
}

// New returns the providers.
func New(o Options) (*Providers, error) {
	guard, err := client.NewGuard(client.GuardConfig{Allow: o.Allow, MaxRedirects: -1})
	if err != nil {
		return nil, err
	}
	hc := guard.Client(http.DefaultTransport.(*http.Transport).Clone())
	if o.Transport != nil {
		hc.Transport = o.Transport(hc.Transport)
	}
	hc.Timeout = cmp.Or(o.Timeout, 30*time.Second)
	if o.Retry == nil {
		o.Retry = func(string) resil.Retry { return resil.Retry{} }
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Providers{Options: o, http: hc}, nil
}

// paths are where each provider posts to till.
var paths = map[domain.Provider]string{
	domain.Stripe: "/stripe/webhook", domain.Alipay: "/alipay/notify",
	domain.WeChatPay: "/wechatpay/notify", domain.AppStore: "/appstore/notify",
}

// CallbackPath returns the path that a provider posts to.
func CallbackPath(p domain.Provider) string { return paths[p] }

// Callback returns the URL to give to a provider, empty without a PublicURL.
func (p *Providers) Callback(of domain.Provider) string {
	if p.PublicURL == "" {
		return ""
	}
	return strings.TrimSuffix(p.PublicURL, "/") + paths[of]
}

// Shape says which settings a provider has, and which are secrets.
func Shape(p domain.Provider) stored.Shape {
	switch p {
	case domain.Stripe:
		return stored.ShapeOf[Stripe]()
	case domain.Alipay:
		return stored.ShapeOf[Alipay]()
	case domain.WeChatPay:
		return stored.ShapeOf[WeChatPay]()
	case domain.AppStore:
		return stored.ShapeOf[AppStore]()
	}
	return stored.Shape{}
}

// SentTo returns the settings that say to which server the secrets of a
// provider go, or what is signed with them.
func SentTo(p domain.Provider) []string {
	switch p {
	case domain.Alipay:
		return []string{"gateway"}
	case domain.Stripe, domain.WeChatPay, domain.AppStore:
		return []string{"base_url"}
	}
	return nil
}

// Opened is a provider that can be called. The field of its kind is set.
type Opened struct {
	Provider domain.Provider
	Stripe   *stripe.Client
	Channel  provider.Channel
	AppStore *appstore.Client
	// Bills says to read the provider's daily bills.
	Bills bool

	account Account
	stripe  Stripe
	now     func() time.Time
	bundles []string
}

// Open returns a provider with its settings by name, secrets among them. It
// asks the provider nothing. What is wrong is a *veto.Error or a *stored.Error
// that names the setting and shows no value. apps are those in the App Store.
func (p *Providers) Open(of domain.Provider, values map[string]string, apps []appstore.App) (Opened, error) {
	switch of {
	case domain.Stripe:
		return open(values, Stripe{}, p.stripe)
	case domain.Alipay:
		return open(values, Alipay{}, p.alipay)
	case domain.WeChatPay:
		return open(values, WeChatPay{}, p.wechatpay)
	case domain.AppStore:
		return open(values, AppStore{}, func(s AppStore) (Opened, error) { return p.appstore(s, apps) })
	}
	return Opened{}, fmt.Errorf("till: no provider %q", of)
}

func open[T any](values map[string]string, s T, with func(T) (Opened, error)) (Opened, error) {
	if err := stored.Fill(&s, values); err != nil {
		return Opened{}, err
	}
	return with(s)
}

// Webhook returns what verifies Stripe's events now: with the signing secret,
// and with the one before it until its time is over.
func (o Opened) Webhook() stripe.Verifier {
	v := stripe.Verifier{Secrets: []string{o.stripe.WebhookSecret}, Now: o.now}
	if o.stripe.WebhookSecretOld != "" && o.now().Before(o.stripe.WebhookSecretOldUntil) {
		v.Secrets = append(v.Secrets, o.stripe.WebhookSecretOld)
	}
	return v
}

// ErrNoApp is that the App Store cannot be asked, as its key is checked with an
// app of it.
var ErrNoApp = errors.New("no app has a bundle ID, with which the key is checked")

// ErrKeyMode is that a key is of another mode than its provider says.
var ErrKeyMode = errors.New("the key is of another mode than Stripe says")

// Verify asks the provider whose account it is, which moves no money and
// changes nothing. An error is that the provider does not take the settings, or
// could not be asked; provider.Rejected, provider.KeyRefused and *stripe.Error
// tell which.
func (o Opened) Verify(ctx context.Context) (Account, error) {
	a := o.account
	switch {
	case o.Stripe != nil:
		at, err := o.Stripe.Account(ctx)
		if err != nil {
			return Account{}, err
		}
		live := !strings.Contains(o.stripe.SecretKey, "k_test_")
		if live != at.Livemode {
			return Account{}, ErrKeyMode
		}
		a.ID, a.Name, a.Live = at.ID, at.Name, at.Livemode && !a.Simulated
	case o.Channel != nil:
		// A trade that nobody made: the answer that there is none is signed, and
		// comes only when the provider takes the signature of the question.
		t, err := o.Channel.Query(ctx, "check"+strings.ToLower(rand.Text())[:20])
		if err != nil {
			return Account{}, err
		}
		if t.Status != provider.TradeNotFound {
			return Account{}, errors.New("the provider has a trade that nobody made")
		}
	case o.AppStore != nil:
		if len(o.bundles) == 0 {
			return Account{}, ErrNoApp
		}
		now := time.Now()
		for _, bundle := range o.bundles {
			err := o.AppStore.MissedNotifications(ctx, bundle, now.Add(-time.Minute), now, func(appstore.Notification, error) error { return nil })
			if err != nil {
				return Account{}, fmt.Errorf("app %s: %w", bundle, err)
			}
		}
	}
	return a, nil
}

// HasPayment reports whether the provider has a payment: a PaymentIntent of
// Stripe, an order of Alipay or WeChat Pay by its out_trade_no, or a transaction
// of an app, by its bundle ID, in the App Store.
func (o Opened) HasPayment(ctx context.Context, bundle, id string) (bool, error) {
	switch {
	case o.Stripe != nil:
		_, err := o.Stripe.PaymentIntent(ctx, id)
		if stripe.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	case o.AppStore != nil:
		_, err := o.AppStore.Transaction(ctx, bundle, id)
		if appstore.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	}
	t, err := o.Channel.Query(ctx, id)
	return err == nil && t.Status != provider.TradeNotFound, err
}

// HasSubscription reports whether Stripe has a subscription.
func (o Opened) HasSubscription(ctx context.Context, id string) (bool, error) {
	_, err := o.Stripe.Subscription(ctx, id)
	if stripe.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// HasCustomer reports whether Stripe has a customer, or had one that was deleted
// there.
func (o Opened) HasCustomer(ctx context.Context, id string) (bool, error) {
	_, err := o.Stripe.Customer(ctx, id)
	if stripe.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// bad reports an invalid setting.
func bad(field, format string, args ...any) error {
	var p veto.Collector
	p.Addf(field, format, args...)
	return p.Err()
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil && u.Fragment == ""
}

// own reports whether an address is one of the provider's, over https.
func own(address string, hosts ...string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && slices.Contains(hosts, u.Host)
}

// flowsOf returns the flows that names turn on, out of all; without names,
// the defaults.
func flowsOf(names []string, defaults, all []domain.Flow) ([]domain.Flow, error) {
	if len(names) == 0 {
		return defaults, nil
	}
	var out []domain.Flow
	for _, n := range names {
		f := domain.Flow(strings.ToLower(n))
		if !slices.Contains(all, f) {
			return nil, bad("flows", "must be of %v", all)
		}
		out = append(out, f)
	}
	return out, nil
}

// callback returns the URL that a provider is told with every order.
func (p *Providers) callback(of domain.Provider) (string, error) {
	u := p.Callback(of)
	if veto.HTTPS()(u) != nil {
		return "", errors.New("set http.public_url in till's configuration to its https address first: the provider posts there")
	}
	return u, nil
}

// ofApple reports whether an address is one of Apple's.
func ofApple(address string) bool {
	u, err := url.Parse(address)
	host := ""
	if err == nil {
		host = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	}
	return err != nil || host == "apple.com" || strings.HasSuffix(host, ".apple.com")
}
