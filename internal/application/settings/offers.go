package settings

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/luminyra/till/internal/domain"
)

var productPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)

// Offer is what a plan and a pack have in common. What somebody bought does not
// change: another amount, price or product is a new version, for who buys from
// then on.
type Offer struct {
	App, ID string
	// Revision is that of the plan or pack when it was read, 0 for a new one.
	Revision int64
	Name     string
	// UserSelectable lets users buy it themselves.
	UserSelectable bool
	// OnSale says that it can be bought.
	OnSale bool
	// AppStoreProducts sell it in the App Store, at Apple's price.
	AppStoreProducts []string
}

func (o *Offer) check(all Everything, kind string) error {
	a, err := all.App(o.App)
	if err != nil {
		return err
	}
	o.Name = strings.TrimSpace(o.Name)
	products := make([]string, 0, len(o.AppStoreProducts))
	for _, p := range o.AppStoreProducts {
		if p = strings.TrimSpace(p); p != "" && !slices.Contains(products, p) {
			products = append(products, p)
		}
	}
	slices.Sort(products)
	o.AppStoreProducts = products
	switch {
	case !domain.ValidPlanID(o.ID):
		return domain.InvalidField("id", "An ID is 1 to 64 letters, digits, dots, hyphens and underscores.")
	case len(o.Name) > 200:
		return domain.InvalidField("name", "The name is longer than 200 bytes.")
	case len(products) > 0 && a.BundleID == "":
		return domain.InvalidField("app_store_products", "Enter the app's bundle ID in its settings first.")
	case len(products) > 0 && kind == "plan" && a.SubscriptionGroup == "":
		return domain.InvalidField("app_store_products", "Enter the app's subscription group in its settings first.")
	}
	for _, p := range products {
		if !productPattern.MatchString(p) {
			return domain.InvalidField("app_store_products", p+" is no product ID of App Store Connect.")
		}
		if other := all.seller(o.App, kind, o.ID, p); other != "" {
			return domain.InvalidField("app_store_products", "The product "+p+" sells, or once sold, "+other+". A product sells one thing, so that a purchase is told by it.")
		}
	}
	return nil
}

// seller returns what else of an app a product sells or sold.
func (e Everything) seller(app, kind, id, product string) string {
	for _, p := range e.Plans {
		if p.App == app && (kind != "plan" || p.ID != id) &&
			slices.ContainsFunc(p.Prices, func(x PlanPrice) bool { return slices.Contains(x.AppStoreProducts, product) }) {
			return "the plan " + p.ID
		}
	}
	for _, p := range e.Packs {
		if p.App == app && (kind != "pack" || p.ID != id) &&
			slices.ContainsFunc(p.Prices, func(x PackPrice) bool { return slices.Contains(x.AppStoreProducts, product) }) {
			return "the pack " + p.ID
		}
	}
	return ""
}

// SavePlan is a plan as it should be from now on.
type SavePlan struct {
	Offer
	TrialDays int
	// StripePrice is the recurring price at Stripe that new subscriptions are
	// billed; empty for a prepaid plan and one of the App Store alone.
	StripePrice string
	// Amount, in Currency's smallest unit, is what a prepaid plan costs for every
	// IntervalCount Intervals, paid with Alipay or WeChat Pay.
	Amount        int64
	Currency      string
	Interval      domain.Interval
	IntervalCount int
}

// own reports whether the plan has a price of its own.
func (c SavePlan) own() bool { return c.Amount != 0 }

// checkOwn checks and completes the price of a prepaid plan.
func (c *SavePlan) checkOwn() error {
	c.Currency = strings.ToUpper(strings.TrimSpace(cmp.Or(c.Currency, domain.CNY)))
	c.IntervalCount = cmp.Or(c.IntervalCount, 1)
	// A period is three years at most.
	most := map[domain.Interval]int{domain.Day: 1095, domain.Week: 156, domain.Month: 36, domain.Year: 3}[c.Interval]
	switch {
	case c.StripePrice != "":
		return domain.InvalidField("amount", "A plan has a price of Stripe or one of its own, not both.")
	case c.Amount < 0 || c.Amount > 99_999_999:
		return domain.InvalidField("amount", "The price must be from 1 to 99999999 in the currency's smallest unit.")
	case c.Currency != domain.CNY:
		return domain.InvalidField("currency", "A plan's own price is paid with Alipay or WeChat Pay, which take CNY only.")
	case most == 0:
		return domain.InvalidField("interval", "The interval is day, week, month or year.")
	case c.IntervalCount < 0 || c.IntervalCount > most:
		return domain.InvalidField("interval_count", "A period is three years at most.")
	}
	return nil
}

// SavePlan makes or changes a plan. Another price is for new subscriptions:
// those there are go on with theirs.
func (s *Service) SavePlan(ctx context.Context, op Operator, c SavePlan) error {
	_, err := s.commands().savePlan.Handle(ctx, SavePlanCommand{Operator: op, SavePlan: c})
	return err
}

type savePlanHandler struct{ s *Service }

func (h savePlanHandler) Handle(ctx context.Context, cmd SavePlanCommand) (struct{}, error) {
	err := h.s.change(ctx, func(ctx context.Context, all Everything) (func(context.Context) error, error) {
		return h.s.planPlan(ctx, cmd.Operator, cmd.SavePlan, all)
	})
	return struct{}{}, err
}

func (s *Service) planPlan(ctx context.Context, op Operator, c SavePlan, all Everything) (func(context.Context) error, error) {
	if err := c.check(all, "plan"); err != nil {
		return nil, err
	}
	c.StripePrice = strings.TrimSpace(c.StripePrice)
	if c.own() {
		if err := c.checkOwn(); err != nil {
			return nil, err
		}
	} else {
		c.Currency, c.Interval, c.IntervalCount = "", "", 0
	}
	switch {
	case c.TrialDays < 0 || c.TrialDays > 730:
		return nil, domain.InvalidField("trial_days", "A trial is 0 to 730 days.")
	case c.StripePrice == "" && !c.own() && len(c.AppStoreProducts) == 0:
		return nil, domain.InvalidField("stripe_price", "Enter a price of Stripe, a price of the plan's own, or products of the App Store.")
	case c.StripePrice != "" && !strings.HasPrefix(c.StripePrice, "price_"):
		return nil, domain.InvalidField("stripe_price", "Enter the ID of a price at Stripe, which starts with price_.")
	}
	now, err := all.Plan(c.App, c.ID)
	exists := err == nil
	if now.Revision != c.Revision {
		return nil, domain.ErrSettingsChanged
	}
	var last PlanPrice
	if exists {
		last = now.Prices[0]
	}
	// The price of its own that it had.
	var own PlanPrice
	if last.StripePrice == "" {
		own = last
	}
	repriced := !exists || last.Err != nil || last.StripePrice != c.StripePrice || !slices.Equal(last.AppStoreProducts, c.AppStoreProducts) ||
		own.Amount != c.Amount || own.Currency != c.Currency || own.Interval != c.Interval || own.IntervalCount != c.IntervalCount
	next := PlanPrice{Version: last.Version + 1, StripePrice: c.StripePrice, Amount: c.Amount, Currency: c.Currency, Interval: c.Interval,
		IntervalCount: c.IntervalCount, AppStoreProducts: c.AppStoreProducts, CreateTime: s.now(), CreatedBy: op.Name}
	if repriced && c.StripePrice != "" {
		for _, p := range all.Plans {
			if p.App == c.App && p.ID != c.ID && slices.ContainsFunc(p.Prices, func(x PlanPrice) bool { return x.StripePrice == c.StripePrice }) {
				return nil, domain.InvalidField("stripe_price", "The plan "+p.ID+" has, or once had, this price. A price is of one plan, so that a subscription is told by it.")
			}
		}
		price, err := s.price(ctx, all, c.StripePrice)
		if err != nil {
			return nil, err
		}
		next.Amount, next.Currency = price.UnitAmount, strings.ToUpper(price.Currency)
		next.Interval, next.IntervalCount = price.Interval, price.IntervalCount
	}
	if currency := cmp.Or(next.Currency, last.Currency); c.OnSale && c.StripePrice != "" && (repriced || !now.OnSale) {
		if err := s.takes(all, "stripe_price", currency); err != nil {
			return nil, err
		}
	}
	if c.OnSale && c.own() && (repriced || !now.OnSale) {
		if err := s.currency(all, "currency", c.Currency); err != nil {
			return nil, err
		}
	}
	fields := differs(map[string]bool{
		"name": now.Name != c.Name, "trial_days": now.TrialDays != c.TrialDays, "user_selectable": now.UserSelectable != c.UserSelectable,
		"on_sale": now.OnSale != c.OnSale, "stripe_price": last.StripePrice != c.StripePrice,
		"amount": own.Amount != c.Amount, "currency": own.Currency != c.Currency, "interval": own.Interval != c.Interval, "interval_count": own.IntervalCount != c.IntervalCount,
		"app_store_products": last.Err != nil || !slices.Equal(last.AppStoreProducts, c.AppStoreProducts),
	})
	if exists && len(fields) == 0 {
		return nil, nil
	}
	p := Plan{App: c.App, ID: c.ID, Name: c.Name, TrialDays: c.TrialDays, UserSelectable: c.UserSelectable, OnSale: c.OnSale,
		Revision: now.Revision + 1, CreateTime: now.CreateTime, UpdateTime: s.now()}
	if !exists {
		p.CreateTime = p.UpdateTime
	}
	attrs := map[string]any{"fields": strings.Join(fields, ", "), "on_sale": p.OnSale}
	if repriced {
		attrs["version"], attrs["stripe_price"] = next.Version, next.StripePrice
		if c.own() {
			attrs["amount"], attrs["currency"] = next.Amount, next.Currency
		}
	}
	return func(ctx context.Context) error {
		if err := s.Store.SavePlan(ctx, p); err != nil {
			return err
		}
		if repriced {
			if err := s.Store.AddPlanPrice(ctx, p.App, p.ID, next); err != nil {
				return err
			}
		}
		return s.record(ctx, op, p.App, ActionSavePlan, ResourcePlan, p.App+"/"+p.ID, attrs)
	}, nil
}

// stripeProvider returns the opened Stripe provider that is set up.
func (s *Service) stripeProvider(all Everything) (OpenedProvider, error) {
	ch, ok := all.Find(domain.Stripe)
	if !ok {
		return nil, domain.InvalidField("stripe_price", "Set up Stripe first.")
	}
	values, err := ch.Version.Open(s.Secrets, ch.Version.Binding())
	if err != nil {
		return nil, domain.InvalidField("stripe_price", "Stripe's stored keys cannot be opened any more. Enter them again first.")
	}
	o, err := s.Providers.Open(domain.Stripe, values, nil)
	if err != nil {
		return nil, Public(err)
	}
	return o, nil
}

// price reads a price that a plan can bill.
func (s *Service) price(ctx context.Context, all Everything, id string) (StripePrice, error) {
	client, err := s.stripeProvider(all)
	if err != nil {
		return StripePrice{}, err
	}
	p, err := client.StripePrice(ctx, id)
	switch {
	case errors.Is(err, ErrPriceNotFound):
		return p, domain.InvalidField("stripe_price", "The Stripe account has no such price.")
	case err != nil:
		return p, domain.Fail(domain.ErrStripeUnavailable, "Stripe could not be asked about the price. Try again.", "price %s: %v", id, err)
	case !p.Recurring:
		return p, domain.InvalidField("stripe_price", "The price is charged once. A plan needs a recurring one.")
	case !p.Active:
		return p, domain.InvalidField("stripe_price", "The price is archived at Stripe.")
	case p.UnitAmount <= 0:
		return p, domain.InvalidField("stripe_price", "The price has no fixed amount.")
	}
	return p, nil
}

// The outcomes of a comparison of a plan with Stripe.
const (
	PriceOK       = "ok"
	PriceMissing  = "missing"
	PriceArchived = "archived"
	PriceDiffers  = "differs"
	PriceUnknown  = "unknown"
)

// PriceCheck is what Stripe says of the price of a plan now.
type PriceCheck struct {
	Plan, StripePrice, State string
	// The rest is what Stripe says, if it has the price.
	Amount        int64
	Currency      string
	Interval      domain.Interval
	IntervalCount int
}

// SavePack is a pack as it should be from now on.
type SavePack struct {
	Offer
	// Amount is the price, in Currency's smallest unit, and Credit what the pack
	// credits in CreditCurrency, Currency when empty.
	Amount         int64
	Currency       string
	Credit         int64
	CreditCurrency string
}

// SavePack makes or changes a pack.
func (s *Service) SavePack(ctx context.Context, op Operator, c SavePack) error {
	_, err := s.commands().savePack.Handle(ctx, SavePackCommand{Operator: op, SavePack: c})
	return err
}

type savePackHandler struct{ s *Service }

func (h savePackHandler) Handle(ctx context.Context, cmd SavePackCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		return h.s.planPack(cmd.Operator, cmd.SavePack, all)
	})
	return struct{}{}, err
}

func (s *Service) planPack(op Operator, c SavePack, all Everything) (func(context.Context) error, error) {
	if err := c.check(all, "pack"); err != nil {
		return nil, err
	}
	c.Currency = strings.ToUpper(strings.TrimSpace(c.Currency))
	c.CreditCurrency = strings.ToUpper(strings.TrimSpace(cmp.Or(c.CreditCurrency, c.Currency)))
	if c.OnSale {
		if err := s.currency(all, "currency", c.Currency); err != nil {
			return nil, err
		}
	}
	switch {
	case !domain.ValidCurrency(c.Currency):
		return nil, domain.InvalidField("currency", "A currency is three letters, such as USD.")
	case c.Amount <= 0 || c.Amount > 99_999_999:
		return nil, domain.InvalidField("amount", "The price must be from 1 to 99999999 in the currency's smallest unit.")
	case c.Credit <= 0 || c.Credit > domain.MaxPackCredit:
		return nil, domain.InvalidField("credit", "The credit must be from 1 to 1000000000.")
	case !domain.ValidCurrency(c.CreditCurrency):
		return nil, domain.InvalidField("credit_currency", "What is credited is named by three letters, such as USD or PTS.")
	}
	now, err := all.Pack(c.App, c.ID)
	exists := err == nil
	if now.Revision != c.Revision {
		return nil, domain.ErrSettingsChanged
	}
	var last PackPrice
	if exists {
		last = now.Prices[0]
	}
	next := PackPrice{Version: last.Version + 1, Amount: c.Amount, Currency: c.Currency, Credit: c.Credit, CreditCurrency: c.CreditCurrency,
		AppStoreProducts: c.AppStoreProducts, CreateTime: s.now(), CreatedBy: op.Name}
	priced := map[string]bool{
		"amount": last.Amount != c.Amount, "currency": last.Currency != c.Currency, "credit": last.Credit != c.Credit,
		"credit_currency": last.CreditCurrency != c.CreditCurrency, "app_store_products": last.Err != nil || !slices.Equal(last.AppStoreProducts, c.AppStoreProducts),
	}
	fields := differs(priced)
	repriced := !exists || len(fields) > 0
	fields = append(fields, differs(map[string]bool{"name": now.Name != c.Name, "user_selectable": now.UserSelectable != c.UserSelectable, "on_sale": now.OnSale != c.OnSale})...)
	if exists && len(fields) == 0 {
		return nil, nil
	}
	p := Pack{App: c.App, ID: c.ID, Name: c.Name, UserSelectable: c.UserSelectable, OnSale: c.OnSale,
		Revision: now.Revision + 1, CreateTime: now.CreateTime, UpdateTime: s.now()}
	if !exists {
		p.CreateTime = p.UpdateTime
	}
	attrs := map[string]any{"fields": strings.Join(fields, ", "), "on_sale": p.OnSale}
	if repriced {
		attrs["version"], attrs["amount"], attrs["currency"] = next.Version, next.Amount, next.Currency
		attrs["credit"], attrs["credit_currency"] = next.Credit, next.CreditCurrency
	}
	return func(ctx context.Context) error {
		if err := s.Store.SavePack(ctx, p); err != nil {
			return err
		}
		if repriced {
			if err := s.Store.AddPackPrice(ctx, p.App, p.ID, next); err != nil {
				return err
			}
		}
		return s.record(ctx, op, p.App, ActionSavePack, ResourcePack, p.App+"/"+p.ID, attrs)
	}, nil
}

// errSold is the refusal to delete what somebody bought.
func errSold(what string) error {
	return domain.Fail(domain.ErrInUse, "Customers bought this "+what+", and their records name it. Take it off sale instead.", "%s was sold", what)
}

// DeletePlan deletes a plan that nobody subscribed to.
func (s *Service) DeletePlan(ctx context.Context, op Operator, app, id string) error {
	_, err := s.commands().deletePlan.Handle(ctx, DeletePlanCommand{Operator: op, App: app, PlanID: id})
	return err
}

type deletePlanHandler struct{ s *Service }

func (h deletePlanHandler) Handle(ctx context.Context, c DeletePlanCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		if _, err := all.Plan(c.App, c.PlanID); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error {
			used, err := h.s.Store.PlanUsed(ctx, c.App, c.PlanID)
			if err == nil && used {
				err = errSold("plan")
			}
			if err != nil {
				return err
			}
			if err := h.s.Store.DeletePlan(ctx, c.App, c.PlanID); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, c.App, ActionDeletePlan, ResourcePlan, c.App+"/"+c.PlanID, nil)
		}, nil
	})
	return struct{}{}, err
}

// DeletePack deletes a pack that nobody bought.
func (s *Service) DeletePack(ctx context.Context, op Operator, app, id string) error {
	_, err := s.commands().deletePack.Handle(ctx, DeletePackCommand{Operator: op, App: app, PackID: id})
	return err
}

type deletePackHandler struct{ s *Service }

func (h deletePackHandler) Handle(ctx context.Context, c DeletePackCommand) (struct{}, error) {
	err := h.s.change(ctx, func(_ context.Context, all Everything) (func(context.Context) error, error) {
		if _, err := all.Pack(c.App, c.PackID); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error {
			used, err := h.s.Store.PackUsed(ctx, c.App, c.PackID)
			if err == nil && used {
				err = errSold("pack")
			}
			if err != nil {
				return err
			}
			if err := h.s.Store.DeletePack(ctx, c.App, c.PackID); err != nil {
				return err
			}
			return h.s.record(ctx, c.Operator, c.App, ActionDeletePack, ResourcePack, c.App+"/"+c.PackID, nil)
		}, nil
	})
	return struct{}{}, err
}
