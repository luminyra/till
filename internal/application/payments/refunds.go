package payments

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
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
	return s.cmd.refundPayment.Handle(ctx, RefundPayment{Caller: c, RefundRequest: r})
}

// noAnswer is that a provider did not say what became of a request, such as when
// it could not be reached or refused till's key.
type noAnswer struct{ error }

func (e noAnswer) Unwrap() error { return e.error }

// submitRefund asks the provider for a refund till recorded; again, when it may
// have been asked before. When the provider does not answer, the refund stays
// pending and the poller asks again.
func (s *Service) submitRefund(ctx context.Context, rf domain.Refund, again bool) (domain.Refund, error) {
	p, err := s.store.Payment(ctx, rf.PaymentID, false)
	if err != nil {
		return rf, err
	}
	out, err := s.askRefund(ctx, rf, p, again)
	if lost, ok := errors.AsType[noAnswer](err); ok {
		s.heard(ctx, p.Provider, err)
		s.log.WarnContext(ctx, "the payment provider did not answer; the refund stays pending", slog.String("refund", rf.ID),
			slog.String("provider", string(p.Provider)), slog.Any("error", lost.error))
		return rf, nil
	}
	return out, err
}

// askRefund is submitRefund with a noAnswer for a provider that gave none.
func (s *Service) askRefund(ctx context.Context, rf domain.Refund, p domain.Payment, again bool) (domain.Refund, error) {
	if trades(p) {
		return s.askTradeRefund(ctx, rf, p)
	}
	if err := s.stripeOff(ctx, p); err != nil {
		return rf, err
	}
	if again {
		made, ok, err := s.findRefund(ctx, rf, p)
		if err != nil {
			return rf, noAnswer{err}
		}
		if ok {
			return s.applyRefund(ctx, made)
		}
	}
	params := stripe.NewParams().Set("payment_intent", p.StripePaymentIntent).Int("amount", rf.Amount).
		Set("reason", rf.Reason).Metadata("metadata", map[string]string{"till_refund": rf.ID, "till_payment": p.ID(), "till_app": p.App})
	sr, err := s.use(ctx).Stripe.CreateRefund(ctx, params, stripeKey(rf.ID, "create"))
	if err == nil {
		return s.applyRefund(ctx, sr)
	}
	var se *stripe.Error
	if !errors.As(err, &se) || !se.Final() {
		return rf, noAnswer{err}
	}
	// Refused: close the refund and give the credit back.
	return s.cmd.settleRefund.Handle(ctx, SettleRefund{Refund: rf.ID, Status: domain.RefundFailed, Reason: se.Message})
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
	if err := s.stripeOff(ctx, p); err != nil {
		return err
	}
	if rf.StripeRefund == "" {
		_, err := s.askRefund(ctx, rf, p, true)
		return err
	}
	sr, err := s.use(ctx).Stripe.Refund(ctx, rf.StripeRefund)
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
	in := ApplyRefund{Refund: rf.ID, Payment: p.ID(), StripeRefund: sr.ID, Status: refundStatusOf(sr), Reason: sr.FailureReason}
	if external {
		in.Refund, in.Amount, in.Currency = "", sr.Amount, strings.ToUpper(sr.Currency)
	}
	rf, err = s.cmd.applyRefund.Handle(ctx, in)
	if external && errors.Is(err, ErrDuplicate) {
		// Recorded by a concurrent delivery of the same refund.
		return s.applyRefund(ctx, sr)
	}
	return rf, err
}

// closeRefund settles a pending refund in the transaction of ctx, with its
// payment locked, and saves both: one that succeeded is posted and counted
// on the payment; one that did not gives back the credit it held. The
// payment records the refund's event.
func (s *Service) closeRefund(ctx context.Context, rf *domain.Refund, p *domain.Payment, status domain.RefundStatus, reason string) error {
	if status != domain.RefundSucceeded {
		if p.Purpose == domain.TopUp && !rf.External && (p.Pack == "" || rf.Credit > 0) {
			account := domain.CreditAccount(p.App, p.Customer, creditCurrency(*p)).ID
			if err := s.store.LockCredit(ctx, account); err != nil {
				return err
			}
			if _, err := s.ledger.Release(ctx, "refund-hold:"+rf.ID); err != nil {
				return err
			}
			if err := s.settleHolds(ctx, account); err != nil {
				return err
			}
			s.pushBalance(ctx, p.App, p.Customer, creditCurrency(*p), "")
		}
		p.SettleRefund(rf, status, reason, s.now())
	} else {
		if err := s.postRefund(ctx, rf, *p); err != nil {
			return err
		}
		p.SettleRefund(rf, status, reason, s.now())
		s.pushPayment(ctx, *p)
		if p.Purpose == domain.TopUp && p.Pack != "" {
			s.pushBalance(ctx, p.App, p.Customer, p.CreditCurrency, "refund-credit:"+rf.ID)
		} else if p.Purpose == domain.TopUp {
			s.pushBalance(ctx, p.App, p.Customer, p.Currency, "refund:"+rf.ID)
		}
		s.metrics.RefundSucceeded(ctx, p.App, rf.Currency, rf.Amount)
	}
	if err := s.store.SavePayment(ctx, p); err != nil {
		return err
	}
	return s.store.UpdateRefund(ctx, *rf)
}

// postRefund posts a refund that succeeded: an order's or a subscription's
// reduces income, a top-up's takes back the credit it bought. For a pack
// refunded in the provider's console it sets rf.Credit to the credit taken back.
func (s *Service) postRefund(ctx context.Context, rf *domain.Refund, p domain.Payment) error {
	stripeAccount := domain.BalanceAccount(p.Provider, rf.Currency)
	meta := map[string]string{"payment": p.ID(), "refund": rf.ID}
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
		Code: domain.CodeRefund, Metadata: map[string]string{"payment": p.ID(), "refund": refund}})
	return err
}

// lotsForRefund orders the lots to take a refund's credit from: those its
// payment credited, then the others, the last to be spent first.
func lotsForRefund(lots []domain.Lot, p domain.Payment) []domain.Lot {
	out := slices.Clone(lots)
	slices.Reverse(out)
	own := func(l domain.Lot) bool { return l.ID == "payment:"+p.ID() || l.ID == "pack:"+p.ID() }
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

// creditOf returns the lots that a payment credited: its own, and those that
// the reversals of its refunds gave back.
func creditOf(lots []domain.Lot, p domain.Payment, refunds []domain.Refund) []domain.Lot {
	return slices.DeleteFunc(slices.Clone(lots), func(l domain.Lot) bool {
		return l.ID != "payment:"+p.ID() && l.ID != "pack:"+p.ID() &&
			!slices.ContainsFunc(refunds, func(rf domain.Refund) bool { return l.ID == creditReversal(rf) })
	})
}

// creditReversal is the transfer, and the lot, that gives back the credit that a
// refund took.
func creditReversal(rf domain.Refund) string { return "refund-credit-reversal:" + rf.ID }

// takeRefundCredit takes back the credit of a refund that succeeded: what
// its hold reserved, or, for one made in the provider's console, what is left
// of the credit that the payment itself bought, never of other credit. What
// was spent of a top-up's is written off. A pack's console refund takes its
// share net of what the payment's other refunds took or hold, and records
// what it took in rf.Credit.
func (s *Service) takeRefundCredit(ctx context.Context, rf *domain.Refund, p domain.Payment, id, to string, meta map[string]string) error {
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
	// Refunded in the provider's console, spent or not: take back what is left
	// of the credit, and write the rest off.
	refunds, err := s.store.Refunds(ctx, p.ID())
	if err != nil {
		return err
	}
	amount := rf.Amount
	if p.Pack != "" {
		pending, taken := refundCredits(refunds, rf.ID)
		if amount = domain.RefundCredit(p, rf.Amount, pending, taken); amount == 0 {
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
	lots = creditOf(lots, p, refunds)
	var left int64
	for _, l := range lots {
		left += l.Remaining
	}
	take := min(amount, left, account.Available())
	if take > 0 {
		if err := s.takeLots(ctx, account.ID, lots, take, ""); err != nil {
			return err
		}
		if _, err := s.ledger.Post(ctx, book.Transfer{ID: id, Debit: account.ID, Credit: to, Amount: take, Code: domain.CodeRefund, Metadata: meta}); err != nil {
			return err
		}
	}
	if p.Pack != "" {
		rf.Credit = take
	}
	if take == amount {
		return nil
	}
	s.log.WarnContext(ctx, "console refund of spent credit written off", slog.String("refund", rf.ID), slog.String("payment", p.ID()),
		slog.Int64("taken_back", take), slog.Int64("written_off", amount-take))
	if p.Pack != "" {
		return nil
	}
	_, err = s.ledger.Post(ctx, book.Transfer{ID: "refund-write-off:" + rf.ID, Debit: domain.Account("adjustments", rf.Currency), Credit: to,
		Amount: amount - take, Code: domain.CodeWriteOff, Metadata: meta})
	return err
}

// refundCredits sums, over a payment's refunds other than skip, the amount
// still pending and the credit taken back by those pending or succeeded.
func refundCredits(refunds []domain.Refund, skip string) (pending, taken int64) {
	for _, other := range refunds {
		if other.ID == skip {
			continue
		}
		if other.Status == domain.RefundPending {
			pending += other.Amount
		}
		if other.Status == domain.RefundPending || other.Status == domain.RefundSucceeded {
			taken += other.Credit
		}
	}
	return pending, taken
}

// Refunds lists the refunds of a payment the caller may see.
func (s *Service) Refunds(ctx context.Context, c Caller, paymentID string) ([]domain.Refund, error) {
	if _, err := s.Payment(ctx, c, paymentID); err != nil {
		return nil, err
	}
	return s.store.Refunds(ctx, paymentID)
}
