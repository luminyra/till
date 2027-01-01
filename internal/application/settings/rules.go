package settings

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

// Rules are what operators set for the till as a whole. What is nil follows the
// configuration file, also when that changes.
type Rules struct {
	// Currencies are those new payments may be made in; empty is any.
	Currencies *[]string
	// ReconcileAt is when the daily reconciliation runs, hh:mm in UTC, and
	// ReconcileDays of how many days before.
	ReconcileAt   *string
	ReconcileDays *int
	// Known are the currencies that new payments could be made in at some time,
	// some of which still are in the records.
	Known []string
	// Revision counts the changes, from 1. It is 0 before there are any.
	Revision   int64
	UpdateTime time.Time
	UpdatedBy  string
}

// Over returns the rules in force, with those of the configuration file where
// operators set none.
func (r Rules) Over(configured domain.Rules) domain.Rules {
	if r.Currencies != nil {
		configured.Currencies = *r.Currencies
	}
	if r.ReconcileAt != nil {
		configured.ReconcileAt = *r.ReconcileAt
	}
	if r.ReconcileDays != nil {
		configured.ReconcileDays = *r.ReconcileDays
	}
	return configured
}

// The kinds of a CurrencyUse.
const (
	UseProvider = "provider"
	UseTopUp    = "top_up"
	UsePlan     = "plan"
	UsePack     = "pack"
)

// CurrencyUse is something that sells in a currency, or takes payments in it
// alone. It is of an app, but for a provider.
type CurrencyUse struct {
	Currency, Kind, App, ID string
}

func (u CurrencyUse) String() string {
	switch u.Kind {
	case UseProvider:
		return u.Currency + " by " + Names[domain.Provider(u.ID)]
	case UseTopUp:
		return u.Currency + " by the top-ups of " + u.App
	}
	return u.Currency + " by the " + u.Kind + " " + u.ID + " of " + u.App
}

// CurrencyUses lists what sells in some currency now: plans and packs on sale,
// the top-ups of apps, and the providers that are on and take one alone.
func (e Everything) CurrencyUses() []CurrencyUse {
	out := []CurrencyUse{}
	for _, c := range e.Channels {
		if c.Enabled && domain.OnlyCNY(c.Provider) {
			out = append(out, CurrencyUse{domain.CNY, UseProvider, "", string(c.Provider)})
		}
	}
	for _, a := range e.Apps {
		for _, c := range a.TopUpCurrencies {
			out = append(out, CurrencyUse{c, UseTopUp, a.ID, ""})
		}
	}
	for _, p := range e.Plans {
		// A plan of the App Store alone has none.
		if p.OnSale && len(p.Prices) > 0 && p.Prices[0].Currency != "" {
			out = append(out, CurrencyUse{p.Prices[0].Currency, UsePlan, p.App, p.ID})
		}
	}
	for _, p := range e.Packs {
		if p.OnSale && len(p.Prices) > 0 {
			out = append(out, CurrencyUse{p.Prices[0].Currency, UsePack, p.App, p.ID})
		}
	}
	return out
}

// UpdateRules replaces the rules that were read at a revision, 0 when there were
// none.
type UpdateRules struct {
	Revision      int64
	Currencies    *[]string
	ReconcileAt   *string
	ReconcileDays *int
}

// UpdateRulesCommand is the command input for UpdateRules.
type UpdateRulesCommand struct {
	Operator
	UpdateRules
}

// Validate checks each rule by itself.
func (c UpdateRulesCommand) Validate() error {
	if c.Currencies != nil {
		if len(*c.Currencies) > domain.MaxCurrencies {
			return domain.InvalidField("currencies", fmt.Sprintf("There may be up to %d currencies. Without any, every one is taken.", domain.MaxCurrencies))
		}
		for _, x := range *c.Currencies {
			if !domain.ValidCurrency(strings.ToUpper(strings.TrimSpace(x))) {
				return domain.InvalidField("currencies", "A currency is three letters, such as USD.")
			}
		}
	}
	if c.ReconcileAt != nil && !domain.ValidClock(*c.ReconcileAt) {
		return domain.InvalidField("reconcile_at", "Enter a time of day in UTC, from 00:00 to 23:59.")
	}
	if n := c.ReconcileDays; n != nil && (*n < domain.MinReconcileDays || *n > domain.MaxReconcileDays) {
		return domain.InvalidField("reconcile_days", fmt.Sprintf("The days must be %d to %d.", domain.MinReconcileDays, domain.MaxReconcileDays))
	}
	return nil
}

// UpdateRules saves the rules of the till. A currency that something still sells
// in cannot be left out. What was begun in one that is goes on.
func (s *Service) UpdateRules(ctx context.Context, op Operator, c UpdateRules) error {
	_, err := s.commands().updateRules.Handle(ctx, UpdateRulesCommand{Operator: op, UpdateRules: c})
	return err
}

type updateRulesHandler struct{ s *Service }

func (h updateRulesHandler) Handle(ctx context.Context, c UpdateRulesCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		now := all.Rules
		if now.Revision != c.Revision {
			return nil, domain.ErrSettingsChanged
		}
		next := Rules{ReconcileAt: c.ReconcileAt, ReconcileDays: c.ReconcileDays, Revision: now.Revision + 1,
			UpdateTime: h.s.now(), UpdatedBy: c.Name}
		if c.Currencies != nil {
			list := make([]string, len(*c.Currencies))
			for i, x := range *c.Currencies {
				list[i] = strings.ToUpper(strings.TrimSpace(x))
			}
			list = distinct(list)
			next.Currencies = &list
		}
		before, after := now.Over(h.s.Defaults), next.Over(h.s.Defaults)
		if err := leavesOut(all.CurrencyUses(), before, after); err != nil {
			return nil, err
		}
		fields := differs(map[string]bool{
			"currencies": (now.Currencies == nil) != (next.Currencies == nil) ||
				now.Currencies != nil && !slices.Equal(*now.Currencies, *next.Currencies),
			"reconcile_at":   !same(now.ReconcileAt, next.ReconcileAt),
			"reconcile_days": !same(now.ReconcileDays, next.ReconcileDays),
		})
		if len(fields) == 0 {
			return nil, nil
		}
		next.Known = distinct(slices.Concat(now.Known, before.Currencies, after.Currencies))
		attrs := map[string]any{"fields": strings.Join(fields, ", ")}
		for _, f := range fields {
			// As it is in force from now on, and as it was.
			switch f {
			case "currencies":
				attrs[f], attrs["previous_"+f] = named(after.Currencies), named(before.Currencies)
			case "reconcile_at":
				attrs[f], attrs["previous_"+f] = after.ReconcileAt, before.ReconcileAt
			case "reconcile_days":
				attrs[f], attrs["previous_"+f] = after.ReconcileDays, before.ReconcileDays
			}
		}
		return func(ctx context.Context) error {
			if err := h.s.Store.SaveRules(ctx, next); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, Stream, ActionUpdateRules, ResourceRules, "", attrs)
		}, nil
	})
	return struct{}{}, err
}

// leavesOut fails when a currency that was taken is no more, while something
// sells in it. One that was not taken before either is no matter of the change.
func leavesOut(uses []CurrencyUse, before, after domain.Rules) error {
	const shown = 5
	var out []string
	more := 0
	for _, u := range uses {
		switch {
		case !before.Takes(u.Currency) || after.Takes(u.Currency):
		case len(out) == shown:
			more++
		default:
			out = append(out, u.String())
		}
	}
	if len(out) == 0 {
		return nil
	}
	list := strings.Join(out, "; ")
	if more > 0 {
		list += fmt.Sprintf("; and %d more", more)
	}
	return errs.Wrap(domain.Fail(domain.ErrInUse, "These currencies are still used: "+list+
		". Take the plans and packs off sale, remove the top-ups and turn the providers off first.", "currencies in use: %s", list),
		"", domain.Field.Attr("currencies"))
}

// takes fails when operators said that new payments are not made in a currency.
// A list that only the configuration file has does not count: what was sold
// beside it before stays as it is.
func (s *Service) takes(all Everything, field, c string) error {
	if r := all.Rules.Over(s.Defaults); all.Rules.Currencies != nil && !r.Takes(c) {
		return only(field, r)
	}
	return nil
}

func only(field string, r domain.Rules) error {
	return domain.InvalidField(field, "This till takes payments in "+strings.Join(r.Currencies, ", ")+" only.")
}

// opens fails when a provider is turned on that takes nothing but a currency in
// which new payments are not made.
func (s *Service) opens(all Everything, p domain.Provider) error {
	if !domain.OnlyCNY(p) {
		return nil
	}
	return s.takes(all, "enabled", domain.CNY)
}

func named(currencies []string) string {
	if len(currencies) == 0 {
		return "any"
	}
	return strings.Join(currencies, ", ")
}

func distinct(list []string) []string {
	slices.Sort(list)
	return slices.Compact(list)
}

func same[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
