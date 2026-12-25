package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/store"
)

// The daily bills of Alipay and WeChat Pay are to their payments what the
// balance transactions are to Stripe's: they tell the fees, the withdrawals
// to the bank and whatever else moved the balance. Every transfer that a
// bill makes has an ID of what the line is about, and a line of a payment or
// refund is noted in the transaction that posts it, so that a bill read
// again, in part or whole, posts nothing twice.

// The kinds of problems for which LateDays returns a day.
const (
	billUnavailable = "bill_unavailable"
	billInvalid     = "bill_invalid"
	refundUnsettled = "refund_unsettled"
	// providerUnusable is a day that a provider could not be asked about.
	providerUnusable = "provider_unusable"
)

const (
	// billsKept is how long the providers keep a bill: WeChat Pay says three
	// months.
	billsKept = 85 * 24 * time.Hour
	// maxUnknown bounds the unknown orders that a day lists, as when a
	// merchant account is shared with another system.
	maxUnknown = 50
)

// chinaDay returns the day of China that day, a date, names, and its end.
func chinaDay(day time.Time) (from, to time.Time) {
	from = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, provider.China)
	return from, from.AddDate(0, 0, 1)
}

// billRun is a provider's bill being matched to till's payments.
type billRun struct {
	s    *Service
	from domain.Provider
	day  time.Time
	r    *store.Reconciliation
	seen map[string]bool
	// orders are those that the bill has a payment or refund of.
	orders  map[string]bool
	unknown map[string]int
}

func (b *billRun) report(kind, object, payment, format string, args ...any) {
	b.r.Problems = append(b.r.Problems, store.Problem{Kind: kind, Object: object, Payment: payment, Detail: fmt.Sprintf(format, args...)})
}

// strange reports a line of an order that is not till's, up to a number.
func (b *billRun) strange(kind, object, format string, args ...any) {
	if b.unknown[kind]++; b.unknown[kind] <= maxUnknown {
		b.report(kind, object, "", format, args...)
	}
}

// repeated reports a line whose object the bill named before.
func (b *billRun) repeated(what, object, payment string) bool {
	key := what + ":" + object
	if !b.seen[key] {
		b.seen[key] = true
		return false
	}
	b.report("repeated_in_bill", object, payment, "the bill has the %s more than once; only the first is used", what)
	return true
}

// reconcileBill matches a provider's bill of a day of China. A bill that is
// not there yet, or cannot be trusted, is reported, and the daily job reads
// it again the days after.
func (s *Service) reconcileBill(ctx context.Context, from domain.Provider, day time.Time, r *store.Reconciliation) error {
	start, end := chinaDay(day)
	b := &billRun{s: s, from: from, day: day, r: r, seen: map[string]bool{}, orders: map[string]bool{}, unknown: map[string]int{}}
	name := string(from) + " " + day.Format(time.DateOnly)
	if s.now().Before(end) {
		b.report(billUnavailable, name, "", "the day is not over in China")
		return nil
	}
	bill, err := s.use(ctx).Channels[from].Bill(ctx, start)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, provider.ErrInvalidBill):
		s.log.ErrorContext(ctx, "bill refused; nothing of it is posted", slog.String("bill", name), slog.Any("error", err))
		b.report(billInvalid, name, "", "%v", err)
		return nil
	case err != nil:
		s.log.WarnContext(ctx, "bill not available", slog.String("bill", name), slog.Any("error", err))
		b.report(billUnavailable, name, "", "%v", err)
		return nil
	}
	if err := s.openCurrency(ctx, domain.CNY); err != nil {
		return err
	}
	r.Transactions += len(bill.Payments) + len(bill.Refunds) + len(bill.Flows)
	// The payments first: a refund is of a payment that succeeded.
	for _, line := range bill.Payments {
		b.orders[line.OrderID] = true
		if err := b.payment(ctx, line); err != nil {
			return fmt.Errorf("payment %s: %w", line.OrderID, err)
		}
	}
	for _, line := range bill.Refunds {
		b.orders[line.OrderID] = true
		if err := b.refund(ctx, line); err != nil {
			return fmt.Errorf("refund %s of %s: %w", line.RequestID, line.OrderID, err)
		}
	}
	for _, line := range bill.Flows {
		if err := b.flow(ctx, line); err != nil {
			return fmt.Errorf("movement %s: %w", line.ID, err)
		}
	}
	for kind, n := range b.unknown {
		if n > maxUnknown {
			b.report(kind, name, "", "%d more like it", n-maxUnknown)
		}
	}
	unbilled, err := s.store.Unbilled(ctx, from, start, end)
	if err != nil {
		return err
	}
	for _, u := range unbilled {
		b.report("missing_in_bill", u.Object, u.Payment, "it succeeded that day, but no bill has it")
	}
	if len(unbilled) > 0 && len(bill.Payments)+len(bill.Refunds) == 0 {
		// A bill said to be empty may only be early: its fees would be lost.
		b.report(billUnavailable, name, "", "the bill has no payment or refund, but till has some of that day; the bill is read again")
	}
	return nil
}

// owner returns the payment of a line's order, if it is one of till's with
// the provider.
func (b *billRun) owner(ctx context.Context, order string) (p domain.Payment, ok bool, err error) {
	p, err = b.s.store.Payment(ctx, order, false)
	if errors.Is(err, domain.ErrNotFound) {
		return p, false, nil
	}
	return p, err == nil && p.Provider == b.from, err
}

// payment matches a payment of the bill: one that till does not know to be
// paid is settled, and its fee is posted.
func (b *billRun) payment(ctx context.Context, line provider.BillPayment) error {
	p, ok, err := b.owner(ctx, line.OrderID)
	if err != nil {
		return err
	}
	switch {
	case !ok:
		b.strange("unknown_trade", line.OrderID, "%s took %d fen for an order that is not one of till's", b.from, line.Amount)
		return nil
	case b.repeated("payment", line.OrderID, p.ID()):
		return nil
	case line.Amount != p.Amount || p.Currency != domain.CNY:
		b.report("amount_mismatch", line.TradeID, p.ID(), "%s took %d CNY, the payment is of %d %s", b.from, line.Amount, p.Amount, p.Currency)
		return nil
	}
	if p.Status != domain.Succeeded {
		// Paid, though the provider no longer says so of the trade, as
		// Alipay of one refunded in full: the bill is the proof.
		p, err = b.s.applyTrade(ctx, p.ID(), provider.Trade{OrderID: p.ID(), ID: line.TradeID, Status: provider.TradePaid,
			Amount: line.Amount, Currency: domain.CNY, State: "BILL"}, false)
		if err != nil {
			return err
		}
		b.r.Posted++
	}
	if p.ProviderTrade != line.TradeID {
		b.report("status_mismatch", line.TradeID, p.ID(), "the payment was paid by trade %s, the bill says %s", p.ProviderTrade, line.TradeID)
		return nil
	}
	if line.Settled != line.Amount {
		b.report("settlement_mismatch", line.TradeID, p.ID(), "%s settles %d fen of the payment's %d", b.from, line.Settled, line.Amount)
	}
	return b.billed(ctx, RecordBilled{Payment: p.ID(), Fee: line.Fee}, line.TradeID)
}

// refund matches a refund of the bill, records one made in the provider's
// console, and posts what of the fee it gave back once the refund succeeded.
func (b *billRun) refund(ctx context.Context, line provider.BillRefund) error {
	object := cmp.Or(line.ProviderID, line.RequestID)
	p, ok, err := b.owner(ctx, line.OrderID)
	if err != nil {
		return err
	}
	if !ok {
		b.strange("unknown_refund", object, "%s refunded %d fen of an order that is not one of till's", b.from, line.Amount)
		return nil
	}
	if p.Status != domain.Succeeded {
		b.report("status_mismatch", object, p.ID(), "%s refunded it, but the payment is %s", b.from, p.Status)
		return nil
	}
	if b.repeated("refund", line.OrderID+" "+line.RequestID, p.ID()) {
		return nil
	}
	rf, found, err := b.billedRefund(ctx, p, line)
	if err != nil || !found {
		return err
	}
	switch {
	case line.Amount != rf.Amount:
		b.report("amount_mismatch", object, p.ID(), "%s refunded %d fen, refund %s is of %d", b.from, line.Amount, rf.ID, rf.Amount)
		return nil
	case rf.Status == domain.RefundPending:
		b.report(refundUnsettled, object, p.ID(), "refund %s is not settled yet; the bill is read again", rf.ID)
		return nil
	case rf.Status != domain.RefundSucceeded && line.Status == provider.RefundSucceeded:
		b.report("status_mismatch", object, p.ID(), "%s refunded it, but refund %s is %s", b.from, rf.ID, rf.Status)
		return nil
	case rf.Status != domain.RefundSucceeded:
		b.r.Matched++
		return nil
	}
	if line.Settled != line.Amount {
		b.report("settlement_mismatch", object, p.ID(), "%s takes %d fen for the refund of %d", b.from, line.Settled, line.Amount)
	}
	return b.billed(ctx, RecordBilled{Payment: p.ID(), Refund: rf.ID, Fee: line.Fee}, object)
}

// lookAgain reads a pending refund from its provider once more. One that
// cannot be read stays pending.
func (s *Service) lookAgain(ctx context.Context, rf domain.Refund) (domain.Refund, bool, error) {
	if rf.Status != domain.RefundPending {
		return rf, true, nil
	}
	if err := s.refreshRefund(ctx, rf); err != nil {
		s.log.WarnContext(ctx, "refund not read", slog.String("refund", rf.ID), slog.Any("error", err))
	}
	rf, err := s.store.Refund(ctx, rf.ID, false)
	return rf, err == nil, err
}

// billed notes a line as billed and posts its fee.
func (b *billRun) billed(ctx context.Context, in RecordBilled, object string) error {
	in.Provider, in.Day = b.from, b.day
	out, err := b.s.cmd.recordBilled.Handle(ctx, in)
	if err != nil {
		return err
	}
	switch {
	case !out.Day.Equal(b.day):
		b.report("repeated_in_bill", object, in.Payment, "the bill of %s had it already", out.Day.Format(time.DateOnly))
	case out.Fee != in.Fee:
		b.report("fee_mismatch", object, in.Payment, "the bill's fee is %d fen, the ledger's %d", in.Fee, out.Fee)
	default:
		b.r.Matched++
	}
	if out.Posted {
		b.r.Posted++
	}
	return nil
}

// flow posts a movement of the balance that no payment or refund tells of:
// a withdrawal to the bank, or anything else, which goes to adjustments and
// is reported.
func (b *billRun) flow(ctx context.Context, line provider.BillFlow) error {
	if b.repeated("movement", line.ID, "") {
		return nil
	}
	if line.Kind == provider.FlowFee && !b.orders[line.Reference] {
		// No payment or refund of the bill told of this fee.
		payment, err := b.s.paymentOfReference(ctx, b.from, line.Reference)
		if err != nil {
			return err
		}
		if payment == "" {
			b.strange("unknown_movement", line.ID, "%q of %d fen for %s, which the trade bill does not have, is not posted", line.Type, line.Amount, line.Reference)
		} else {
			b.report("unknown_movement", line.ID, payment, "%q of %d fen for %s, which the trade bill does not have, is not posted", line.Type, line.Amount, line.Reference)
		}
		return nil
	}
	if line.Kind == provider.FlowTrade || line.Kind == provider.FlowFee || line.Amount == 0 {
		b.r.Matched++
		return nil
	}
	to, code := "bank", domain.CodePayout
	if line.Kind != provider.FlowBank {
		// Money of till's own orders of a kind till does not know may be
		// what it posted already.
		payment, err := b.s.paymentOfReference(ctx, b.from, line.Reference)
		if err != nil {
			return err
		}
		if payment != "" {
			b.report("unknown_movement", line.ID, payment, "%q of %d fen for %s is not posted", line.Type, line.Amount, line.Reference)
			return nil
		}
		to, code = "adjustments", domain.CodeAdjust
	}
	t := book.Transfer{ID: "flow:" + string(b.from) + ":" + line.ID, Amount: line.Amount, Code: code,
		Metadata: map[string]string{"type": line.Type, "source": line.Reference},
		Debit:    domain.BalanceAccount(b.from, domain.CNY), Credit: domain.Account(to, domain.CNY)}
	if line.Amount < 0 {
		t.Amount, t.Debit, t.Credit = -line.Amount, t.Credit, t.Debit
	}
	err := b.s.db.Tx(ctx, func(ctx context.Context) error {
		if err := b.s.useAccount(ctx, b.from); err != nil {
			return err
		}
		_, err := b.s.ledger.Post(ctx, t)
		return err
	})
	if errors.Is(err, book.ErrConflict) {
		b.report("movement_conflict", line.ID, "", "%q of %d fen was posted before with other contents", line.Type, line.Amount)
		return nil
	} else if err != nil {
		return err
	}
	b.r.Matched++
	b.r.Posted++
	if code == domain.CodeAdjust {
		b.report("adjustment", line.ID, "", "%q of %d CNY posted to adjustments", line.Type, line.Amount)
	}
	return nil
}

// paymentOfReference returns the ID of the payment that a movement's
// reference names, itself or by a refund; empty when neither is till's.
func (s *Service) paymentOfReference(ctx context.Context, from domain.Provider, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	if rf, err := s.store.Refund(ctx, ref, false); err == nil {
		ref = rf.PaymentID
	} else if !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	p, err := s.store.Payment(ctx, ref, false)
	if errors.Is(err, domain.ErrNotFound) || err == nil && p.Provider != from {
		return "", nil
	}
	return p.ID(), err
}

// LateDays returns the days before before, the oldest first, whose bills were
// late or refused, or had a refund that was not settled, and those since the
// first reconciliation that were never reconciled, as when till was down or
// a provider out of reach for longer than reconciliation.days: they are
// worth reconciling again for as long as the providers keep the bills.
func (s *Service) LateDays(ctx context.Context, before time.Time) ([]time.Time, error) {
	return s.store.DaysToRepeat(ctx, s.now().Add(-billsKept), before, billUnavailable, billInvalid, refundUnsettled, providerUnusable)
}
