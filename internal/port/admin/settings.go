package admin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

// The API of what operators set up. No answer holds a secret, but for the key
// or the signing secret that a request has just made. Those who may only read
// see the settings too.

func by(c caller) settings.Operator { return settings.Operator{ID: c.ID, Name: c.Name} }

type accountView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Live      bool   `json:"live"`
	Simulated bool   `json:"simulated"`
	// Used says that the provider stays with this account.
	Used bool `json:"used"`
}

type settingView struct {
	Name   string `json:"name"`
	Secret bool   `json:"secret"`
}

type providerView struct {
	Provider domain.Provider `json:"provider"`
	// SetUp is false for one without settings, which has only what follows
	// Callback.
	SetUp    bool         `json:"set_up"`
	Enabled  bool         `json:"enabled"`
	Revision int64        `json:"revision"`
	Version  int          `json:"version"`
	Account  *accountView `json:"account,omitempty"`
	// Values are the settings that are no secret, and Hints what may be shown of
	// those that are.
	Values map[string]string `json:"settings"`
	Hints  map[string]string `json:"secrets"`
	// Problem is set while the settings cannot be used; InUse is the version
	// that is in its place, 0 for none.
	Problem    string     `json:"problem,omitempty"`
	InUse      int        `json:"in_use,omitempty"`
	UpdateTime *time.Time `json:"update_time,omitempty"`
	UpdatedBy  string     `json:"updated_by,omitempty"`

	// Refused is set while the provider refuses the key.
	Refused *payments.Refusal `json:"refused,omitempty"`

	// Callback is the address to give to the provider, empty while till does not
	// know its own.
	Callback     string        `json:"callback_url"`
	CallbackPath string        `json:"callback_path"`
	Names        []settingView `json:"names"`
	// Open is how much goes on with the provider that a change concerns.
	Open *openView `json:"open,omitempty"`
}

type openView struct {
	Payments      int64 `json:"payments"`
	Refunds       int64 `json:"refunds"`
	Subscriptions int64 `json:"subscriptions"`
}

func problem(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, stored.ErrSealed):
		return "sealed"
	case errors.Is(err, settings.ErrUnreadable):
		return "unreadable"
	}
	return "invalid"
}

func (s *Server) providerOf(ctx context.Context, all settings.Everything, p domain.Provider) (providerView, error) {
	out := providerView{Provider: p, Values: map[string]string{}, Hints: map[string]string{}, Names: []settingView{},
		Callback: s.Settings.Providers.Callback(p), CallbackPath: s.Settings.Providers.CallbackPath(p)}
	for x := range s.Settings.Providers.Shape(p).All() {
		out.Names = append(out.Names, settingView{x.Name, x.Secret})
	}
	c, ok := all.Find(p)
	if !ok {
		return out, nil
	}
	out.SetUp, out.Enabled, out.Revision, out.Version = true, c.Enabled, c.Revision, c.Live
	out.Account = &accountView{c.Account.ID, c.Account.Name, c.Account.Live, c.Account.Simulated, c.Account.Used}
	out.Values, out.Hints = orEmptyMap(c.Version.Plain), orEmptyMap(c.Version.Hints)
	out.UpdateTime, out.UpdatedBy = &c.UpdateTime, c.Version.CreatedBy
	inUse, err := s.Live.Problem(p)
	if out.Problem = problem(err); err != nil {
		out.InUse = inUse
	}
	open, err := s.Settings.Open(ctx, p, "")
	if err != nil {
		return out, err
	}
	out.Open = &openView{open.Payments, open.Refunds, open.Subscriptions}
	refusals, err := s.Service.Refusals(ctx)
	if i := slices.IndexFunc(refusals, func(r payments.Refusal) bool { return r.Provider == p }); i >= 0 {
		out.Refused = &refusals[i]
	}
	return out, err
}

func (s *Server) providers(r *http.Request, _ caller) (any, error) {
	all, err := s.Settings.Everything(r.Context())
	if err != nil {
		return nil, err
	}
	out := make([]providerView, len(domain.Providers))
	for i, p := range domain.Providers {
		if out[i], err = s.providerOf(r.Context(), all, p); err != nil {
			return nil, err
		}
	}
	return map[string]any{"providers": out}, nil
}

func providerParam(r *http.Request) (domain.Provider, error) {
	p := domain.Provider(r.PathValue("provider"))
	if !slices.Contains(domain.Providers, p) {
		return p, failure{http.StatusNotFound, "TILL_NOT_FOUND", "There is no such provider.", ""}
	}
	return p, nil
}

// changedProvider answers a change of a provider with what it is now.
func (s *Server) changedProvider(r *http.Request, p domain.Provider, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	all, err := s.Settings.Everything(r.Context())
	if err != nil {
		return nil, err
	}
	return s.providerOf(r.Context(), all, p)
}

func (s *Server) saveProvider(r *http.Request, c caller) (any, error) {
	p, err := providerParam(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Revision     int64             `json:"revision"`
		Enabled      bool              `json:"enabled"`
		Settings     map[string]string `json:"settings"`
		Secrets      map[string]string `json:"secrets"`
		Keep         []string          `json:"keep"`
		OverlapHours int               `json:"overlap_hours"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	err = s.Settings.SaveChannel(detached(r), by(c), settings.SaveChannel{Provider: p, Revision: in.Revision, Enabled: in.Enabled,
		Plain: in.Settings, Secrets: in.Secrets, Keep: in.Keep, Overlap: hours(in.OverlapHours)})
	return s.changedProvider(r, p, err)
}

// hours keeps a number of hours within what a duration holds.
func hours(n int) time.Duration { return time.Duration(min(max(n, -1), 24*365)) * time.Hour }

func (s *Server) switchProvider(r *http.Request, c caller) (any, error) {
	p, err := providerParam(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.changedProvider(r, p, s.Settings.SwitchChannel(detached(r), by(c), p, in.Enabled))
}

func (s *Server) rollbackProvider(r *http.Request, c caller) (any, error) {
	p, err := providerParam(r)
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(r.PathValue("version"))
	if err != nil {
		return nil, invalid("version must be a number.")
	}
	return s.changedProvider(r, p, s.Settings.RollbackChannel(detached(r), by(c), p, n))
}

func (s *Server) deleteProvider(r *http.Request, c caller) (any, error) {
	p, err := providerParam(r)
	if err != nil {
		return nil, err
	}
	return s.changedProvider(r, p, s.Settings.DeleteChannel(detached(r), by(c), p))
}

func (s *Server) providerVersions(r *http.Request, _ caller) (any, error) {
	p, err := providerParam(r)
	if err != nil {
		return nil, err
	}
	list, err := s.Settings.ChannelVersions(r.Context(), p)
	if err != nil {
		return nil, err
	}
	type version struct {
		Version    int               `json:"version"`
		Values     map[string]string `json:"settings"`
		Hints      map[string]string `json:"secrets"`
		CreateTime time.Time         `json:"create_time"`
		CreatedBy  string            `json:"created_by"`
	}
	return map[string]any{"versions": views(list, func(v settings.Version) version {
		return version{v.Number, orEmptyMap(v.Plain), orEmptyMap(v.Hints), v.CreateTime, v.CreatedBy}
	})}, nil
}

type appView struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	Revision int64  `json:"revision"`
	appSettings
	WardKeyHint       string     `json:"ward_key_hint"`
	WebhookSecretHint string     `json:"webhook_secret_hint"`
	WebhookOldUntil   *time.Time `json:"webhook_old_until,omitempty"`
	Problem           string     `json:"problem,omitempty"`
	Keys              []keyView  `json:"keys"`
	Plans             []planView `json:"plans"`
	Packs             []packView `json:"packs"`
	CreateTime        time.Time  `json:"create_time"`
	UpdateTime        time.Time  `json:"update_time"`
	// Open is how much goes on in the app.
	Open *openView `json:"open,omitempty"`
}

// appSettings are what an app is saved with.
type appSettings struct {
	Providers         []domain.Provider `json:"providers"`
	TopUpCurrencies   []string          `json:"top_up_currencies"`
	TopUpMin          int64             `json:"top_up_min"`
	TopUpMax          int64             `json:"top_up_max"`
	BundleID          string            `json:"bundle_id"`
	AppleID           int64             `json:"apple_id"`
	SubscriptionGroup string            `json:"subscription_group"`
	WebhookEnabled    bool              `json:"webhook_enabled"`
	WebhookURL        string            `json:"webhook_url"`
	WebhookTypes      []string          `json:"webhook_types"`
}

type keyView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Hint       string    `json:"hint"`
	CreateTime time.Time `json:"create_time"`
	CreatedBy  string    `json:"created_by"`
}

func keyOf(k settings.Key) keyView { return keyView{k.ID, k.Name, k.Hint, k.CreateTime, k.CreatedBy} }

type planPriceView struct {
	Version          int             `json:"version"`
	StripePrice      string          `json:"stripe_price"`
	Amount           int64           `json:"amount"`
	Currency         string          `json:"currency"`
	Interval         domain.Interval `json:"interval"`
	IntervalCount    int             `json:"interval_count"`
	AppStoreProducts []string        `json:"app_store_products"`
	CreateTime       time.Time       `json:"create_time"`
	CreatedBy        string          `json:"created_by"`
	// Subscriptions are those that have not ended and are billed this price; for
	// a prepaid plan, whose next period costs the latest, they are with that one.
	Subscriptions int64 `json:"subscriptions"`
}

type planView struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	TrialDays      int             `json:"trial_days"`
	UserSelectable bool            `json:"user_selectable"`
	OnSale         bool            `json:"on_sale"`
	Revision       int64           `json:"revision"`
	Prices         []planPriceView `json:"prices"`
}

type packPriceView struct {
	Version          int       `json:"version"`
	Amount           int64     `json:"amount"`
	Currency         string    `json:"currency"`
	Credit           int64     `json:"credit"`
	CreditCurrency   string    `json:"credit_currency"`
	AppStoreProducts []string  `json:"app_store_products"`
	CreateTime       time.Time `json:"create_time"`
	CreatedBy        string    `json:"created_by"`
}

type packView struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	UserSelectable bool            `json:"user_selectable"`
	OnSale         bool            `json:"on_sale"`
	Revision       int64           `json:"revision"`
	Prices         []packPriceView `json:"prices"`
}

func (s *Server) appOf(ctx context.Context, all settings.Everything, id string) (appView, error) {
	a, err := all.App(id)
	if err != nil {
		return appView{}, err
	}
	out := appView{ID: a.ID, Enabled: a.Enabled, Revision: a.Revision, CreateTime: a.CreateTime, UpdateTime: a.UpdateTime,
		Providers: orEmpty(a.Providers), TopUpCurrencies: orEmpty(a.TopUpCurrencies), TopUpMin: a.TopUpMin, TopUpMax: a.TopUpMax,
		BundleID: a.BundleID, AppleID: a.AppleID, SubscriptionGroup: a.SubscriptionGroup,
		WebhookEnabled: a.WebhookEnabled, WebhookURL: a.WebhookURL, WebhookTypes: orEmpty(a.WebhookTypes),
		WardKeyHint: a.Secrets.Hints["ward_key"], WebhookSecretHint: a.Secrets.Hints["webhook_secret"],
		Problem: problem(s.Live.AppProblem(id)), Keys: []keyView{}, Plans: []planView{}, Packs: []packView{}}
	if a.WebhookOldUntil.After(time.Now()) {
		out.WebhookOldUntil = &a.WebhookOldUntil
	}
	for _, k := range all.Keys {
		if k.App == id {
			out.Keys = append(out.Keys, keyOf(k))
		}
	}
	billed, err := s.Settings.Billed(ctx, id)
	if err != nil {
		return out, err
	}
	for _, p := range all.Plans {
		if p.App == id {
			prepaid := 0
			for _, x := range slices.Backward(p.Prices) {
				if x.StripePrice == "" && x.Amount > 0 {
					prepaid = x.Version
				}
			}
			out.Plans = append(out.Plans, planView{p.ID, p.Name, p.TrialDays, p.UserSelectable, p.OnSale, p.Revision, views(p.Prices, func(x settings.PlanPrice) planPriceView {
				n := billed[x.StripePrice]
				if x.Version == prepaid {
					n = billed["plan:"+p.ID]
				}
				return planPriceView{x.Version, x.StripePrice, x.Amount, x.Currency, x.Interval, x.IntervalCount, orEmpty(x.AppStoreProducts), x.CreateTime, x.CreatedBy, n}
			})})
		}
	}
	for _, p := range all.Packs {
		if p.App == id {
			out.Packs = append(out.Packs, packView{p.ID, p.Name, p.UserSelectable, p.OnSale, p.Revision, views(p.Prices, func(x settings.PackPrice) packPriceView {
				return packPriceView{x.Version, x.Amount, x.Currency, x.Credit, x.CreditCurrency, orEmpty(x.AppStoreProducts), x.CreateTime, x.CreatedBy}
			})})
		}
	}
	open, err := s.Settings.Open(ctx, "", id)
	out.Open = &openView{open.Payments, open.Refunds, open.Subscriptions}
	return out, err
}

func (s *Server) changedApp(r *http.Request, id string, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	all, err := s.Settings.Everything(r.Context())
	if err != nil {
		return nil, err
	}
	return s.appOf(r.Context(), all, id)
}

// servedApps lists the status Deck needs to set up an app across services.
func (s *Server) servedApps(r *http.Request, _ caller) (any, error) {
	all, err := s.Settings.Everything(r.Context())
	if err != nil {
		return nil, err
	}
	type status struct {
		AppID   string `json:"appId"`
		Enabled bool   `json:"enabled"`
		Problem string `json:"problem,omitempty"`
	}
	return map[string]any{"apps": views(all.Apps, func(a settings.App) status {
		return status{a.ID, a.Enabled, problem(s.Live.AppProblem(a.ID))}
	})}, nil
}

func (s *Server) serveApp(r *http.Request, c caller) (any, error) {
	var in struct {
		AppID string `json:"appId"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return map[string]string{"appId": in.AppID}, s.Settings.CreateApp(detached(r), by(c), in.AppID)
}

func (s *Server) appAction(r *http.Request, c caller) (any, error) {
	app, ok := strings.CutSuffix(r.PathValue("action"), ":setWardKey")
	if !ok || !settings.ValidAppID(app) {
		return nil, errNoEndpoint
	}
	return map[string]string{"appId": app}, s.changeWardKey(r, c, app)
}

func (s *Server) apps(r *http.Request, _ caller) (any, error) {
	all, err := s.Settings.Everything(r.Context())
	if err != nil {
		return nil, err
	}
	type app struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
		Keys    int    `json:"keys"`
		Plans   int    `json:"plans"`
		Packs   int    `json:"packs"`
		Webhook bool   `json:"webhook"`
		Problem string `json:"problem,omitempty"`
	}
	count := func(n int, is func(i int) bool) (c int) {
		for i := range n {
			if is(i) {
				c++
			}
		}
		return c
	}
	return map[string]any{"apps": views(all.Apps, func(a settings.App) app {
		return app{a.ID, a.Enabled, count(len(all.Keys), func(i int) bool { return all.Keys[i].App == a.ID }),
			count(len(all.Plans), func(i int) bool { return all.Plans[i].App == a.ID && all.Plans[i].OnSale }),
			count(len(all.Packs), func(i int) bool { return all.Packs[i].App == a.ID && all.Packs[i].OnSale }),
			a.WebhookEnabled, problem(s.Live.AppProblem(a.ID))}
	})}, nil
}

func (s *Server) app(r *http.Request, _ caller) (any, error) {
	return s.changedApp(r, r.PathValue("app"), nil)
}

func (s *Server) createApp(r *http.Request, c caller) (any, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.changedApp(r, in.ID, s.Settings.CreateApp(detached(r), by(c), in.ID))
}

func (s *Server) saveApp(r *http.Request, c caller) (any, error) {
	var in struct {
		Revision int64 `json:"revision"`
		Enabled  bool  `json:"enabled"`
		appSettings
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	id := r.PathValue("app")
	return s.changedApp(r, id, s.Settings.UpdateApp(detached(r), by(c), settings.UpdateApp{App: id, Revision: in.Revision, Enabled: in.Enabled,
		Providers: in.Providers, TopUpCurrencies: in.TopUpCurrencies, TopUpMin: in.TopUpMin, TopUpMax: in.TopUpMax,
		BundleID: in.BundleID, AppleID: in.AppleID, SubscriptionGroup: in.SubscriptionGroup,
		WebhookEnabled: in.WebhookEnabled, WebhookURL: in.WebhookURL, WebhookTypes: in.WebhookTypes}))
}

func (s *Server) deleteApp(r *http.Request, c caller) (any, error) {
	return map[string]any{}, s.Settings.DeleteApp(detached(r), by(c), r.PathValue("app"))
}

func (s *Server) setWardKey(r *http.Request, c caller) (any, error) {
	id := r.PathValue("app")
	return s.changedApp(r, id, s.changeWardKey(r, c, id))
}

func (s *Server) changeWardKey(r *http.Request, c caller, id string) error {
	var in struct {
		Key string `json:"key"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	return s.Settings.SetWardKey(detached(r), by(c), id, in.Key)
}

func (s *Server) rotateWebhookSecret(r *http.Request, c caller) (any, error) {
	var in struct {
		OverlapHours int `json:"overlap_hours"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	// In the URL, as a till that does not know it refuses a body with it.
	var revision int64
	if v := r.URL.Query().Get("revision"); v != "" {
		var err error
		if revision, err = strconv.ParseInt(v, 10, 64); err != nil || revision < 1 {
			return nil, invalid("revision must be a positive number.")
		}
	}
	secret, err := s.Settings.RotateWebhookSecret(detached(r), by(c), r.PathValue("app"), revision, hours(in.OverlapHours))
	if err != nil {
		return nil, err
	}
	return map[string]any{"secret": secret}, nil
}

func (s *Server) createKey(r *http.Request, c caller) (any, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	k, secret, err := s.Settings.CreateKey(detached(r), by(c), r.PathValue("app"), in.Name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": keyOf(k), "secret": secret}, nil
}

func (s *Server) revokeKey(r *http.Request, c caller) (any, error) {
	return map[string]any{}, s.Settings.RevokeKey(detached(r), by(c), r.PathValue("app"), r.PathValue("key"))
}

// offer is what a plan and a pack are saved with.
type offer struct {
	Revision         int64    `json:"revision"`
	Name             string   `json:"name"`
	UserSelectable   bool     `json:"user_selectable"`
	OnSale           bool     `json:"on_sale"`
	AppStoreProducts []string `json:"app_store_products"`
}

func (o offer) of(app, id string) settings.Offer {
	return settings.Offer{App: app, ID: id, Revision: o.Revision, Name: o.Name, UserSelectable: o.UserSelectable, OnSale: o.OnSale, AppStoreProducts: o.AppStoreProducts}
}

func (s *Server) savePlan(r *http.Request, c caller) (any, error) {
	var in struct {
		offer
		TrialDays     int             `json:"trial_days"`
		StripePrice   string          `json:"stripe_price"`
		Amount        int64           `json:"amount"`
		Currency      string          `json:"currency"`
		Interval      domain.Interval `json:"interval"`
		IntervalCount int             `json:"interval_count"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	app := r.PathValue("app")
	return s.changedApp(r, app, s.Settings.SavePlan(detached(r), by(c), settings.SavePlan{Offer: in.of(app, r.PathValue("id")), TrialDays: in.TrialDays, StripePrice: in.StripePrice,
		Amount: in.Amount, Currency: in.Currency, Interval: in.Interval, IntervalCount: in.IntervalCount}))
}

func (s *Server) savePack(r *http.Request, c caller) (any, error) {
	var in struct {
		offer
		Amount         int64  `json:"amount"`
		Currency       string `json:"currency"`
		Credit         int64  `json:"credit"`
		CreditCurrency string `json:"credit_currency"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	app := r.PathValue("app")
	return s.changedApp(r, app, s.Settings.SavePack(detached(r), by(c), settings.SavePack{Offer: in.of(app, r.PathValue("id")),
		Amount: in.Amount, Currency: in.Currency, Credit: in.Credit, CreditCurrency: in.CreditCurrency}))
}

func (s *Server) deletePlan(r *http.Request, c caller) (any, error) {
	return map[string]any{}, s.Settings.DeletePlan(detached(r), by(c), r.PathValue("app"), r.PathValue("id"))
}

func (s *Server) deletePack(r *http.Request, c caller) (any, error) {
	return map[string]any{}, s.Settings.DeletePack(detached(r), by(c), r.PathValue("app"), r.PathValue("id"))
}

func (s *Server) checkPrices(r *http.Request, _ caller) (any, error) {
	list, err := s.Settings.CheckPrices(r.Context(), r.PathValue("app"))
	if err != nil {
		return nil, err
	}
	type check struct {
		Plan          string          `json:"plan"`
		StripePrice   string          `json:"stripe_price"`
		State         string          `json:"state"`
		Amount        int64           `json:"amount"`
		Currency      string          `json:"currency"`
		Interval      domain.Interval `json:"interval"`
		IntervalCount int             `json:"interval_count"`
	}
	return map[string]any{"prices": views(list, func(p settings.PriceCheck) check {
		return check{p.Plan, p.StripePrice, p.State, p.Amount, p.Currency, p.Interval, p.IntervalCount}
	})}, nil
}
