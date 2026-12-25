package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/wake"
)

// The statuses of a reconciliation.
const (
	ReconciledOK       = "ok"
	ReconciledProblems = "problems"
)

// Reconcile matches the balance transactions of a day, in UTC, against
// till's payments and refunds and the ledger. It posts what only the
// balance tells of: fees not posted yet, payouts to the bank, and other
// movements such as dispute withdrawals, under the transactions' IDs, so
// that reconciling a day again posts nothing twice. What it cannot match
// it records as problems, with the day's outcome.
//
// The trades of Alipay and WeChat Pay made that day are read back from
// their providers one by one: a payment whose notification was lost is
// settled, and one that the provider says otherwise of is reported. With
// their bills turned on, the bill of the same date, a day of China, tells
// their fees, withdrawals and other movements. The transactions of the App
// Store recorded that day are read back too, for what Apple gave back since;
// its commission and payouts are in its financial reports alone.
func (s *Service) Reconcile(ctx context.Context, day time.Time) (store.Reconciliation, error) {
	return s.reconcile(ctx, day, nil)
}

func (s *Service) reconcile(ctx context.Context, day time.Time, a *audit) (store.Reconciliation, error) {
	ctx = s.pin(ctx)
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)
	r := store.Reconciliation{Day: from, Problems: []store.Problem{}}
	if s.use(ctx).Stripe != nil {
		if err := s.reconcileStripe(ctx, from, to, &r); err != nil {
			return r, err
		}
	}
	for _, p := range domain.Providers {
		if s.use(ctx).Unusable[p] {
			// Not a day in order: nobody was asked.
			r.Problems = append(r.Problems, store.Problem{Kind: providerUnusable, Object: string(p),
				Detail: "the settings of " + string(p) + " cannot be used, so that nothing of the day was compared with it"})
		}
		if s.use(ctx).Channels[p] == nil {
			continue
		}
		if err := s.reconcileTrades(ctx, p, from, to, &r); err != nil {
			return r, fmt.Errorf("%s trades of %s: %w", p, from.Format(time.DateOnly), err)
		}
		if !s.use(ctx).Bills[p] {
			continue
		}
		if err := s.reconcileBill(ctx, p, from, &r); err != nil {
			return r, fmt.Errorf("%s bill of %s: %w", p, from.Format(time.DateOnly), err)
		}
	}
	if err := s.reconcileAppStore(ctx, from, to, &r); err != nil {
		return r, fmt.Errorf("App Store transactions of %s: %w", from.Format(time.DateOnly), err)
	}
	r.Status, r.RanAt = ReconciledOK, s.now()
	if len(r.Problems) > 0 {
		r.Status = ReconciledProblems
		s.log.WarnContext(ctx, "reconciliation found problems", slog.String("day", from.Format(time.DateOnly)), slog.Int("problems", len(r.Problems)))
	}
	s.metrics.Reconciled(ctx, r.Status, len(r.Problems))
	return r, s.db.Tx(ctx, func(ctx context.Context) error {
		if err := s.store.SaveReconciliation(ctx, r); err != nil {
			return err
		}
		return s.record(ctx, a, wake.Success, map[string]any{"problems": len(r.Problems)})
	})
}

// reconcileStripe matches the day's balance transactions of Stripe.
func (s *Service) reconcileStripe(ctx context.Context, from, to time.Time, rp *store.Reconciliation) error {
	txns, err := s.use(ctx).Stripe.BalanceTransactions(ctx, from, to)
	if err != nil {
		return fmt.Errorf("balance transactions of %s: %w", from.Format(time.DateOnly), err)
	}
	r := *rp
	defer func() { *rp = r }()
	r.Transactions += len(txns)
	seen := map[string]bool{}
	for _, bt := range txns {
		seen[bt.Source] = true
		matched, posted, problem, err := s.reconcileOne(ctx, bt)
		if err != nil {
			return fmt.Errorf("balance transaction %s: %w", bt.ID, err)
		}
		if matched {
			r.Matched++
		}
		if posted {
			r.Posted++
		}
		if problem != nil {
			r.Problems = append(r.Problems, *problem)
		}
	}
	// Payments that succeeded that day but moved no money. One that
	// succeeded just after midnight may have been charged the day before.
	paid, err := s.store.PaymentsSucceeded(ctx, from.Add(10*time.Minute), to)
	if err != nil {
		return err
	}
	for _, p := range paid {
		if p.StripeCharge != "" && !seen[p.StripeCharge] {
			r.Problems = append(r.Problems, store.Problem{Kind: "missing_balance_transaction", Object: p.StripeCharge, Payment: p.ID(),
				Detail: "the payment succeeded but Stripe's balance has no transaction of its charge that day"})
		}
	}
	return nil
}

// reconcileTrades reads back the trades of a provider's payments made in
// [from, to): one that was paid is settled, one that is final here is
// matched against what the provider says.
func (s *Service) reconcileTrades(ctx context.Context, from domain.Provider, start, end time.Time, r *store.Reconciliation) error {
	payments, err := s.store.PaymentsCreated(ctx, from, start, end)
	if err != nil {
		return err
	}
	ch := s.use(ctx).Channels[from]
	for _, p := range payments {
		if p.Status == domain.Pending {
			// Never reached the provider; the poller submits or abandons it.
			continue
		}
		r.Transactions++
		t, err := ch.Query(ctx, p.ID())
		if err != nil {
			return fmt.Errorf("payment %s: %w", p.ID(), err)
		}
		report := func(kind, format string, args ...any) {
			r.Problems = append(r.Problems, store.Problem{Kind: kind, Object: cmp.Or(t.ID, p.ID()), Payment: p.ID(), Detail: fmt.Sprintf(format, args...)})
		}
		paid := t.Status == provider.TradePaid
		switch {
		case paid && (t.Amount != p.Amount || t.Currency != p.Currency):
			report("amount_mismatch", "%s took %d %s, the payment is of %d %s", from, t.Amount, t.Currency, p.Amount, p.Currency)
			continue
		case paid && p.Status != domain.Succeeded:
			// Paid, with no notification yet: settle the payment now.
			settled, err := s.applyTrade(ctx, p.ID(), t, false)
			if err != nil {
				return fmt.Errorf("payment %s: %w", p.ID(), err)
			}
			if settled.Status != domain.Succeeded {
				report("status_mismatch", "%s says the trade is paid, but the payment is %s", from, settled.Status)
				continue
			}
			r.Posted++
		case !paid && p.Status == domain.Succeeded && t.Status == provider.TradeClosed && p.AmountRefunded == p.Amount:
			// Alipay closes a trade refunded in full.
		case !paid && p.Status == domain.Succeeded:
			report("status_mismatch", "the payment succeeded, but %s says the trade is %s", from, t.Status)
			continue
		case !paid && !p.Status.Final():
			// Still open: the poller follows it.
			continue
		}
		r.Matched++
	}
	return nil
}

func (s *Service) reconcileOne(ctx context.Context, bt stripe.BalanceTransaction) (matched, posted bool, problem *store.Problem, err error) {
	currency := strings.ToUpper(bt.Currency)
	if err := s.openCurrency(ctx, currency); err != nil {
		return false, false, nil, err
	}
	report := func(kind, payment, format string, args ...any) *store.Problem {
		return &store.Problem{Kind: kind, Object: bt.ID, Payment: payment, Detail: fmt.Sprintf(format, args...)}
	}
	switch bt.Type {
	case "charge", "payment":
		p, err := s.store.PaymentByCharge(ctx, bt.Source)
		if errors.Is(err, domain.ErrNotFound) {
			// Charged, with no webhook yet: settle the payment now.
			p, err = s.chargePayment(ctx, bt.Source)
		}
		if errors.Is(err, domain.ErrNotFound) {
			return false, false, report("unknown_charge", "", "charge %s is not one of till's payments", bt.Source), nil
		}
		if err != nil {
			return false, false, nil, err
		}
		switch {
		case p.Status != domain.Succeeded:
			return true, false, report("status_mismatch", p.ID(), "Stripe charged %s, but the payment is %s", bt.Source, p.Status), nil
		case currency != p.Currency:
			return true, false, report("currency_conversion", p.ID(), "%d %s settled as %d %s; the fee is not posted", p.Amount, p.Currency, bt.Amount, currency), nil
		case bt.Amount != p.Amount:
			return true, false, report("amount_mismatch", p.ID(), "Stripe charged %d, the payment is of %d", bt.Amount, p.Amount), nil
		case p.Fee == 0 && bt.Fee > 0:
			return true, true, nil, s.recordFee(ctx, p.ID(), bt.Fee)
		case p.Fee != bt.Fee:
			return true, false, report("fee_mismatch", p.ID(), "Stripe's fee is %d, the ledger's %d", bt.Fee, p.Fee), nil
		}
		return true, false, nil, nil
	case "refund", "payment_refund":
		rf, err := s.store.RefundByStripe(ctx, bt.Source, false)
		if errors.Is(err, domain.ErrNotFound) {
			return false, false, report("unknown_refund", "", "refund %s is not one of till's", bt.Source), nil
		}
		if err != nil {
			return false, false, nil, err
		}
		switch {
		case rf.Status != domain.RefundSucceeded:
			return true, false, report("status_mismatch", rf.PaymentID, "Stripe refunded %s, but the refund is %s", bt.Source, rf.Status), nil
		case currency == rf.Currency && -bt.Amount != rf.Amount:
			return true, false, report("amount_mismatch", rf.PaymentID, "Stripe refunded %d, the refund is of %d", -bt.Amount, rf.Amount), nil
		}
		return true, false, nil, nil
	case "payout", "payout_cancel", "payout_failure":
		// Money leaving the balance for the bank, or coming back.
		return true, true, nil, s.postMovement(ctx, bt, currency, "bank", domain.CodePayout)
	}
	if bt.Net == 0 {
		return true, false, nil, nil
	}
	// Fees billed apart, adjustments, dispute withdrawals and their
	// reversals. A dispute whose webhook was lost is recorded here.
	if strings.HasPrefix(bt.Source, "du_") {
		if err := s.findDispute(ctx, bt.Source); err != nil {
			return false, false, nil, err
		}
	}
	return true, true, report("adjustment", "", "%s of %d %s posted to adjustments", bt.Type, bt.Net, currency),
		s.postMovement(ctx, bt, currency, "adjustments", domain.CodeAdjust)
}

// chargePayment brings the payment of a charge up to date, from the
// charge's PaymentIntent, when the charge is one of till's: a payment's, or
// one that paid an invoice of a subscription, whose payment it makes.
func (s *Service) chargePayment(ctx context.Context, chargeID string) (domain.Payment, error) {
	ch, err := s.use(ctx).Stripe.Charge(ctx, chargeID)
	if stripe.IsNotFound(err) || err == nil && ch.PaymentIntent == "" {
		return domain.Payment{}, domain.Fail(domain.ErrNotFound, "", "charge %s", chargeID)
	}
	if err != nil {
		return domain.Payment{}, err
	}
	pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, ch.PaymentIntent)
	if err != nil {
		return domain.Payment{}, err
	}
	p, err := s.applyIntent(ctx, pi)
	if !errors.Is(err, domain.ErrNotFound) {
		return p, err
	}
	invoices, err := s.use(ctx).Stripe.InvoicesOfIntent(ctx, pi.ID)
	if err != nil {
		return domain.Payment{}, err
	}
	for _, id := range invoices {
		if err := s.handleInvoice(ctx, id); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return domain.Payment{}, err
		}
	}
	return s.store.PaymentByCharge(ctx, chargeID)
}

// postMovement posts a balance transaction's net amount between the Stripe
// balance and another account: out of the balance when it is negative.
func (s *Service) postMovement(ctx context.Context, bt stripe.BalanceTransaction, currency, other, code string) error {
	t := book.Transfer{ID: "bt:" + bt.ID, Amount: bt.Net, Code: code, Metadata: map[string]string{"type": bt.Type, "source": bt.Source},
		Debit: domain.Account("stripe", currency), Credit: domain.Account(other, currency)}
	if bt.Net < 0 {
		t.Amount, t.Debit, t.Credit = -bt.Net, t.Credit, t.Debit
	}
	return s.db.Tx(ctx, func(ctx context.Context) error {
		if err := s.useAccount(ctx, domain.Stripe); err != nil {
			return err
		}
		_, err := s.ledger.Post(ctx, t)
		return err
	})
}

// recordFee records and posts the fee of a payment that the reconciliation
// learned first.
func (s *Service) recordFee(ctx context.Context, paymentID string, fee int64) error {
	_, err := s.cmd.recordFee.Handle(ctx, RecordFee{Payment: paymentID, Fee: fee})
	return err
}

// Reconciliations lists the latest days reconciled.
func (s *Service) Reconciliations(ctx context.Context, limit int) ([]store.Reconciliation, error) {
	return s.store.Reconciliations(ctx, limit)
}
