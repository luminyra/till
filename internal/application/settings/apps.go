package settings

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/domain"
)

// KeyPrefix starts every till key, so that a key is told from a token.
const KeyPrefix = "till_sk_"

// MinKeySize is the least length of a till key: the prefix and the 26
// characters of crypto/rand.Text, 128 bits.
const MinKeySize = len(KeyPrefix) + 26

var (
	appID         = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	bundlePattern = regexp.MustCompile(`^[A-Za-z0-9.-]{1,155}$`)
	groupPattern  = regexp.MustCompile(`^[0-9]{1,32}$`)
)

// Digest returns what is kept of a key: its SHA-256, in hex. A key is random
// and long, so that nobody finds it from that.
func Digest(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// CreateApp adds an app of ward to those that till serves.
func (s *Service) CreateApp(ctx context.Context, op Operator, id string) error {
	_, err := s.commands().createApp.Handle(ctx, CreateAppCommand{Operator: op, App: id})
	return err
}

type createAppHandler struct{ s *Service }

func (h createAppHandler) Handle(ctx context.Context, c CreateAppCommand) (struct{}, error) {
	err := h.s.change(ctx, func(ctx context.Context, all Everything) (func(context.Context) error, error) {
		a, err := h.s.newApp(all, c.App)
		if err != nil {
			return nil, err
		}
		if h.s.Ward != nil {
			has, err := h.s.Ward.Has(ctx, c.App)
			if err != nil {
				return nil, domain.Fail(domain.ErrWardUnavailable, "", "app %s: %v", c.App, err)
			}
			if !has {
				return nil, domain.InvalidField("app_id", "ward has no app with this ID.")
			}
		}
		return func(ctx context.Context) error { return h.s.addApp(ctx, c.Operator, a) }, nil
	})
	return struct{}{}, err
}

// ValidAppID reports whether id may name an app served by till.
func ValidAppID(id string) bool { return appID.MatchString(id) }

func (s *Service) newApp(all Everything, id string) (App, error) {
	switch {
	case !ValidAppID(id):
		return App{}, domain.InvalidField("app_id", "Give the app's ID at ward: up to 64 letters, digits, dots, hyphens and underscores.")
	case id == s.ConsoleApp:
		return App{}, domain.InvalidField("app_id", "Operators of till sign in to this app, so till cannot serve it: its backend could make its users operators.")
	}
	if _, err := all.App(id); err == nil {
		return App{}, domain.InvalidField("app_id", "till serves this app already.")
	}
	now := s.now()
	return App{ID: id, Enabled: true, Revision: 1, CreateTime: now, UpdateTime: now}, nil
}

func (s *Service) addApp(ctx context.Context, op Operator, a App) error {
	if err := s.Store.SaveApp(ctx, a); err != nil {
		return err
	}
	return s.record(ctx, op, a.ID, ActionCreateApp, ResourceApp, a.ID, nil)
}

// UpdateApp replaces the settings of an app that was read at a revision.
type UpdateApp struct {
	App      string
	Revision int64
	Enabled  bool
	AppSettings
}

// UpdateApp saves the settings of an app.
func (s *Service) UpdateApp(ctx context.Context, op Operator, c UpdateApp) error {
	_, err := s.commands().updateApp.Handle(ctx, UpdateAppCommand{Operator: op, UpdateApp: c})
	return err
}

type updateAppHandler struct{ s *Service }

func (h updateAppHandler) Handle(ctx context.Context, cmd UpdateAppCommand) (struct{}, error) {
	op, c := cmd.Operator, cmd.UpdateApp
	err := h.s.change(ctx, func(ctx context.Context, all Everything) (func(context.Context) error, error) {
		a, err := all.App(c.App)
		if err != nil {
			return nil, err
		}
		if a.Revision != c.Revision {
			return nil, domain.ErrSettingsChanged
		}
		if a.Err != nil {
			// What may be shown of the secrets may have been lost too.
			if secrets, err := OpenApp(h.s.Secrets, a); err != nil {
				a.Secrets = stored.Values{}
			} else if err := h.s.seal(&a, secrets); err != nil {
				return nil, err
			}
		}
		next := c.AppSettings
		next.WebhookOldUntil = a.WebhookOldUntil
		if err := h.s.checkApp(ctx, &next, a, all); err != nil {
			return nil, err
		}
		fields := differs(map[string]bool{
			"enabled":            a.Enabled != c.Enabled,
			"providers":          !slices.Equal(a.Providers, next.Providers),
			"top_up":             !slices.Equal(a.TopUpCurrencies, next.TopUpCurrencies) || a.TopUpMin != next.TopUpMin || a.TopUpMax != next.TopUpMax,
			"bundle_id":          a.BundleID != next.BundleID,
			"apple_id":           a.AppleID != next.AppleID,
			"subscription_group": a.SubscriptionGroup != next.SubscriptionGroup,
			"webhook_enabled":    a.WebhookEnabled != next.WebhookEnabled,
			"webhook_url":        a.WebhookURL != next.WebhookURL,
			"webhook_types":      !slices.Equal(a.WebhookTypes, next.WebhookTypes),
		})
		if len(fields) == 0 && a.Err == nil {
			return nil, nil
		}
		a.Enabled, a.AppSettings = c.Enabled, next
		return h.s.saveApp(op, a, ActionUpdateApp, map[string]any{"fields": strings.Join(fields, ", "), "enabled": a.Enabled}), nil
	})
	return struct{}{}, err
}

// saveApp returns what writes a changed app.
func (s *Service) saveApp(op Operator, a App, action string, attrs map[string]any) func(context.Context) error {
	a.Revision++
	a.UpdateTime = s.now()
	return func(ctx context.Context) error {
		if err := s.Store.SaveApp(ctx, a); err != nil {
			return err
		}
		return s.record(ctx, op, a.ID, action, ResourceApp, a.ID, attrs)
	}
}

// checkApp checks the settings of app a and brings them into one form.
func (s *Service) checkApp(ctx context.Context, x *AppSettings, a App, all Everything) error {
	for i, c := range x.TopUpCurrencies {
		x.TopUpCurrencies[i] = strings.ToUpper(strings.TrimSpace(c))
		if err := s.currency("top_up_currencies", x.TopUpCurrencies[i]); err != nil {
			return err
		}
	}
	for _, list := range []*[]string{&x.TopUpCurrencies, &x.WebhookTypes} {
		slices.Sort(*list)
		*list = slices.Compact(*list)
	}
	slices.Sort(x.Providers)
	x.Providers = slices.Compact(x.Providers)
	for _, p := range x.Providers {
		if !slices.Contains(domain.Providers, p) {
			return domain.InvalidField("providers", "The providers are stripe, alipay, wechatpay and appstore.")
		}
	}
	x.WebhookURL = strings.TrimSpace(x.WebhookURL)
	switch {
	case x.TopUpMin < 0 || x.TopUpMax < 0 || x.TopUpMax > 0 && x.TopUpMax < x.TopUpMin:
		return domain.InvalidField("top_up_min", "The limits must not be negative, and the upper one not below the lower.")
	case x.BundleID == "" && (x.AppleID != 0 || x.SubscriptionGroup != ""):
		return domain.InvalidField("bundle_id", "Enter the bundle ID of the app in the App Store too.")
	case x.BundleID != "" && !bundlePattern.MatchString(x.BundleID):
		return domain.InvalidField("bundle_id", "Enter the app's bundle ID, such as com.example.shop.")
	case x.AppleID < 0:
		return domain.InvalidField("apple_id", "Enter the app's Apple ID, a number.")
	case x.SubscriptionGroup != "" && !groupPattern.MatchString(x.SubscriptionGroup):
		return domain.InvalidField("subscription_group", "Enter the ID of the subscription group, a number.")
	case x.WebhookURL != "" && !webhookURL(x.WebhookURL), x.WebhookEnabled && x.WebhookURL == "":
		return domain.InvalidField("webhook_url", "Enter an http or https address.")
	case x.WebhookEnabled && a.Secrets.Hints["webhook_secret"] == "":
		return domain.InvalidField("webhook_enabled", "Make a signing secret first: the receiver tells till's events by it.")
	}
	for _, pattern := range x.WebhookTypes {
		if !slices.ContainsFunc(event.Types, func(t event.Type) bool { return t.Matches(pattern) }) {
			return domain.InvalidField("webhook_types", "There is no event type "+pattern+".")
		}
	}
	return s.checkInStore(ctx, *x, a, all)
}

// checkInStore checks the app in the App Store.
func (s *Service) checkInStore(ctx context.Context, x AppSettings, a App, all Everything) error {
	if x.BundleID == a.BundleID && x.AppleID == a.AppleID && x.SubscriptionGroup == a.SubscriptionGroup {
		return nil
	}
	if a.BundleID != "" && x.BundleID != a.BundleID || a.SubscriptionGroup != "" && x.SubscriptionGroup != a.SubscriptionGroup {
		used, err := s.Store.AppStoreUsed(ctx, a.ID)
		if err != nil {
			return err
		}
		if used {
			return domain.InvalidField("bundle_id", "Purchases in the App Store are recorded with this bundle ID and subscription group. Their renewals and refunds are read by them, so they stay.")
		}
	}
	next := Everything{Channels: all.Channels}
	sells := false
	for _, b := range all.Apps {
		if b.ID == a.ID {
			b.AppSettings = x
		} else if x.BundleID != "" && b.BundleID == x.BundleID {
			return domain.InvalidField("bundle_id", "The app "+b.ID+" has this bundle ID.")
		}
		next.Apps = append(next.Apps, b)
	}
	for _, p := range all.Plans {
		sells = sells || p.App == a.ID && len(p.Prices) > 0 && len(p.Prices[0].AppStoreProducts) > 0
	}
	if sells && x.SubscriptionGroup == "" {
		return domain.InvalidField("subscription_group", "Plans of the app are sold in the App Store. Enter the subscription group of their products.")
	}
	ch, ok := all.Find(domain.AppStore)
	if !ok || x.BundleID == "" {
		return nil
	}
	// The key must be of this app too, and production needs its Apple ID.
	values, err := ch.Version.Open(s.Secrets, ch.Version.Binding())
	if err != nil {
		return nil // the App Store has a problem of its own, which the console shows.
	}
	only := next.inStore()[:0:0]
	for _, in := range next.inStore() {
		if in.BundleID == x.BundleID {
			only = append(only, in)
		}
	}
	o, err := s.Providers.Open(domain.AppStore, values, only)
	if err != nil {
		return domain.InvalidField("apple_id", "In production, the App Store needs the app's Apple ID, a number, too.")
	}
	if _, err := o.Verify(ctx); err != nil {
		return domain.Fail(domain.ErrInvalid, "The App Store does not take the key for this bundle ID, or could not be asked.", "app %s: %v", a.ID, err)
	}
	return nil
}

func webhookURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil && u.Fragment == ""
}

// currency checks a currency that payments are made in.
func (s *Service) currency(field, c string) error {
	switch {
	case !domain.ValidCurrency(c):
		return domain.InvalidField(field, "A currency is three letters, such as USD.")
	case len(s.Currencies) > 0 && !slices.Contains(s.Currencies, c):
		return domain.InvalidField(field, "This till takes payments in "+strings.Join(s.Currencies, ", ")+" only.")
	}
	return nil
}

// seal sets the secrets of an app.
func (s *Service) seal(a *App, secrets AppSecrets) error {
	_, values := stored.Flatten(secrets)
	sealed, err := stored.Seal(s.Secrets, AppBinding(a.ID), nil, values)
	a.Secrets = sealed
	return err
}

// errUnread keeps the settings of an app that cannot be read from being written
// over with none by a change of something else.
var errUnread = domain.Fail(domain.ErrInvalid, "The settings of this app cannot be read. Save them again first.", "the settings of the app are not readable")

// WardKeyPrefix starts the secret keys of ward's that only read. till needs no
// more, and any other could give a user of the app any role.
const WardKeyPrefix = "rk_"

// ValidateWardKey checks that key looks like a secret key of ward's that only
// reads.
func ValidateWardKey(key string) error {
	switch {
	case strings.HasPrefix(key, "sk_"):
		return domain.InvalidField("key", "This key can change users. Give one of the app's secret keys at ward that only reads, which starts with rk_.")
	case !strings.HasPrefix(key, WardKeyPrefix) || len(key) > 256 || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }):
		return domain.InvalidField("key", "Give one of the app's secret keys at ward that only read, which start with rk_.")
	}
	return nil
}

// SetWardKey sets the key with which till asks ward who was deleted, or removes
// it when key is empty.
func (s *Service) SetWardKey(ctx context.Context, op Operator, app, key string) error {
	_, err := s.commands().setWardKey.Handle(ctx, SetWardKeyCommand{Operator: op, App: app, Key: key})
	return err
}

type setWardKeyHandler struct{ s *Service }

func (h setWardKeyHandler) Handle(ctx context.Context, c SetWardKeyCommand) (struct{}, error) {
	key := strings.TrimSpace(c.Key)
	err := h.s.change(ctx, func(ctx context.Context, all Everything) (func(context.Context) error, error) {
		a, err := all.App(c.App)
		if err != nil {
			return nil, err
		}
		if a.Err != nil {
			return nil, errUnread
		}
		if key != "" {
			if err := h.s.CheckWardKey(ctx, c.App, key); err != nil {
				return nil, err
			}
		}
		// Secrets that cannot be opened any more are given up for the new one.
		secrets, _ := OpenApp(h.s.Secrets, a)
		secrets.WardKey = key
		if err := h.s.seal(&a, secrets); err != nil {
			return nil, err
		}
		return h.s.saveApp(c.Operator, a, ActionWardKey, map[string]any{"set": key != ""}), nil
	})
	return struct{}{}, err
}

// RotateWebhookSecret makes a new secret that signs the events of an app, and
// returns it: it is shown this once. The one before signs too for overlap. With
// a revision other than 0 it fails once the app has another, so that repeating
// a rotation whose answer was lost does not stop the secret still in use.
func (s *Service) RotateWebhookSecret(ctx context.Context, op Operator, app string, revision int64, overlap time.Duration) (string, error) {
	return s.commands().rotateWebhookSecret.Handle(ctx, RotateWebhookSecretCommand{Operator: op, App: app, Revision: revision, Overlap: overlap})
}

type rotateWebhookSecretHandler struct{ s *Service }

func (h rotateWebhookSecretHandler) Handle(ctx context.Context, c RotateWebhookSecretCommand) (string, error) {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw) // never fails.
	secret := "whsec_" + base64.StdEncoding.EncodeToString(raw)
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		a, err := all.App(c.App)
		if err != nil {
			return nil, err
		}
		if c.Revision != 0 && a.Revision != c.Revision {
			return nil, domain.ErrSettingsChanged
		}
		if a.Err != nil {
			return nil, errUnread
		}
		secrets, _ := OpenApp(h.s.Secrets, a)
		before := secrets.WebhookSecret
		secrets.WebhookSecret, secrets.WebhookSecretOld, a.WebhookOldUntil = secret, "", time.Time{}
		if before != "" && c.Overlap > 0 {
			secrets.WebhookSecretOld, a.WebhookOldUntil = before, h.s.now().Add(c.Overlap)
		}
		if err := h.s.seal(&a, secrets); err != nil {
			return nil, err
		}
		return h.s.saveApp(c.Operator, a, ActionWebhookSecret, map[string]any{"overlap_hours": int(c.Overlap / time.Hour)}), nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// OpenApp opens the secrets of an app, or fails with stored.ErrSealed.
func OpenApp(sealer stored.Sealer, a App) (AppSecrets, error) {
	var out AppSecrets
	values, err := a.Secrets.Secrets(sealer, AppBinding(a.ID))
	if err != nil {
		return out, err
	}
	return out, stored.Fill(&out, values)
}

// Endpoint returns where the events of an app go, signed with the secrets of
// now. It is hail.ErrNoEndpoint for an app without a webhook.
func (a App) Endpoint(secrets AppSecrets, now time.Time) (hail.Endpoint, error) {
	if !a.WebhookEnabled {
		return hail.Endpoint{}, hail.ErrNoEndpoint
	}
	list := []string{secrets.WebhookSecret}
	if secrets.WebhookSecretOld != "" && now.Before(a.WebhookOldUntil) {
		list = append(list, secrets.WebhookSecretOld)
	}
	ep := hail.Endpoint{URL: a.WebhookURL, Types: a.WebhookTypes}
	for _, x := range list {
		secret, err := hail.ParseSecret(x)
		if err != nil {
			return hail.Endpoint{}, err
		}
		ep.Secrets = append(ep.Secrets, secret)
	}
	return ep, nil
}

// DeleteApp deletes an app that has never been used, with its keys, plans and
// packs.
func (s *Service) DeleteApp(ctx context.Context, op Operator, id string) error {
	_, err := s.commands().deleteApp.Handle(ctx, DeleteAppCommand{Operator: op, App: id})
	return err
}

type deleteAppHandler struct{ s *Service }

func (h deleteAppHandler) Handle(ctx context.Context, c DeleteAppCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		if _, err := all.App(c.App); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error {
			used, err := h.s.Store.AppUsed(ctx, c.App)
			if err != nil {
				return err
			}
			if used {
				return domain.Fail(domain.ErrInUse, "till keeps payments, subscriptions or credit of the app's customers. Turn the app off instead.", "app %s is used", c.App)
			}
			if err := h.s.Store.DeleteApp(ctx, c.App); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, c.App, ActionDeleteApp, ResourceApp, c.App, nil)
		}, nil
	})
	return struct{}{}, err
}

// RetireApp turns off an app that ward deleted and deletes its keys, those of its
// backends and its own at ward, so that nothing is sold for it any more. What was
// paid, and how the app is set up, stays: the records of payments have to be kept,
// and what is still charged has to be ended with the plans that it was sold by. It
// returns since when the app is off, and false for one that till does not serve.
func (s *Service) RetireApp(ctx context.Context, op Operator, id string) (since time.Time, found bool, err error) {
	res, err := s.commands().retireApp.Handle(ctx, RetireAppCommand{Operator: op, App: id})
	return res.Since, res.Found, err
}

type retireAppHandler struct{ s *Service }

func (h retireAppHandler) Handle(ctx context.Context, c RetireAppCommand) (RetireAppResult, error) {
	var res RetireAppResult
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		a, err := all.App(c.App)
		if errors.Is(err, domain.ErrNotFound) {
			res.Found = false
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		res.Found, res.Since = true, a.UpdateTime
		var keys []Key
		for _, k := range all.Keys {
			if k.App == c.App {
				keys = append(keys, k)
			}
		}
		if !a.Enabled && len(keys) == 0 {
			return nil, nil
		}
		res.Since = h.s.now()
		return func(ctx context.Context) error {
			for _, k := range keys {
				if err := h.s.Store.DeleteKey(ctx, c.App, k.ID); err != nil {
					return err
				}
				if err := h.s.record(ctx, c.Operator, c.App, ActionRevokeKey, ResourceKey, k.ID, map[string]any{"name": k.Name}); err != nil {
					return err
				}
			}
			if err := h.s.Store.TurnOffApp(ctx, c.App, res.Since); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, c.App, ActionUpdateApp, ResourceApp, c.App, map[string]any{"fields": "enabled", "enabled": false})
		}, nil
	})
	return res, err
}

// CreateKey makes a key for the backends of an app and returns it: it is shown
// this once.
func (s *Service) CreateKey(ctx context.Context, op Operator, app, name string) (Key, string, error) {
	res, err := s.commands().createKey.Handle(ctx, CreateKeyCommand{Operator: op, App: app, Name: name})
	return res.Key, res.Secret, err
}

type createKeyHandler struct{ s *Service }

func (h createKeyHandler) Handle(ctx context.Context, c CreateKeyCommand) (CreatedKey, error) {
	secret := KeyPrefix + rand.Text()
	k, err := h.s.newKey(c.Operator, c.App, c.Name, secret)
	if err != nil {
		return CreatedKey{}, err
	}
	err = h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		if _, err := all.App(c.App); err != nil {
			return nil, err
		}
		n := 0
		for _, k := range all.Keys {
			if k.App == c.App {
				n++
			}
		}
		if n >= MaxKeys {
			return nil, domain.InvalidField("name", "The app has 20 keys already. Revoke one that is no longer used.")
		}
		return func(ctx context.Context) error { return h.s.addKey(ctx, c.Operator, k) }, nil
	})
	if err != nil {
		return CreatedKey{}, err
	}
	return CreatedKey{Key: k, Secret: secret}, nil
}

func (s *Service) newKey(op Operator, app, name, secret string) (Key, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return Key{}, domain.InvalidField("name", "Give the key a name of up to 64 characters, such as what uses it.")
	}
	return Key{ID: uuid.NewV7().String(), App: app, Name: name, Digest: Digest(secret), Hint: stored.Hint(secret), CreateTime: s.now(), CreatedBy: op.Name}, nil
}

func (s *Service) addKey(ctx context.Context, op Operator, k Key) error {
	if err := s.Store.AddKey(ctx, k); err != nil {
		return err
	}
	return s.record(ctx, op, k.App, ActionCreateKey, ResourceKey, k.ID, map[string]any{"name": k.Name})
}

// RevokeKey deletes a key, with which nobody can call till from then on.
func (s *Service) RevokeKey(ctx context.Context, op Operator, app, id string) error {
	_, err := s.commands().revokeKey.Handle(ctx, RevokeKeyCommand{Operator: op, App: app, KeyID: id})
	return err
}

type revokeKeyHandler struct{ s *Service }

func (h revokeKeyHandler) Handle(ctx context.Context, c RevokeKeyCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		i := slices.IndexFunc(all.Keys, func(k Key) bool { return k.App == c.App && k.ID == c.KeyID })
		if i < 0 {
			return nil, missing("key", c.KeyID)
		}
		name := all.Keys[i].Name
		return func(ctx context.Context) error {
			if err := h.s.Store.DeleteKey(ctx, c.App, c.KeyID); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, c.App, ActionRevokeKey, ResourceKey, c.KeyID, map[string]any{"name": name})
		}, nil
	})
	return struct{}{}, err
}

// Empty reports whether nothing was set up.
func (e Everything) Empty() bool {
	return len(e.Channels) == 0 && len(e.Apps) == 0
}
