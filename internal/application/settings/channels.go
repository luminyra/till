package settings

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/till/internal/domain"
)

// maxOverlap bounds how long a signing secret is taken after its rotation.
const maxOverlap = 7 * 24 * time.Hour

// SaveChannel replaces the settings of a provider with a new version, which is
// live at once, or sets the provider up.
type SaveChannel struct {
	Provider domain.Provider
	// Revision is that of the provider when it was read, 0 for one that is not
	// set up. When it has changed, it is domain.ErrSettingsChanged.
	Revision int64
	Enabled  bool
	// Plain are all settings that are no secret; an empty one is one not given.
	// Secrets are those that are new, and Keep names those that stay.
	stored.Change
	// Overlap is how long Stripe's signing secret of now is still taken when
	// there is a new one.
	Overlap time.Duration
	// Earlier is, for one that is not set up yet, a signing secret of Stripe's
	// from before, which is taken for another week.
	Earlier string
}

// The settings of Stripe that till sets itself.
const (
	signing      = "webhook_secret"
	signingOld   = "webhook_secret_old"
	signingUntil = "webhook_secret_old_until"
)

func (c SaveChannel) validate() error {
	size := 0
	for _, m := range []map[string]string{c.Plain, c.Secrets} {
		for name, value := range m {
			size += len(name) + len(value)
			if name == signingOld || name == signingUntil {
				return domain.InvalidField(name, "till keeps the earlier signing secret itself. Say how long with overlap_hours.")
			}
		}
	}
	switch {
	case size > maxValues:
		return domain.InvalidField("settings", "The settings are larger than 64 KiB.")
	case c.Overlap < 0 || c.Overlap > maxOverlap:
		return domain.InvalidField("overlap_hours", "The earlier signing secret can be taken for up to 7 days.")
	}
	return nil
}

// SaveChannel saves the settings of a provider, once the provider takes them.
func (s *Service) SaveChannel(ctx context.Context, op Operator, c SaveChannel) error {
	_, err := s.commands().saveChannel.Handle(ctx, SaveChannelCommand{Operator: op, SaveChannel: c})
	return err
}

type saveChannelHandler struct{ s *Service }

func (h saveChannelHandler) Handle(ctx context.Context, cmd SaveChannelCommand) (struct{}, error) {
	op, c := cmd.Operator, cmd.SaveChannel
	err := h.s.change(ctx, func(ctx context.Context, all Everything) (func(context.Context) error, error) {
		now, exists := all.Find(c.Provider)
		if now.Revision != c.Revision {
			return nil, domain.ErrSettingsChanged
		}
		if c.Enabled && !now.Enabled {
			if err := h.s.opens(all, c.Provider); err != nil {
				return nil, err
			}
		}
		next, err := h.s.apply(c, now)
		if err != nil {
			return nil, Public(err)
		}
		if exists && len(next.Changed) == 0 {
			if now.Enabled == c.Enabled {
				return nil, nil
			}
			return h.s.turn(op, now.Channel, c.Enabled), nil
		}
		values := maps.Clone(next.Plain)
		maps.Copy(values, next.Secrets)
		account, err := h.s.verify(ctx, c.Provider, values, all)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) error {
			ch := now.Channel
			if !exists {
				ch = Channel{Provider: c.Provider, CreateTime: h.s.now()}
			}
			return h.s.write(ctx, op, ch, c.Enabled, next, account, ActionSaveProvider, nil)
		}, nil
	})
	return struct{}{}, err
}

// apply returns the settings that c makes of those of now.
func (s *Service) apply(c SaveChannel, now Configured) (stored.Applied, error) {
	change := c.Change
	var earlier map[string]string
	if now.Version.Hints[signing] != "" {
		var err error
		if earlier, err = now.Version.Secrets(s.Secrets, now.Version.Binding()); err != nil && len(c.Keep) > 0 {
			return stored.Applied{}, &stored.Error{Setting: c.Keep[0], Message: "The stored secrets cannot be opened any more. Enter them again.", Err: err}
		}
	}
	// The signing secrets of an earlier rotation stay for their time.
	old := now.Version.Values
	plain, secrets, keep := maps.Clone(change.Plain), maps.Clone(change.Secrets), append([]string{}, change.Keep...)
	if plain == nil {
		plain = map[string]string{}
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	fresh := strings.TrimSpace(secrets[signing])
	moved := false
	sentTo := s.Providers.SentTo(c.Provider)
	for _, name := range sentTo {
		moved = moved || strings.TrimSpace(plain[name]) != old.Plain[name]
	}
	switch {
	case c.Earlier != "" && now.Revision == 0:
		secrets[signingOld], plain[signingUntil] = c.Earlier, s.now().Add(maxOverlap).Format(time.RFC3339)
	case earlier == nil || moved:
	case fresh != "" && fresh != earlier[signing]:
		if c.Overlap > 0 {
			secrets[signingOld], plain[signingUntil] = earlier[signing], s.now().Add(c.Overlap).Format(time.RFC3339)
		}
	case old.Plain[signingUntil] != "":
		if until, err := time.Parse(time.RFC3339, old.Plain[signingUntil]); err == nil && until.After(s.now()) {
			keep = append(keep, signingOld)
			plain[signingUntil] = old.Plain[signingUntil]
		}
	}
	return stored.Change{Plain: plain, Secrets: secrets, Keep: keep}.Apply(old, s.Secrets, now.Version.Binding(), s.Providers.Shape(c.Provider),
		func(string) []string { return sentTo })
}

// inStore returns the apps that are in the App Store.
func (e Everything) inStore() []AppStoreApp {
	var out []AppStoreApp
	for _, a := range e.Apps {
		if a.BundleID != "" {
			out = append(out, AppStoreApp{BundleID: a.BundleID, AppleID: a.AppleID})
		}
	}
	return out
}

// verify asks a provider whose account the settings are of.
func (s *Service) verify(ctx context.Context, of domain.Provider, values map[string]string, all Everything) (domain.ProviderAccount, error) {
	o, err := s.Providers.Open(of, values, all.inStore())
	if err != nil {
		return domain.ProviderAccount{}, Public(err)
	}
	a, err := o.Verify(ctx)
	if err == nil {
		if _, set := all.Find(of); !set {
			// Payments may be older than the settings in the database.
			return a, s.holds(ctx, o, a, all)
		}
		return a, nil
	}
	name := Names[of]
	refused := errors.Is(err, ErrProviderKeyRefused)
	final := errors.Is(err, ErrProviderRejected)
	switch {
	case errors.Is(err, ErrProviderNoApp):
		return a, domain.InvalidField("bundle_id", "Enter the bundle ID of an app first: Apple checks the key together with one.")
	case errors.Is(err, ErrProviderKeyMode):
		return a, domain.InvalidField("secret_key", "Stripe says that this key is of the other mode, test or live, than it looks.")
	case refused && of == domain.Stripe:
		return a, domain.InvalidField("secret_key", "Stripe does not take this key. A restricted key needs to read the account and the balance.")
	case refused && of == domain.Alipay:
		return a, domain.InvalidField("private_key", "Alipay does not take what is signed with this key. Check that the application ID is right, and that Alipay has the public key of this private key.")
	case refused && of == domain.WeChatPay:
		return a, domain.InvalidField("private_key", "WeChat Pay does not take what is signed with this key. Check the merchant ID and that the serial number is that of this key's certificate.")
	case errors.Is(err, ErrProviderUnsigned):
		return a, domain.InvalidField("public_key", "The answer is not signed with this key of Alipay's. Enter Alipay's public key, not the application's.")
	case refused || final:
		return a, domain.Fail(domain.ErrInvalid, name+" does not take these settings. Check the IDs and the keys.", "%s refused: %v", of, err)
	}
	return a, domain.Fail(domain.ErrProviderUnavailable, name+" could not be asked, or its answer could not be trusted, so nothing was saved. Check the address and the keys, or try again.", "%s: %v", of, err)
}

// holds fails when a provider does not know what is recorded with it under the
// account that it is about to be set up with: that is another one's then, and
// would be taken for test data, or for real.
func (s *Service) holds(ctx context.Context, o OpenedProvider, a domain.ProviderAccount, all Everything) error {
	p := o.Provider()
	samples, err := s.Store.Samples(ctx, p)
	if err != nil {
		return err
	}
	for _, x := range samples {
		app, _ := all.App(x.App)
		var ok bool
		switch {
		case p == domain.AppStore && app.BundleID == "":
			continue // nothing to ask with.
		case x.StripeCustomer != "":
			ok, err = o.HasCustomer(ctx, x.StripeCustomer)
		case x.StripeSubscription != "":
			ok, err = o.HasSubscription(ctx, x.StripeSubscription)
		case p == domain.Stripe:
			ok, err = o.HasPayment(ctx, "", x.StripePaymentIntent)
		case p == domain.AppStore:
			ok, err = o.HasPayment(ctx, app.BundleID, x.Trade)
		default:
			ok, err = o.HasPayment(ctx, "", x.ID)
		}
		if err != nil {
			return domain.Fail(domain.ErrProviderUnavailable, Names[p]+" could not be asked for a payment that till has, so nothing was saved. Try again.", "%s: %s: %v", p, x.ID, err)
		}
		if !ok {
			return domain.Fail(domain.ErrAccountInUse, "till has payments or customers that "+describe(a)+" does not know, such as "+x.ID+
				". They were made at another account, or in the other mode, test or live. Use the key that they were made with.", "%s does not have %s", p, x.ID)
		}
	}
	return nil
}

// Names are what the providers are called.
var Names = map[domain.Provider]string{
	domain.Stripe: "Stripe", domain.Alipay: "Alipay", domain.WeChatPay: "WeChat Pay", domain.AppStore: "The App Store",
}

// write stores settings that were verified as the next version of ch, in the
// transaction of ctx.
func (s *Service) write(ctx context.Context, op Operator, ch Channel, enabled bool, next stored.Applied, account domain.ProviderAccount, action string, more map[string]any) error {
	if err := s.bind(ctx, ch.Provider, account); err != nil {
		return err
	}
	attrs := map[string]any{"fields": strings.Join(next.Changed, ", "), "account": account.ID, "live": account.Live}
	maps.Copy(attrs, more)
	if ch.Enabled != enabled {
		attrs["enabled"] = enabled
	}
	ch.Latest++
	ch.Revision++
	ch.Live, ch.Enabled, ch.UpdateTime = ch.Latest, enabled, s.now()
	attrs["version"] = ch.Live
	if err := s.Store.SaveChannel(ctx, ch); err != nil {
		return err
	}
	v := Version{Provider: ch.Provider, Number: ch.Live, CreateTime: ch.UpdateTime, CreatedBy: op.Name}
	var err error
	if v.Values, err = stored.Seal(s.Secrets, v.Binding(), next.Plain, next.Secrets); err != nil {
		return err
	}
	if err := s.Store.AddChannelVersion(ctx, v); err != nil {
		return err
	}
	if err := s.Store.PruneChannelVersions(ctx, ch.Provider, KeepVersions); err != nil {
		return err
	}
	return s.record(ctx, op, Stream, action, ResourceProvider, string(ch.Provider), attrs)
}

// bind notes the account that a provider is set up with. An account that is
// used stays, and accounts where money moves do not go with those where none
// does: the credit that a test payment buys would be spent as if it were paid.
func (s *Service) bind(ctx context.Context, of domain.Provider, account domain.ProviderAccount) error {
	if err := s.Store.LockAccounts(ctx); err != nil {
		return err
	}
	accounts, err := s.Store.Accounts(ctx)
	if err != nil {
		return err
	}
	next := Account{Provider: of, ProviderAccount: account, BoundAt: s.now()}
	if !slices.ContainsFunc(accounts, func(a Account) bool { return a.Provider == of }) {
		// Payments may be older than the settings in the database.
		used, err := s.Store.ProvidersUsed(ctx)
		if err != nil {
			return err
		}
		next.Used = slices.Contains(used, of)
	}
	for _, a := range accounts {
		switch {
		case a.Provider == of && a.ID == account.ID && a.Live == account.Live && a.Simulated == account.Simulated:
			next.Used, next.BoundAt = a.Used, a.BoundAt
		case a.Provider == of && a.Used:
			return domain.Fail(domain.ErrAccountInUse, "Payments or subscriptions are recorded at "+describe(a.ProviderAccount)+", and these settings are of "+describe(account)+
				". Only the account before can refund, cancel and reconcile them. Use a key of that account, or start another till for the new one.",
				"%s moves from account %s to %s", of, a.ID, account.ID)
		}
	}
	if err := mixes(accounts, of, account); err != nil {
		return err
	}
	return s.Store.SaveAccount(ctx, next)
}

// mixes fails when an account where money moves would be beside one where none
// does, or the reverse.
func mixes(accounts []Account, of domain.Provider, account domain.ProviderAccount) error {
	for _, a := range accounts {
		if a.Provider != of && a.Live != account.Live {
			return domain.Fail(domain.ErrMixedModes, "These settings are of "+describe(account)+", and "+Names[a.Provider]+" is set up with "+describe(a.ProviderAccount)+
				". A till is either all test or all live, so that credit from test payments is never spent as if it were paid for.",
				"%s is live=%v, %s live=%v", of, account.Live, a.Provider, a.Live)
		}
	}
	return nil
}

func describe(a domain.ProviderAccount) string {
	kind := "the test account "
	switch {
	case a.Live:
		kind = "the live account "
	case a.Simulated:
		kind = "the simulated account "
	}
	return kind + a.ID
}

// turn returns what turns a provider on or off.
func (s *Service) turn(op Operator, ch Channel, on bool) func(context.Context) error {
	return func(ctx context.Context) error {
		ch.Enabled, ch.UpdateTime = on, s.now()
		ch.Revision++
		if err := s.Store.SaveChannel(ctx, ch); err != nil {
			return err
		}
		return s.record(ctx, op, Stream, ActionSwitchProvider, ResourceProvider, string(ch.Provider), map[string]any{"enabled": on, "version": ch.Live})
	}
}

// SwitchChannel has a provider take new payments or not. What was begun with it
// goes on.
func (s *Service) SwitchChannel(ctx context.Context, op Operator, p domain.Provider, on bool) error {
	_, err := s.commands().switchChannel.Handle(ctx, SwitchChannelCommand{Operator: op, Provider: p, Enabled: on})
	return err
}

type switchChannelHandler struct{ s *Service }

func (h switchChannelHandler) Handle(ctx context.Context, c SwitchChannelCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		now, ok := all.Find(c.Provider)
		if !ok {
			return nil, missing("provider", string(c.Provider))
		}
		if now.Enabled == c.Enabled {
			return nil, nil
		}
		if c.Enabled {
			if err := h.s.opens(all, c.Provider); err != nil {
				return nil, err
			}
		}
		return h.s.turn(c.Operator, now.Channel, c.Enabled), nil
	})
	return struct{}{}, err
}

// restoredOverlap is how long Stripe's signing secret of now is still taken after
// an earlier version with another one was restored.
const restoredOverlap = 24 * time.Hour

// restored returns the settings of an earlier version with Stripe's signing
// secret of now as the one before it, so that the events that Stripe goes on
// signing with it are taken for a while. ok is false for a version that signs
// alike, or goes to another server.
func (s *Service) restored(now Configured, v Version) (next stored.Applied, ok bool) {
	if now.Provider != domain.Stripe || now.Version.Plain["base_url"] != v.Plain["base_url"] {
		return next, false
	}
	have, err := now.Version.Secrets(s.Secrets, now.Version.Binding())
	then, err2 := v.Secrets(s.Secrets, v.Binding())
	if err != nil || err2 != nil || v.Plain == nil || have[signing] == "" || have[signing] == then[signing] {
		return next, false
	}
	next = stored.Applied{Plain: maps.Clone(v.Plain), Secrets: then, Changed: []string{signing}}
	next.Plain[signingUntil], next.Secrets[signingOld] = s.now().Add(restoredOverlap).Format(time.RFC3339), have[signing]
	return next, true
}

// RollbackChannel makes an earlier version of a provider's settings live again,
// if the provider still takes it. When that changes Stripe's signing secret, the
// one of now is taken for another day, with a new version that has both.
func (s *Service) RollbackChannel(ctx context.Context, op Operator, p domain.Provider, version int) error {
	_, err := s.commands().rollbackChannel.Handle(ctx, RollbackChannelCommand{Operator: op, Provider: p, Version: version})
	return err
}

type rollbackChannelHandler struct{ s *Service }

func (h rollbackChannelHandler) Handle(ctx context.Context, c RollbackChannelCommand) (struct{}, error) {
	err := h.s.change(ctx, func(ctx context.Context, all Everything) (func(context.Context) error, error) {
		now, ok := all.Find(c.Provider)
		if !ok {
			return nil, missing("provider", string(c.Provider))
		}
		if now.Live == c.Version {
			return nil, nil
		}
		v, err := h.s.Store.ChannelVersion(ctx, c.Provider, c.Version)
		if err != nil {
			return nil, err
		}
		values, err := v.Open(h.s.Secrets, v.Binding())
		if err != nil {
			return nil, domain.InvalidField("version", "The secrets of this version cannot be opened with till's key any more. Save the settings with new ones.")
		}
		account, err := h.s.verify(ctx, c.Provider, values, all)
		if err != nil {
			return nil, err
		}
		if next, ok := h.s.restored(now, v); ok {
			return func(ctx context.Context) error {
				return h.s.write(ctx, c.Operator, now.Channel, now.Enabled, next, account, ActionRollbackProvider, map[string]any{"restored": c.Version, "previous": now.Live})
			}, nil
		}
		return func(ctx context.Context) error {
			if err := h.s.bind(ctx, c.Provider, account); err != nil {
				return err
			}
			ch, from := now.Channel, now.Live
			ch.Live, ch.UpdateTime = c.Version, h.s.now()
			ch.Revision++
			if err := h.s.Store.SaveChannel(ctx, ch); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, Stream, ActionRollbackProvider, ResourceProvider, string(c.Provider), map[string]any{"version": c.Version, "previous": from, "account": account.ID})
		}, nil
	})
	return struct{}{}, err
}

// DeleteChannel deletes the settings of a provider that nothing was recorded
// with.
func (s *Service) DeleteChannel(ctx context.Context, op Operator, p domain.Provider) error {
	_, err := s.commands().deleteChannel.Handle(ctx, DeleteChannelCommand{Operator: op, Provider: p})
	return err
}

type deleteChannelHandler struct{ s *Service }

func (h deleteChannelHandler) Handle(ctx context.Context, c DeleteChannelCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		now, ok := all.Find(c.Provider)
		if !ok {
			return nil, missing("provider", string(c.Provider))
		}
		return func(ctx context.Context) error {
			if err := h.s.Store.LockAccounts(ctx); err != nil {
				return err
			}
			accounts, err := h.s.Store.Accounts(ctx)
			if err != nil {
				return err
			}
			for _, a := range accounts {
				if a.Provider == c.Provider && a.Used {
					return domain.Fail(domain.ErrInUse, "Payments or subscriptions are recorded with "+Names[c.Provider]+", which their refunds and renewals need. Turn it off instead.", "%s is used", c.Provider)
				}
			}
			if err := h.s.Store.DeleteChannel(ctx, c.Provider); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, Stream, ActionDeleteProvider, ResourceProvider, string(c.Provider), map[string]any{"version": now.Live})
		}, nil
	})
	return struct{}{}, err
}
