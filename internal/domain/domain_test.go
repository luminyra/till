package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

func valid() domain.PaymentRequest {
	return domain.PaymentRequest{Customer: "user-1", Purpose: domain.Order, Amount: 1999, Currency: " usd ",
		IdempotencyKey: "order-42", Metadata: map[string]string{"order": "42"}}
}

func TestValidate(t *testing.T) {
	r := valid()
	r.Normalize()
	if r.Currency != "USD" || r.Flow != domain.IntentFlow {
		t.Fatalf("Normalize: %+v", r)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*domain.PaymentRequest){
		"customer":    func(r *domain.PaymentRequest) { r.Customer = "a b" },
		"purpose":     func(r *domain.PaymentRequest) { r.Purpose = "gift" },
		"flow":        func(r *domain.PaymentRequest) { r.Flow = "wire" },
		"zero":        func(r *domain.PaymentRequest) { r.Amount = 0 },
		"huge":        func(r *domain.PaymentRequest) { r.Amount = 100_000_000 },
		"currency":    func(r *domain.PaymentRequest) { r.Currency = "US" },
		"key":         func(r *domain.PaymentRequest) { r.IdempotencyKey = "" },
		"description": func(r *domain.PaymentRequest) { r.Description = strings.Repeat("x", 501) },
		"reference":   func(r *domain.PaymentRequest) { r.Reference = "\xff" },
		"email":       func(r *domain.PaymentRequest) { r.ReceiptEmail = "nobody" },
		"checkout":    func(r *domain.PaymentRequest) { r.Flow = domain.CheckoutFlow },
		"cancel url": func(r *domain.PaymentRequest) {
			r.Flow, r.SuccessURL, r.CancelURL = domain.CheckoutFlow, "https://a/", "ftp://b"
		},
		"till metadata": func(r *domain.PaymentRequest) { r.Metadata = map[string]string{"till_payment": "x"} },
		"bracket":       func(r *domain.PaymentRequest) { r.Metadata = map[string]string{"a[b]": "x"} },
		"many": func(r *domain.PaymentRequest) {
			r.Metadata = map[string]string{}
			for i := range 41 {
				r.Metadata[strings.Repeat("k", i+1)] = "v"
			}
		},
	}
	for name, change := range cases {
		r := valid()
		r.Normalize()
		change(&r)
		err := r.Validate()
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: %v; want ErrInvalid", name, err)
			continue
		}
		if public, ok := errs.Public.Outer(err); !ok || public == "" {
			t.Errorf("%s: no public message", name)
		}
	}
	ok := valid()
	ok.Normalize()
	ok.Flow, ok.SuccessURL, ok.CancelURL, ok.ReceiptEmail = domain.CheckoutFlow, "http://localhost:3000/ok", "https://shop.example/cancel", "a@b.co"
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestHash(t *testing.T) {
	a, b := valid(), valid()
	if a.Hash() != b.Hash() {
		t.Fatal("equal requests hash apart")
	}
	b.Metadata = map[string]string{"order": "43"}
	if a.Hash() == b.Hash() {
		t.Fatal("other metadata hashes alike")
	}
	b = valid()
	b.Amount++
	if a.Hash() == b.Hash() {
		t.Fatal("other amount hashes alike")
	}
}

func TestPayment(t *testing.T) {
	r := valid()
	r.Normalize()
	now := time.Now()
	p := domain.NewPayment("app", r, now)
	r.Metadata["order"] = "changed"
	if !strings.HasPrefix(p.ID, "pay_") || len(p.ID) != 30 || p.Status != domain.Pending || p.Metadata["order"] != "42" || p.RequestHash == "" {
		t.Fatalf("NewPayment: %+v", p)
	}
	if p.Refundable(0) != 0 {
		t.Fatal("a pending payment is refundable")
	}
	p.Status, p.AmountRefunded = domain.Succeeded, 500
	if got := p.Refundable(400); got != 1999-900 {
		t.Fatalf("Refundable = %d", got)
	}
	if got := p.Refundable(5000); got != 0 {
		t.Fatalf("Refundable = %d", got)
	}
	if !domain.Succeeded.Final() || !domain.Canceled.Final() || domain.Processing.Final() {
		t.Fatal("Final")
	}
	if domain.RefundPending.Final() || !domain.RefundFailed.Final() {
		t.Fatal("refund Final")
	}
}

func TestNewID(t *testing.T) {
	seen := map[string]bool{}
	prev := ""
	for range 1000 {
		id := domain.NewID("x_")
		if seen[id] || len(id) != 28 || strings.Trim(id[2:], "0123456789abcdefghjkmnpqrstvwxyz") != "" {
			t.Fatalf("NewID = %q", id)
		}
		if id[:12] < prev[:min(12, len(prev))] {
			t.Fatalf("%s sorts before %s", id, prev)
		}
		seen[id], prev = true, id
	}
}

func TestFail(t *testing.T) {
	err := domain.Fail(domain.ErrNotFound, "", "payment %s", "pay_1")
	if !errors.Is(err, domain.ErrNotFound) || !strings.Contains(err.Error(), "pay_1") {
		t.Fatal(err)
	}
	if code, _ := errs.Code.Outer(err); code != "TILL_NOT_FOUND" {
		t.Fatalf("code %q", code)
	}
	if public, _ := errs.Public.Outer(err); public != "No such payment, refund, spend, plan, subscription or invoice." {
		t.Fatalf("public %q", public)
	}
	err = domain.Fail(domain.ErrForbidden, "Only backends.", "x")
	if public, _ := errs.Public.Outer(err); public != "Only backends." {
		t.Fatalf("public %q", public)
	}
}

func TestLedgerAccounts(t *testing.T) {
	accounts := domain.Accounts("USD")
	if len(accounts) != 8 || accounts[0].ID != "stripe:USD" || accounts[0].Normal != book.Debit {
		t.Fatalf("Accounts: %+v", accounts)
	}
	c := domain.CreditAccount("app", "user:1", "USD")
	if c.ID != "credit:app:user:1:USD" || !c.NoOverdraft || c.Normal != book.Credit {
		t.Fatalf("CreditAccount: %+v", c)
	}
	if domain.SpendTransfer("app", "s1") != "spend:app:s1" || domain.Account("fees", "EUR") != "fees:EUR" {
		t.Fatal("IDs")
	}
	now := time.Now()
	tr := book.Transfer{Amount: 50, Currency: "USD", CapturedAmount: 30, Metadata: map[string]string{"customer": "u", "description": "d"}, CreatedAt: now}
	for state, want := range map[book.State]domain.SpendStatus{
		book.Posted: domain.SpendPosted, book.Pending: domain.SpendHeld, book.Captured: domain.SpendCaptured,
		book.Released: domain.SpendReleased, book.Expired: domain.SpendExpired,
	} {
		tr.State = state
		s := domain.SpendOf("app", "s1", tr)
		if s.Status != want || s.Customer != "u" || s.Description != "d" || s.CapturedAmount != 30 || s.ID != "s1" {
			t.Errorf("SpendOf(%s) = %+v", state, s)
		}
	}
}

func TestSubscriptionRequest(t *testing.T) {
	ok := domain.SubscriptionRequest{Customer: "alice", Plan: "pro.monthly", Flow: domain.IntentFlow, IdempotencyKey: "s1"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*domain.SubscriptionRequest){
		"customer": func(r *domain.SubscriptionRequest) { r.Customer = "" },
		"plan":     func(r *domain.SubscriptionRequest) { r.Plan = "a b" },
		"flow":     func(r *domain.SubscriptionRequest) { r.Flow = "card" },
		"key":      func(r *domain.SubscriptionRequest) { r.IdempotencyKey = "" },
		"trial":    func(r *domain.SubscriptionRequest) { r.TrialDays = 731 },
		"ref":      func(r *domain.SubscriptionRequest) { r.Reference = strings.Repeat("r", 201) },
		"checkout": func(r *domain.SubscriptionRequest) { r.Flow = domain.CheckoutFlow },
		"metadata": func(r *domain.SubscriptionRequest) { r.Metadata = map[string]string{"till_x": "1"} },
	}
	for name, change := range bad {
		r := ok
		change(&r)
		if err := r.Validate(); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := ok
	other.Metadata = map[string]string{"a": "1"}
	if ok.Hash() == other.Hash() || ok.Hash() != ok.Hash() {
		t.Fatal("hash")
	}
	sub := domain.NewSubscription("shop", ok, time.Unix(100, 0))
	if !strings.HasPrefix(sub.ID, "sub_") || sub.Status != domain.SubPending || sub.RequestHash != ok.Hash() {
		t.Fatalf("new %+v", sub)
	}
	if !domain.SubCanceled.Final() || !domain.SubIncompleteExpired.Final() || domain.SubPastDue.Final() {
		t.Fatal("final")
	}
}

func TestInvoiceStatus(t *testing.T) {
	cases := []struct{ from, to, want domain.InvoiceStatus }{
		{domain.InvoiceOpen, domain.InvoicePaid, domain.InvoicePaid},
		{domain.InvoicePaid, domain.InvoiceOpen, domain.InvoicePaid},
		{domain.InvoiceUncollectible, domain.InvoicePaid, domain.InvoicePaid},
		{domain.InvoiceUncollectible, domain.InvoiceOpen, domain.InvoiceUncollectible},
		{domain.InvoiceVoid, domain.InvoicePaid, domain.InvoiceVoid},
		{"", domain.InvoiceOpen, domain.InvoiceOpen},
	}
	for _, c := range cases {
		if got := c.from.Next(c.to); got != c.want {
			t.Errorf("%s then %s = %s; want %s", c.from, c.to, got, c.want)
		}
	}
	if !domain.InvoicePaid.Final() || domain.InvoiceUncollectible.Final() {
		t.Fatal("final")
	}
}
