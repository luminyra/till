package payments

import (
	"cmp"
	"context"
	"slices"

	"github.com/luminyra/till/internal/domain"
)

// Packs returns the credit packs of the caller's app, those users may buy
// when the caller is a user, and the flows this till takes.
func (s *Service) Packs(ctx context.Context, c Caller) ([]domain.Pack, []domain.Flow) {
	ctx = s.pin(ctx)
	var packs []domain.Pack
	for _, p := range s.use(ctx).Apps[c.App].Packs {
		if !p.Retired && (c.Backend || p.UserSelectable) {
			packs = append(packs, p)
		}
	}
	var flows []domain.Flow
	for _, f := range domain.Flows {
		if s.available(ctx, c.App, f) == nil {
			flows = append(flows, f)
		}
	}
	return packs, flows
}

// samePack fills a request that was made before, and may name a pack that has
// changed since, in from the payment that it made.
func samePack(r *domain.PaymentRequest, p domain.Payment) {
	r.Purpose = cmp.Or(r.Purpose, p.Purpose)
	r.Amount = cmp.Or(r.Amount, p.Amount)
	r.Currency = cmp.Or(r.Currency, p.Currency)
	r.Description = cmp.Or(r.Description, p.Description)
	r.Credit, r.CreditCurrency = p.Credit, p.CreditCurrency
}

// applyPack fills a request that buys a pack in from the pack, and opens
// the accounts of its credit's currency.
func (s *Service) applyPack(ctx context.Context, c Caller, r *domain.PaymentRequest) error {
	packs := s.use(ctx).Apps[c.App].Packs
	i := slices.IndexFunc(packs, func(p domain.Pack) bool { return p.ID == r.Pack && !p.Retired })
	if i < 0 {
		return domain.Fail(domain.ErrNotFound, "No such pack.", "pack %q of %s", r.Pack, c.App)
	}
	p := packs[i]
	switch {
	case !c.Backend && !p.UserSelectable:
		return domain.Fail(domain.ErrForbidden, "Users may not buy this pack themselves.", "user bought pack %s", p.ID)
	case r.Purpose != "" && r.Purpose != domain.TopUp:
		return domain.Fail(domain.ErrInvalid, "A pack is bought with a top-up.", "pack bought with purpose %s", r.Purpose)
	case r.Amount != 0 && r.Amount != p.Amount, r.Currency != "" && r.Currency != p.Currency:
		return domain.Fail(domain.ErrInvalid, "amount and currency, when set, must be the pack's.", "pack %s for %d %s", p.ID, r.Amount, r.Currency)
	}
	r.Purpose, r.Amount, r.Currency = domain.TopUp, p.Amount, p.Currency
	r.Credit, r.CreditCurrency = p.Credit, p.CreditCurrency
	if r.Description == "" {
		r.Description = p.Name
	}
	return s.openCurrency(ctx, p.CreditCurrency)
}
