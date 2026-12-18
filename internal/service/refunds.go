package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/luminyra/book"
	"github.com/luminyra/cask"
	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
)

// RefundRequest asks to return money of a payment.
type RefundRequest struct {
	PaymentID      string
	Amount         int64
	Reason         string
	IdempotencyKey string
}

// RefundPayment refunds all or part of a payment that succeeded, or returns
// the refund the idempotency key made. A top-up's refund takes the credit
// back first, and is refused when the customer has spent it.
func (s *Service) RefundPayment(ctx context.Context, c Caller, r RefundRequest) (domain.Refund, error) {
	if err := c.backendOnly("refund"); err != nil {
		return domain.Refund{}, err
	}
	switch {
	case !domain.ValidKey(r.IdempotencyKey):
		return domain.Refund{}, domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "refund key %q", r.IdempotencyKey)
	case r.Amount < 0:
		return domain.Refund{}, domain.Fail(domain.ErrInvalid, "amount must not be negative.", "refund of %d", r.Amount)
	case !slices.Contains(domain.RefundReasons, r.Reason):
		return domain.Refund{}, domain.Fail(domain.ErrInvalid, "reason must be duplicate, fraudulent, requested_by_customer or empty.", "reason %q", r.Reason)
	}
	p, err := s.Payment(ctx, c, r.PaymentID)
	if err != nil {
		return domain.Refund{}, err
	}
	if trades(p) {
		if _, err := s.channel(p); err != nil {
			return domain.Refund{}, err
		}
	} else if err := s.stripeOff(p); err != nil {
		return domain.Refund{}, err
	}
	if existing, err := s.store.RefundByKey(ctx, c.App, r.IdempotencyKey); err == nil {
		if existing.PaymentID != r.PaymentID || r.Amount != 0 && r.Amount != existing.Amount || r.Reason != existing.Reason {
			return domain.Refund{}, domain.Fail(domain.ErrConflict, "", "refund %s under key %s", existing.ID, r.IdempotencyKey)
		}
		if existing.Status == domain.RefundPending && existing.ProviderID() == "" {
			return s.submitRefund(ctx, existing)
		}
		return existing, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Refund{}, err
	}
	if err := s.openCurrency(ctx, p.Currency); err != nil {
		return domain.Refund{}, err
	}
	var rf domain.Refund
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		p, err := s.store.Payment(ctx, r.PaymentID, true)
		if err != nil {
			return err
		}
		refunds, err := s.store.Refunds(ctx, p.ID)
		if err != nil {
			return err
		}
		var pending, taken int64
		for _, other := range refunds {
			if other.Status == domain.RefundPending {
				pending += other.Amount
			}
			if other.Status == domain.RefundPending || other.Status == domain.RefundSucceeded {
				taken += other.Credit
			}
		}
		left := p.Refundable(pending)
		amount := cmp.Or(r.Amount, left)
		if amount <= 0 || amount > left {
			return domain.Fail(domain.ErrNotRefundable, "", "refund of %d from %s, %d left", amount, p.ID, left)
		}
		now := s.now()
		rf = domain.Refund{ID: domain.NewID("re_"), App: p.App, PaymentID: p.ID, Amount: amount, Currency: p.Currency,
			Status: domain.RefundPending, Reason: r.Reason, IdempotencyKey: r.IdempotencyKey, CreatedAt: now, UpdatedAt: now}
		if p.Purpose == domain.TopUp {
			// Hold the credit until the provider returns the money.
			credit, currency, to := amount, p.Currency, domain.BalanceAccount(p.Provider, p.Currency)
			if p.Pack != "" {
				credit, currency, to = domain.RefundCredit(p, amount, pending, taken), p.CreditCurrency, domain.Account("packs", p.CreditCurrency)
				rf.Credit = credit
			}
			if credit > 0 {
				err := s.holdRefundCredit(ctx, p, rf.ID, credit, currency, to)
				if errors.Is(err, book.ErrInsufficientFunds) {
					return domain.Fail(domain.ErrInsufficientCredit, "The customer has spent the credit this top-up bought.", "refund of top-up %s: %v", p.ID, err)
				}
				if err != nil {
					return err
				}
				s.pushBalance(ctx, p.App, p.Customer, currency, "")
			}
		}
		return s.store.InsertRefund(ctx, rf)
	})
	if errors.Is(err, cask.ErrConflict) {
		// A concurrent request with the key made it.
		return s.RefundPayment(ctx, c, r)
	}
	if err != nil {
		return domain.Refund{}, err
	}
	return s.submitRefund(ctx, rf)
}

// submitRefund asks the provider for a refund till recorded. When the
// provider cannot be reached, the refund stays pending and the poller asks
// again.
func (s *Service) submitRefund(ctx context.Context, rf domain.Refund) (domain.Refund, error) {
	p, err := s.store.Payment(ctx, rf.PaymentID, false)
	if err != nil {
		return rf, err
	}
	if trades(p) {
		return s.submitTradeRefund(ctx, rf, p)
	}
	if err := s.stripeOff(p); err != nil {
		return rf, err
	}
	params := stripe.NewParams().Set("payment_intent", p.StripePaymentIntent).Int("amount", rf.Amount).
		Set("reason", rf.Reason).Metadata("metadata", map[string]string{"till_refund": rf.ID, "till_payment": p.ID, "till_app": p.App})
	sr, err := s.stripe.CreateRefund(ctx, params, stripeKey(rf.ID, "create"))
	if err == nil {
		return s.applyRefund(ctx, sr)
	}
	var se *stripe.Error
	if !errors.As(err, &se) || se.Temporary() {
		s.log.WarnContext(ctx, "Stripe did not answer; the refund stays pending", slog.String("refund", rf.ID), slog.Any("error", err))
		return rf, nil
	}
	// Refused: close the refund and give the credit back.
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		p, err := s.store.Payment(ctx, rf.PaymentID, true)
		if err != nil {
			return err
		}
		if rf, err = s.store.Refund(ctx, rf.ID, true); err != nil || rf.Status.Final() {
			return err
		}
		return s.closeRefund(ctx, &rf, p, domain.RefundFailed, se.Message)
	})
	return rf, err
}

// refreshRefund reads a pending refund from Stripe, or submits one Stripe
// never got.
func (s *Service) refreshRefund(ctx context.Context, rf domain.Refund) error {
	p, err := s.store.Payment(ctx, rf.PaymentID, false)
	if err != nil {
		return err
	}
	if trades(p) {
		return s.refreshTradeRefund(ctx, rf, p)
	}
	if err := s.stripeOff(p); err != nil {
		return err
	}
	if rf.StripeRefund == "" {
		_, err := s.submitRefund(ctx, rf)
		return err
	}
	sr, err := s.stripe.Refund(ctx, rf.StripeRefund)
	if err != nil {
		return err
	}
	_, err = s.applyRefund(ctx, sr)
	return err
}

// refundStatusOf maps a Stripe refund's status to a refund's.
func refundStatusOf(r stripe.Refund) domain.RefundStatus {
	switch r.Status {
	case "succeeded":
		return domain.RefundSucceeded
	case "failed":
		return domain.RefundFailed
	case "canceled":
		return domain.RefundCanceled
	}
	return domain.RefundPending
}

// applyRefund brings a refund up to what Stripe says of it. A refund that
// was made in Stripe's dashboard is recorded on its payment first.
func (s *Service) applyRefund(ctx context.Context, sr stripe.Refund) (domain.Refund, error) {
	rf, err := s.store.RefundByStripe(ctx, sr.ID, false)
	if errors.Is(err, domain.ErrNotFound) && sr.Metadata["till_refund"] != "" {
		rf, err = s.store.Refund(ctx, sr.Metadata["till_refund"], false)
	}
	external := errors.Is(err, domain.ErrNotFound)
	var p domain.Payment
	switch {
	case external:
		if p, err = s.store.PaymentByIntent(ctx, sr.PaymentIntent, false); err != nil {
			return domain.Refund{}, err
		}
	case err != nil:
		return domain.Refund{}, err
	default:
		if p, err = s.store.Payment(ctx, rf.PaymentID, false); err != nil {
			return domain.Refund{}, err
		}
	}
	if err := s.openCurrency(ctx, p.Currency); err != nil {
		return domain.Refund{}, err
	}
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		p, err := s.store.Payment(ctx, p.ID, true)
		if err != nil {
			return err
		}
		if external {
			now := s.now()
			rf = domain.Refund{ID: domain.NewID("re_"), App: p.App, PaymentID: p.ID, Amount: sr.Amount,
				Currency: strings.ToUpper(sr.Currency), Status: domain.RefundPending, StripeRefund: sr.ID,
				IdempotencyKey: "stripe:" + sr.ID, External: true, CreatedAt: now, UpdatedAt: now}
			if err := s.store.InsertRefund(ctx, rf); err != nil {
				return err
			}
		} else if rf, err = s.store.Refund(ctx, rf.ID, true); err != nil {
			return err
		}
		rf.StripeRefund = sr.ID
		rf.CheckedAt = s.now()
		next := refundStatusOf(sr)
		if rf.Status.Final() || next == domain.RefundPending {
			return s.store.UpdateRefund(ctx, rf)
		}
		return s.closeRefund(ctx, &rf, p, next, sr.FailureReason)
	})
	if external && errors.Is(err, cask.ErrConflict) {
		// Recorded by a concurrent delivery of the same refund.
		return s.applyRefund(ctx, sr)
	}
	return rf, err
}

// closeRefund settles a pending refund in the transaction of ctx, with its
// payment locked: one that succeeded is posted and counted on the payment;
// one that did not gives back the credit it held.
func (s *Service) closeRefund(ctx context.Context, rf *domain.Refund, p domain.Payment, status domain.RefundStatus, reason string) error {
	now := s.now()
	rf.Status, rf.UpdatedAt = status, now
	if status != domain.RefundSucceeded {
		rf.FailureReason = cmp.Or(reason, string(status))
		if p.Purpose == domain.TopUp && !rf.External && (p.Pack == "" || rf.Credit > 0) {
			account := domain.CreditAccount(p.App, p.Customer, creditCurrency(p)).ID
			if err := s.store.LockCredit(ctx, account); err != nil {
				return err
			}
			if _, err := s.ledger.Release(ctx, "refund-hold:"+rf.ID); err != nil {
				return err
			}
			if err := s.settleHolds(ctx, account); err != nil {
				return err
			}
			s.pushBalance(ctx, p.App, p.Customer, creditCurrency(p), "")
		}
		if err := s.store.UpdateRefund(ctx, *rf); err != nil {
			return err
		}
		return s.notify.Refund(ctx, event.RefundFailed, *rf, p)
	}
	if err := s.postRefund(ctx, *rf, p); err != nil {
		return err
	}
	p.AmountRefunded += rf.Amount
	p.UpdatedAt = now
	if err := s.store.UpdatePayment(ctx, p); err != nil {
		return err
	}
	s.pushPayment(ctx, p)
	if p.Purpose == domain.TopUp && p.Pack != "" {
		s.pushBalance(ctx, p.App, p.Customer, p.CreditCurrency, "refund-credit:"+rf.ID)
	} else if p.Purpose == domain.TopUp {
		s.pushBalance(ctx, p.App, p.Customer, p.Currency, "refund:"+rf.ID)
	}
	if err := s.store.UpdateRefund(ctx, *rf); err != nil {
		return err
	}
	s.metrics.RefundSucceeded(ctx, p.App, rf.Currency, rf.Amount)
	return s.notify.Refund(ctx, event.RefundSucceeded, *rf, p)
}

// postRefund posts a refund that succeeded: an order's or a subscription's
// reduces income, a top-up's takes back the credit it bought.
func (s *Service) postRefund(ctx context.Context, rf domain.Refund, p domain.Payment) error {
	stripeAccount := domain.BalanceAccount(p.Provider, rf.Currency)
	meta := map[string]string{"payment": p.ID, "refund": rf.ID}
	if p.Purpose != domain.TopUp || p.Pack != "" {
		_, err := s.ledger.Post(ctx, book.Transfer{ID: "refund:" + rf.ID, Debit: domain.Account("refunds", rf.Currency),
			Credit: stripeAccount, Amount: rf.Amount, Code: domain.CodeRefund, Metadata: meta})
		if err != nil || p.Purpose != domain.TopUp {
			return err
		}
		return s.takeRefundCredit(ctx, rf, p, "refund-credit:"+rf.ID, domain.Account("packs", p.CreditCurrency), meta)
	}
	return s.takeRefundCredit(ctx, rf, p, "refund:"+rf.ID, stripeAccount, meta)
}

// creditCurrency returns the currency a top-up credits: its pack's credit
// currency, or its own.
func creditCurrency(p domain.Payment) string {
	if p.Pack != "" {
		return p.CreditCurrency
	}
	return p.Currency
}

// holdRefundCredit holds the credit a refund of a top-up or a pack takes
// back, from the lots of its payment first.
func (s *Service) holdRefundCredit(ctx context.Context, p domain.Payment, refund string, amount int64, currency, to string) error {
	account, err := s.ledger.Open(ctx, domain.CreditAccount(p.App, p.Customer, currency))
	if err != nil {
		return err
	}
	lots, err := s.lockLots(ctx, account.ID)
	if err != nil {
		return err
	}
	hold := "refund-hold:" + refund
	if err := s.takeLots(ctx, account.ID, lotsForRefund(lots, p), amount, hold); err != nil {
		return err
	}
	_, err = s.ledger.Post(ctx, book.Transfer{ID: hold, Debit: account.ID, Credit: to, Amount: amount, Hold: true,
		Code: domain.CodeRefund, Metadata: map[string]string{"payment": p.ID, "refund": refund}})
	return err
}

// lotsForRefund orders the lots to take a refund's credit from: those its
// payment credited, then the others, the last to be spent first.
func lotsForRefund(lots []domain.Lot, p domain.Payment) []domain.Lot {
	out := slices.Clone(lots)
	slices.Reverse(out)
	own := func(l domain.Lot) bool { return l.ID == "payment:"+p.ID || l.ID == "pack:"+p.ID }
	slices.SortStableFunc(out, func(a, b domain.Lot) int {
		switch {
		case own(a) && !own(b):
			return -1
		case own(b) && !own(a):
			return 1
		}
		return 0
	})
	return out
}

// takeRefundCredit takes back the credit of a refund that succeeded: what
// its hold reserved, or, for one made in Stripe's dashboard, what is still
// there, writing off a top-up's refund whose credit was spent.
func (s *Service) takeRefundCredit(ctx context.Context, rf domain.Refund, p domain.Payment, id, to string, meta map[string]string) error {
	currency := creditCurrency(p)
	account, err := s.ledger.Open(ctx, domain.CreditAccount(p.App, p.Customer, currency))
	if err != nil {
		return err
	}
	if !rf.External {
		if rf.Credit == 0 && p.Pack != "" {
			return nil
		}
		if err := s.store.LockCredit(ctx, account.ID); err != nil {
			return err
		}
		if _, err := s.ledger.Capture(ctx, book.Capture{ID: id, HoldID: "refund-hold:" + rf.ID, Metadata: meta}); err != nil {
			return err
		}
		return s.settleHolds(ctx, account.ID)
	}
	// Refunded in Stripe's dashboard: take the credit back if it is still
	// there, and write the refund off if it was spent.
	amount := rf.Amount
	if p.Pack != "" {
		amount = domain.RefundCredit(p, rf.Amount, 0, 0)
		if amount == 0 {
			return nil
		}
	}
	lots, err := s.lockLots(ctx, account.ID)
	if err != nil {
		return err
	}
	if account, err = s.ledger.Account(ctx, account.ID); err != nil {
		return err
	}
	from, code := account.ID, domain.CodeRefund
	if account.Available() < amount {
		s.log.WarnContext(ctx, "dashboard refund of spent credit written off", slog.String("refund", rf.ID), slog.String("payment", p.ID))
		if p.Pack != "" {
			return nil
		}
		from, code = domain.Account("adjustments", rf.Currency), domain.CodeWriteOff
	} else if err := s.takeLots(ctx, account.ID, lotsForRefund(lots, p), amount, ""); err != nil {
		return err
	}
	_, err = s.ledger.Post(ctx, book.Transfer{ID: id, Debit: from, Credit: to, Amount: amount, Code: code, Metadata: meta})
	return err
}

// Refunds lists the refunds of a payment the caller may see.
func (s *Service) Refunds(ctx context.Context, c Caller, paymentID string) ([]domain.Refund, error) {
	if _, err := s.Payment(ctx, c, paymentID); err != nil {
		return nil, err
	}
	return s.store.Refunds(ctx, paymentID)
}
