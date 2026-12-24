package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/errs"
	"github.com/luminyra/mark"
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

func TestProviderFlows(t *testing.T) {
	cny := func(f domain.Flow) domain.PaymentRequest {
		r := valid()
		r.Currency, r.Flow = "cny", f
		r.Normalize()
		return r
	}
	for f, want := range map[domain.Flow]domain.Provider{
		domain.IntentFlow: domain.Stripe, domain.CheckoutFlow: domain.Stripe, domain.AlipayPage: domain.Alipay,
		domain.AlipayWap: domain.Alipay, domain.WeChatNative: domain.WeChatPay, domain.WeChatH5: domain.WeChatPay,
		domain.WeChatJSAPI: domain.WeChatPay, domain.AlipayApp: domain.Alipay, domain.WeChatMiniProgram: domain.WeChatPay,
		domain.WeChatApp: domain.WeChatPay, "wire": "",
	} {
		if got := f.Provider(); got != want {
			t.Errorf("%s: provider %q, want %q", f, got, want)
		}
	}
	for _, f := range []domain.Flow{domain.AlipayPage, domain.AlipayWap, domain.AlipayApp, domain.WeChatNative, domain.WeChatApp} {
		if err := cny(f).Validate(); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	h5 := cny(domain.WeChatH5)
	h5.ClientIP = "203.0.113.7"
	jsapi := cny(domain.WeChatJSAPI)
	jsapi.PayerOpenID = "oUpF8uMuAJO_M2pxb1Q9zNjWeS6o"
	mini := cny(domain.WeChatMiniProgram)
	mini.PayerOpenID = "o6zAJs_1"
	page := cny(domain.AlipayPage)
	page.SuccessURL = "https://shop.example/paid"
	for _, r := range []domain.PaymentRequest{h5, jsapi, mini, page} {
		if err := r.Validate(); err != nil {
			t.Errorf("%s: %v", r.Flow, err)
		}
	}
	bad := map[string]domain.PaymentRequest{}
	usd := cny(domain.AlipayPage)
	usd.Currency = "USD"
	bad["usd"] = usd
	bad["h5 without ip"] = cny(domain.WeChatH5)
	noZone := h5
	noZone.ClientIP = "fe80::1%eth0"
	bad["h5 zone"] = noZone
	bad["jsapi without openid"] = cny(domain.WeChatJSAPI)
	bad["mini program without openid"] = cny(domain.WeChatMiniProgram)
	strayApp := cny(domain.WeChatApp)
	strayApp.PayerOpenID = "o1"
	bad["openid in an app"] = strayApp
	stray := page
	stray.PayerOpenID = "o1"
	bad["openid elsewhere"] = stray
	plain := page
	plain.SuccessURL = "ftp://shop"
	bad["return url"] = plain
	for name, r := range bad {
		if err := r.Validate(); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: %v; want ErrInvalid", name, err)
		}
	}
	p := domain.NewPayment("shop", h5, time.Now())
	if p.Provider != domain.WeChatPay || p.ClientIP != "203.0.113.7" || p.ProviderID() != "" {
		t.Fatalf("NewPayment: %+v", p)
	}
	p.ProviderTrade = "4200001"
	if p.ProviderID() != "4200001" {
		t.Fatal("ProviderID")
	}
	// The client's address is not part of the request: a retry may come
	// from another. The openid is.
	other := h5
	other.ClientIP = "198.51.100.1"
	if other.Hash() != h5.Hash() {
		t.Fatal("client_ip changes the hash")
	}
	if jsapi.Hash() == cny(domain.WeChatJSAPI).Hash() {
		t.Fatal("payer_openid does not change the hash")
	}
	if (domain.Refund{ProviderRefund: "50300"}).ProviderID() != "50300" || (domain.Refund{StripeRefund: "re_1"}).ProviderID() != "re_1" {
		t.Fatal("Refund.ProviderID")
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
	if !strings.HasPrefix(p.ID(), "pay_") || len(p.ID()) != 30 || p.Status != domain.Pending || p.Metadata["order"] != "42" || p.RequestHash == "" {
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

// New IDs keep the form and the order of those stored before till took them
// from mark, so that both live side by side.
func TestNewID(t *testing.T) {
	const old = "pay_01mafqj5fvy6wdxgr1dswagxrf"
	prev := old
	for range 1000 {
		id := domain.NewID("pay")
		kind, _, err := mark.DecodeTypeID(id)
		if err != nil || kind != "pay" || len(id) != len(old) {
			t.Fatalf("NewID = %q: %v", id, err)
		}
		if id <= prev {
			t.Fatalf("%s does not sort after %s", id, prev)
		}
		prev = id
	}
	if kind, u, err := mark.DecodeTypeID(old); err != nil || kind != "pay" || u.String()[:13] != "01a29f79-15fb" {
		t.Fatalf("an old ID: %s %s %v", kind, u, err)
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

func TestRefundRequestID(t *testing.T) {
	for _, c := range []struct {
		r    domain.Refund
		want string
	}{
		{domain.Refund{ID: "re_1", IdempotencyKey: "order-7"}, "re_1"},
		{domain.Refund{ID: "re_1", IdempotencyKey: "a:b:c"}, "re_1"},
		{domain.Refund{ID: "re_1", External: true, IdempotencyKey: domain.ExternalRefundKey(domain.WeChatPay, "pay_1", "BO:1")}, "BO:1"},
		{domain.Refund{ID: "re_1", External: true, IdempotencyKey: "re_stripe"}, "re_1"},
	} {
		if got := c.r.RequestID(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

func TestLedgerAccounts(t *testing.T) {
	accounts := domain.Accounts("USD")
	if len(accounts) != 14 || accounts[0].ID != "stripe:USD" || accounts[0].Normal != book.Debit ||
		accounts[8].ID != "alipay:USD" || accounts[9].ID != "wechatpay:USD" || accounts[9].Normal != book.Debit ||
		accounts[10].ID != "opening:USD" || accounts[11].ID != "packs:USD" || accounts[12].ID != "expired:USD" ||
		accounts[12].Normal != book.Credit || accounts[13].ID != "appstore:USD" || accounts[13].Normal != book.Debit {
		t.Fatalf("Accounts: %+v", accounts)
	}
	if domain.BalanceAccount(domain.Alipay, "CNY") != "alipay:CNY" || domain.BalanceAccount("", "USD") != "stripe:USD" {
		t.Fatal("BalanceAccount")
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
	if !strings.HasPrefix(sub.ID(), "sub_") || sub.Status != domain.SubPending || sub.RequestHash != ok.Hash() {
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

// The URLs a customer is sent back to are https, or http on this machine
// alone: a host that only starts like localhost is someone else's.
func TestReturnURLs(t *testing.T) {
	for url, want := range map[string]bool{
		"https://shop.example/ok?session={CHECKOUT_SESSION_ID}": true,
		"http://localhost:3000/ok":                              true,
		"http://127.0.0.1/ok":                                   true,
		"http://[::1]:3000/ok":                                  true,
		"http://localhost.evil.com/ok":                          false,
		"http://127.0.0.1.evil.com/ok":                          false,
		"http://localhost@evil.com/ok":                          false,
		"https://user:password@shop.example/ok":                 false,
		"http://shop.example/ok":                                false,
		"https://":                                              false,
		"https://" + strings.Repeat("a", 2048):                  false,
	} {
		pay := valid()
		pay.Normalize()
		pay.Flow, pay.SuccessURL = domain.CheckoutFlow, url
		sub := domain.SubscriptionRequest{Customer: "user-1", Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "k", SuccessURL: url}
		for name, err := range map[string]error{"payment": pay.Validate(), "subscription": sub.Validate()} {
			if want && err != nil || !want && !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("%s with success_url %.60s: %v", name, url, err)
			}
		}
	}
}
