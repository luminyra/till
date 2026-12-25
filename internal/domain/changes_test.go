package domain_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
	"github.com/luminyra/writ/writtest"
)

var now = time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)

// saved returns a payment as a repository holds it: saved once, with no
// events left to tell.
func saved(t *testing.T, repo *writtest.Repo[domain.Payment, *domain.Payment], status domain.Status) domain.Payment {
	t.Helper()
	p := domain.NewPayment("shop", domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.IntentFlow,
		Amount: 1000, Currency: "USD", IdempotencyKey: "k1"}, now)
	p.Status = status
	if err := repo.Save(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// change runs a change of a stored payment as a command that records the
// events it commits, as the outbox would.
func change(t *testing.T, repo *writtest.Repo[domain.Payment, *domain.Payment], id string, fn func(*domain.Payment) domain.Outcome) (domain.Payment, domain.Outcome, []writ.Event) {
	t.Helper()
	var rec writtest.Recorder
	var o domain.Outcome
	cmd := writ.NewCommand("test.Change", writ.Func[string, domain.Payment](func(ctx context.Context, id string) (domain.Payment, error) {
		p, err := repo.Load(ctx, id)
		if err != nil {
			return domain.Payment{}, err
		}
		o = fn(p)
		return *p, repo.Save(ctx, p)
	}), rec.Middleware())
	p, err := cmd.Handle(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p, o, rec.Take()
}

func TestApplyIntent(t *testing.T) {
	repo := writtest.NewRepo[domain.Payment]("payment")
	p := saved(t, repo, domain.Pending)

	got, o, events := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.RequiresPayment, ClientSecret: "secret"}, now)
	})
	writtest.AssertNames(t, events)
	if got.Status != domain.RequiresPayment || got.ClientSecret != "secret" || !o.Changed || o.Succeeded || got.Version() != 2 {
		t.Fatalf("submitted %+v %+v", got, o)
	}

	// A failed attempt, then the payment with its fee.
	_, _, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.RequiresPayment, Failed: true, FailureCode: "card_declined", FailureMessage: "Declined"}, now)
	})
	writtest.AssertNames(t, events, "payment.failed")
	got, o, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.Succeeded, Charge: "ch_1", Fee: 59, FeeCurrency: "usd"}, now.Add(time.Minute))
	})
	writtest.AssertNames(t, events, "payment.succeeded")
	if !o.Succeeded || !o.FeeAdded || got.Fee != 59 || got.FailureCode != "" || !got.SucceededAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("paid %+v %+v", got, o)
	}
	e, ok := writtest.Find[*domain.Event](events)
	if !ok || e.Type() != event.PaymentSucceeded || e.App != "shop" || e.ID == "" || e.AggregateID() != p.ID() ||
		e.AggregateVersion() != 4 || e.Payment.Fee != 59 || e.Payment.Status != domain.Succeeded {
		t.Fatalf("event %+v", e)
	}

	// Late news changes nothing but the dispute, which is told once.
	_, o, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.Canceled, Charge: "ch_1", Disputed: true, Fee: 1, FeeCurrency: "usd"}, now)
	})
	writtest.AssertNames(t, events, "payment.disputed")
	if o.Succeeded || o.FeeAdded || !o.Changed {
		t.Fatalf("disputed %+v", o)
	}
	got, o, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.Succeeded, Charge: "ch_1", Disputed: true}, now)
	})
	writtest.AssertNames(t, events)
	if o.Changed || got.Status != domain.Succeeded {
		t.Fatalf("again %+v %+v", got, o)
	}
}

func TestApplyIntentCanceled(t *testing.T) {
	repo := writtest.NewRepo[domain.Payment]("payment")
	p := saved(t, repo, domain.RequiresPayment)
	_, _, events := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.Canceled}, now)
	})
	writtest.AssertNames(t, events, "payment.canceled")
	// A canceled payment that was paid all the same succeeds.
	got, o, events := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.Processing}, now)
	})
	writtest.AssertNames(t, events)
	if got.Status != domain.Canceled || o.Changed {
		t.Fatalf("processing %+v %+v", got, o)
	}
	_, o, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.Succeeded}, now)
	})
	writtest.AssertNames(t, events, "payment.succeeded")
	if !o.Succeeded {
		t.Fatalf("paid %+v", o)
	}
}

func TestStaleSave(t *testing.T) {
	repo := writtest.NewRepo[domain.Payment]("payment")
	p := saved(t, repo, domain.Pending)
	a, _ := repo.Load(t.Context(), p.ID())
	b, _ := repo.Load(t.Context(), p.ID())
	a.CancelPending(now)
	if err := repo.Save(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	// A webhook that read the payment before the cancellation loses.
	b.ApplyIntent(domain.IntentState{ID: "pi_1", Status: domain.Succeeded}, now)
	if err := repo.Save(t.Context(), b); !errors.Is(err, writ.ErrConflict) {
		t.Fatalf("stale save %v", err)
	}
}

func TestApplySession(t *testing.T) {
	repo := writtest.NewRepo[domain.Payment]("payment")
	p := saved(t, repo, domain.Pending)
	got, o, events := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplySession(domain.SessionState{ID: "cs_1", URL: "https://checkout", Open: true}, now)
	})
	writtest.AssertNames(t, events)
	if got.Status != domain.RequiresPayment || got.CheckoutURL != "https://checkout" || !o.Changed {
		t.Fatalf("open %+v", got)
	}
	got, _, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplySession(domain.SessionState{ID: "cs_1", Expired: true}, now)
	})
	writtest.AssertNames(t, events, "payment.canceled")
	if got.Status != domain.Canceled || got.CheckoutURL != "https://checkout" {
		t.Fatalf("expired %+v", got)
	}
	_, _, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplySession(domain.SessionState{ID: "cs_1", Expired: true}, now)
	})
	writtest.AssertNames(t, events)
}

func TestApplyCheckoutAndTrade(t *testing.T) {
	repo := writtest.NewRepo[domain.Payment]("payment")
	p := saved(t, repo, domain.Pending)
	jsapi := &domain.JSAPIParams{AppID: "wx1"}
	got, _, _ := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		o, ok := p.ApplyCheckout(domain.Checkout{CodeURL: "weixin://1", JSAPI: jsapi, OrderString: "app_id=1", WeChatApp: &domain.WeChatAppParams{PrepayID: "wx1"}}, now)
		if !ok {
			t.Error("checkout refused")
		}
		return o
	})
	if got.Status != domain.RequiresPayment || got.CodeURL != "weixin://1" ||
		got.OrderString != "app_id=1" || got.WeChatApp == nil {
		t.Fatalf("checkout %+v", got)
	}
	// A pending trade the provider knows nothing of yet does not move.
	got, o, events := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyTrade(domain.TradeState{Status: domain.Processing, ID: "t1"}, now)
	})
	writtest.AssertNames(t, events)
	if got.Status != domain.Processing || got.ProviderTrade != "t1" || !o.Changed {
		t.Fatalf("paying %+v", got)
	}
	got, o, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyTrade(domain.TradeState{Status: domain.Succeeded}, now)
	})
	writtest.AssertNames(t, events, "payment.succeeded")
	if !o.Succeeded || got.CodeURL != "" || got.JSAPI != nil || got.OrderString != "" || got.WeChatApp != nil || got.ProviderTrade != "t1" {
		t.Fatalf("paid %+v", got)
	}
	if _, ok := got.ApplyCheckout(domain.Checkout{RedirectURL: "x"}, now); ok {
		t.Error("checkout of a payment that succeeded")
	}

	q := saved(t, repo, domain.RequiresPayment)
	got, _, events = change(t, repo, q.ID(), func(p *domain.Payment) domain.Outcome {
		p.RedirectURL, p.OrderString = "https://cashier", "app_id=1"
		return p.ApplyTrade(domain.TradeState{Status: domain.Canceled, Failed: true, State: "PAYERROR"}, now)
	})
	writtest.AssertNames(t, events, "payment.canceled", "payment.failed")
	if got.FailureCode != "PAYERROR" || got.RedirectURL != "" || got.OrderString != "" {
		t.Fatalf("failed %+v", got)
	}
	pending := saved(t, repo, domain.Pending)
	got, _, _ = change(t, repo, pending.ID(), func(p *domain.Payment) domain.Outcome {
		return p.ApplyTrade(domain.TradeState{Status: domain.RequiresPayment}, now)
	})
	if got.Status != domain.Pending {
		t.Fatalf("not submitted %+v", got)
	}
}

func TestRejectCancelAndFee(t *testing.T) {
	repo := writtest.NewRepo[domain.Payment]("payment")
	p := saved(t, repo, domain.Pending)
	got, _, events := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		if !p.Reject("card_declined", "No", now) {
			t.Error("not rejected")
		}
		return domain.Outcome{}
	})
	writtest.AssertNames(t, events, "payment.canceled")
	if got.Status != domain.Canceled || got.FailureCode != "card_declined" || !got.CheckedAt.Equal(now) {
		t.Fatalf("rejected %+v", got)
	}
	if got.Reject("x", "y", now) || got.CancelPending(now) {
		t.Error("a canceled payment changed")
	}
	q := saved(t, repo, domain.Pending)
	_, _, events = change(t, repo, q.ID(), func(p *domain.Payment) domain.Outcome {
		if !p.CancelPending(now) {
			t.Error("not canceled")
		}
		return domain.Outcome{}
	})
	writtest.AssertNames(t, events, "payment.canceled")
	if !got.RecordFee(30, now) || got.Fee != 30 || got.RecordFee(40, now) {
		t.Fatalf("fee %+v", got)
	}
}

func TestSettleRefund(t *testing.T) {
	repo := writtest.NewRepo[domain.Payment]("payment")
	p := saved(t, repo, domain.Succeeded)
	rf := domain.Refund{ID: "re_1", PaymentID: p.ID(), Amount: 400, Status: domain.RefundPending}
	got, _, events := change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		p.SettleRefund(&rf, domain.RefundSucceeded, "", now)
		return domain.Outcome{}
	})
	writtest.AssertNames(t, events, "refund.succeeded")
	e, _ := writtest.Find[*domain.Event](events)
	if got.AmountRefunded != 400 || rf.Status != domain.RefundSucceeded || e.Refund.Status != domain.RefundSucceeded ||
		e.Payment.AmountRefunded != 400 || e.AggregateID() != p.ID() {
		t.Fatalf("refunded %+v %+v", got, e)
	}
	other := domain.Refund{ID: "re_2", PaymentID: p.ID(), Amount: 100, Status: domain.RefundPending}
	got, _, events = change(t, repo, p.ID(), func(p *domain.Payment) domain.Outcome {
		p.SettleRefund(&other, domain.RefundCanceled, "", now)
		return domain.Outcome{}
	})
	writtest.AssertNames(t, events, "refund.failed")
	if got.AmountRefunded != 400 || other.FailureReason != "canceled" {
		t.Fatalf("failed %+v %+v", got, other)
	}
}

func subscription(t *testing.T, repo *writtest.Repo[domain.Subscription, *domain.Subscription]) domain.Subscription {
	t.Helper()
	s := domain.NewSubscription("shop", domain.SubscriptionRequest{Customer: "alice", Plan: "pro", Flow: domain.IntentFlow, IdempotencyKey: "k1"}, now)
	if err := repo.Save(t.Context(), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// changeSubscription runs a change of a stored subscription as a command
// that records the events it commits.
func changeSubscription(t *testing.T, repo *writtest.Repo[domain.Subscription, *domain.Subscription], id string, fn func(*domain.Subscription) error) (domain.Subscription, []writ.Event, error) {
	t.Helper()
	var rec writtest.Recorder
	cmd := writ.NewCommand("test.Change", writ.Func[string, domain.Subscription](func(ctx context.Context, id string) (domain.Subscription, error) {
		s, err := repo.Load(ctx, id)
		if err != nil {
			return domain.Subscription{}, err
		}
		if err := fn(s); err != nil {
			return domain.Subscription{}, err
		}
		return *s, repo.Save(ctx, s)
	}), rec.Middleware())
	s, err := cmd.Handle(t.Context(), id)
	return s, rec.Take(), err
}

func TestApplySubscription(t *testing.T) {
	repo := writtest.NewRepo[domain.Subscription]("subscription")
	s := subscription(t, repo)
	end := now.AddDate(0, 1, 0)
	st := domain.SubscriptionState{ID: "sub_s", Customer: "cus_1", Item: "si_1", Price: "price_pro", Plan: "pro",
		Status: domain.SubIncomplete, CurrentPeriodStart: now, CurrentPeriodEnd: end}
	invoice := func(domain.Subscription) (*domain.LatestInvoice, error) {
		return &domain.LatestInvoice{ID: "inv_1", Open: true, ClientSecret: "secret"}, nil
	}
	got, events, err := changeSubscription(t, repo, s.ID(), func(s *domain.Subscription) error {
		changed, err := s.Apply(st, now, invoice)
		if !changed {
			t.Error("not changed")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	writtest.AssertNames(t, events, "subscription.created")
	if got.Status != domain.SubIncomplete || got.ClientSecret != "secret" || got.LatestInvoice != "inv_1" || !got.CurrentPeriodEnd.Equal(end) {
		t.Fatalf("created %+v", got)
	}

	// Paid: the invoice's events follow the subscription's.
	st.Status = domain.SubActive
	got, events, err = changeSubscription(t, repo, s.ID(), func(s *domain.Subscription) error {
		if _, err := s.Apply(st, now, func(domain.Subscription) (*domain.LatestInvoice, error) {
			return &domain.LatestInvoice{ID: "inv_1"}, nil
		}); err != nil {
			return err
		}
		s.TellInvoice(event.InvoicePaid, domain.Invoice{ID: "inv_1", Status: domain.InvoicePaid}, &domain.Payment{Root: writ.NewRoot("pay_1")}, now)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	writtest.AssertNames(t, events, "subscription.updated", "invoice.paid")
	if got.ClientSecret != "" {
		t.Fatalf("paid %+v", got)
	}
	paid, _ := writtest.Find[*domain.Event](events[1:])
	if paid.Invoice.ID != "inv_1" || paid.Payment.ID() != "pay_1" || paid.Subscription.Status != domain.SubActive || paid.AggregateID() != s.ID() {
		t.Fatalf("invoice.paid %+v", paid)
	}

	// An invoice that cannot be recorded leaves the subscription as it was.
	st.Status = domain.SubPastDue
	boom := errors.New("boom")
	if _, _, err := changeSubscription(t, repo, s.ID(), func(s *domain.Subscription) error {
		before := *s
		_, err := s.Apply(st, now, func(domain.Subscription) (*domain.LatestInvoice, error) { return nil, boom })
		if s.Status != before.Status || len(s.PullEvents()) != 0 {
			t.Errorf("failed apply changed %+v", s)
		}
		return err
	}); !errors.Is(err, boom) {
		t.Fatalf("invoice failure %v", err)
	}

	// Canceled at Stripe: it ends, once.
	st.Status = domain.SubCanceled
	st.CanceledAt = now
	_, events, err = changeSubscription(t, repo, s.ID(), func(s *domain.Subscription) error {
		_, err := s.Apply(st, now, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	writtest.AssertNames(t, events, "subscription.canceled")
	st.Status = domain.SubActive
	got, events, _ = changeSubscription(t, repo, s.ID(), func(s *domain.Subscription) error {
		_, err := s.Apply(st, now, nil)
		return err
	})
	writtest.AssertNames(t, events)
	if got.Status != domain.SubCanceled || got.CancelAtPeriodEnd {
		t.Fatalf("ended %+v", got)
	}
}

func TestSubscriptionSessionAndEnd(t *testing.T) {
	repo := writtest.NewRepo[domain.Subscription]("subscription")
	s := subscription(t, repo)
	got, events, _ := changeSubscription(t, repo, s.ID(), func(s *domain.Subscription) error {
		if !s.ApplySession(domain.SessionState{ID: "cs_1", URL: "https://checkout", Open: true}, now) {
			t.Error("not changed")
		}
		return nil
	})
	writtest.AssertNames(t, events)
	if got.Status != domain.SubIncomplete || got.CheckoutURL != "https://checkout" {
		t.Fatalf("open %+v", got)
	}
	got, events, _ = changeSubscription(t, repo, s.ID(), func(s *domain.Subscription) error {
		s.ApplySession(domain.SessionState{ID: "cs_1", Expired: true}, now)
		return nil
	})
	writtest.AssertNames(t, events, "subscription.canceled")
	if got.Status != domain.SubIncompleteExpired || got.CheckoutURL != "" || !got.CanceledAt.Equal(now) {
		t.Fatalf("expired %+v", got)
	}
	if got.EndPending(now) {
		t.Error("an ended subscription ended again")
	}

	p := subscription(t, repo)
	_, events, _ = changeSubscription(t, repo, p.ID(), func(s *domain.Subscription) error {
		if !s.EndPending(now) {
			t.Error("pending not ended")
		}
		return nil
	})
	writtest.AssertNames(t, events, "subscription.canceled")

	trial := p.TrialEnding(now)
	if trial.Type() != event.SubscriptionTrialEnding || trial.AggregateID() != p.ID() || trial.AggregateVersion() != 0 || trial.Subscription.ID() != p.ID() {
		t.Fatalf("trial ending %+v", trial)
	}
}

// One that is claimed is at Stripe, though nothing else is known of it yet.
func TestEndPendingLeavesAClaimedOne(t *testing.T) {
	s := domain.Subscription{Status: domain.SubPending, StripeSubscription: "sub_1"}
	if s.Settled() || s.EndPending(time.Now()) || s.Status != domain.SubPending {
		t.Fatalf("%+v", s)
	}
	s.StripeSubscription = ""
	if !s.EndPending(time.Now()) || s.Status != domain.SubCanceled {
		t.Fatalf("%+v", s)
	}
}
