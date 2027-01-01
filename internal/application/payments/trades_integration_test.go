//go:build integration

package payments_test

import (
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/dove/outbox"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/notify"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/wechatpay"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
	"github.com/luminyra/till/internal/application/payments"
	trade "github.com/luminyra/till/internal/application/payments/provider"
	"github.com/luminyra/till/internal/domain"
)

// china is till configured for China alone: Alipay and WeChat Pay, no
// Stripe.
type china struct {
	*env
	alipay *alipaytest.Server
	wechat *wechatpaytest.Server
	ach    provider.Channel
	wch    provider.Channel
}

func newChina(t *testing.T, bills ...domain.Provider) *china {
	t.Helper()
	return newChinaWith(t, nil, bills...)
}

func newChinaWith(t *testing.T, plans []domain.Plan, bills ...domain.Provider) *china {
	t.Helper()
	db := casktest.Open(t, "TILL_TEST_DATABASE_URL", migrations.FS)
	clk := newClock(time.Now().UTC().Truncate(time.Second))
	ali := alipaytest.New()
	t.Cleanup(ali.Close)
	ali.Now = clk.Now
	wx := wechatpaytest.New()
	t.Cleanup(wx.Close)
	wx.Now = clk.Now
	ledger, err := book.New(db, book.Config{Prefix: "book", Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	box, err := outbox.New(db.Pool(), outbox.Config{Table: "till_events", Dialect: outbox.Postgres})
	if err != nil {
		t.Fatal(err)
	}
	queue, err := hail.NewQueue(db.Pool(), hail.QueueConfig{Table: "till_webhooks", TxOf: db.TxOf})
	if err != nil {
		t.Fatal(err)
	}
	st := persistence.New(db).Strict()
	events := notify.Events{Outbox: box, Publish: true, Prefix: event.DefaultSubjectPrefix,
		Webhooks: queue, HasWebhook: func(app string, _ event.Type) bool { return app == "shop" }}
	acfg := ali.Config()
	acfg.Now = clk.Now
	wcfg := wx.Config()
	wcfg.Now = clk.Now
	ach, wch := mustChannel(alipay.New(acfg)), mustChannel(wechatpay.New(wcfg))
	push := &pushes{}
	settings := payments.Settings{Rules: domain.Rules{Currencies: []string{"CNY"}}, Channels: map[domain.Provider]trade.Channel{domain.Alipay: ach, domain.WeChatPay: wch}, Bills: map[domain.Provider]bool{},
		Apps: map[string]payments.App{"shop": {TopUpCurrencies: []string{"CNY"}, TopUpMin: 100, TopUpMax: 100_000,
			Packs: []domain.Pack{{ID: "points", Name: "Points", Amount: 1000, Currency: "CNY", Credit: 100, CreditCurrency: "PTS"}}, Plans: plans}}}
	for _, p := range bills {
		settings.Bills[p] = true
	}
	svc := payments.New(payments.Deps{Store: st, Ledger: ledger, Settings: payments.Fixed(settings), Commit: notify.Commit(db, events), Now: clk.Now,
		Logger: slog.New(slog.DiscardHandler), Push: push}, payments.Config{})
	e := &env{t: t, ctx: t.Context(), db: db, svc: svc, ledger: ledger, store: st, clock: clk, push: push}
	return &china{env: e, alipay: ali, wechat: wx, ach: ach, wch: wch}
}

func mustChannel[C provider.Channel](ch C, err error) provider.Channel {
	if err != nil {
		panic(err)
	}
	return ch
}

func (c *china) create(caller payments.Caller, flow domain.Flow, key string, amount int64, purpose domain.Purpose) domain.Payment {
	c.t.Helper()
	r := domain.PaymentRequest{Customer: "alice", Purpose: purpose, Flow: flow, Amount: amount, Currency: "cny",
		IdempotencyKey: key, Description: "持续优化包"}
	switch flow {
	case domain.WeChatH5:
		r.ClientIP = "203.0.113.7"
	case domain.WeChatJSAPI, domain.WeChatMiniProgram:
		r.PayerOpenID = "oUpF8uMuAJO_M2pxb1Q9zNjWeS6o"
	}
	p, err := c.svc.CreatePayment(c.ctx, caller, r)
	if err != nil {
		c.t.Fatalf("create %s: %v", key, err)
	}
	return p
}

// notifyWeChat delivers WeChat Pay's notification of a payment.
func (c *china) notifyWeChat(id string) {
	c.t.Helper()
	h, body := c.wechat.Notification(id)
	n, err := c.wch.ParseNotification(h, body)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.svc.HandleNotification(c.ctx, domain.WeChatPay, n); err != nil {
		c.t.Fatal(err)
	}
}

func (c *china) notifyAlipay(id string) {
	c.t.Helper()
	n, err := c.ach.ParseNotification(nil, c.alipay.Notification(id))
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.svc.HandleNotification(c.ctx, domain.Alipay, n); err != nil {
		c.t.Fatal(err)
	}
}

func TestChinaWeChatPayLifecycle(t *testing.T) {
	c := newChina(t)
	p := c.create(backend, domain.WeChatNative, "order-1", 29900, domain.Order)
	if p.Status != domain.RequiresPayment || p.Provider != domain.WeChatPay || p.CodeURL == "" || p.ExpiresAt.IsZero() {
		t.Fatalf("created: %+v", p)
	}
	// The same key returns the same payment, and the same trade.
	again := c.create(backend, domain.WeChatNative, "order-1", 29900, domain.Order)
	if again.ID() != p.ID() || again.CodeURL != p.CodeURL {
		t.Fatalf("again: %+v", again)
	}
	if _, err := c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.WeChatNative,
		Amount: 1, Currency: "CNY", IdempotencyKey: "order-1"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflict: %v", err)
	}
	// A forged notification is refused before till looks at it.
	h, body := c.wechat.Notification(p.ID())
	h.Set("Wechatpay-Signature", "AAAA")
	if _, err := c.wch.ParseNotification(h, body); !errors.Is(err, provider.ErrInvalidNotification) {
		t.Fatalf("forged: %v", err)
	}
	// A notification of a trade not paid moves nothing: the provider is
	// the truth.
	c.notifyWeChat(p.ID())
	if got := c.payment(p.ID()); got.Status != domain.RequiresPayment {
		t.Fatalf("unpaid: %s", got.Status)
	}
	if err := c.wechat.Pay(p.ID()); err != nil {
		t.Fatal(err)
	}
	c.notifyWeChat(p.ID())
	got := c.payment(p.ID())
	if got.Status != domain.Succeeded || got.ProviderTrade == "" || got.CodeURL != "" || got.SucceededAt.IsZero() {
		t.Fatalf("paid: %+v", got)
	}
	if c.balance("wechatpay:CNY") != 29900 || c.balance("sales:CNY") != 29900 || c.balance("stripe:CNY") != 0 {
		t.Fatalf("ledger: wechatpay %d sales %d", c.balance("wechatpay:CNY"), c.balance("sales:CNY"))
	}
	// Told again, it is posted once.
	c.notifyWeChat(p.ID())
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if c.balance("wechatpay:CNY") != 29900 {
		t.Fatalf("posted twice: %d", c.balance("wechatpay:CNY"))
	}
	if events := c.events("shop"); !slices.Equal(events, []string{"payment.succeeded"}) {
		t.Fatalf("events %v", events)
	}
	if _, err := c.svc.CancelPayment(c.ctx, backend, p.ID()); !errors.Is(err, domain.ErrNotCancelable) {
		t.Fatalf("cancel paid: %v", err)
	}

	// A partial refund, which WeChat Pay settles later.
	rf, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 9900, IdempotencyKey: "r1", Reason: "requested_by_customer"})
	if err != nil || rf.Status != domain.RefundPending || rf.ProviderRefund == "" {
		t.Fatalf("refund: %+v %v", rf, err)
	}
	if again, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 9900, IdempotencyKey: "r1", Reason: "requested_by_customer"}); err != nil || again.ID != rf.ID {
		t.Fatalf("refund again: %+v %v", again, err)
	}
	c.wechat.SetRefundStatus(rf.ID, "SUCCESS")
	h, body = c.wechat.RefundNotification(rf.ID)
	n, err := c.wch.ParseNotification(h, body)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.svc.HandleNotification(c.ctx, domain.WeChatPay, n); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.store.Refund(c.ctx, rf.ID, false); got.Status != domain.RefundSucceeded {
		t.Fatalf("refund settled: %+v", got)
	}
	if c.balance("wechatpay:CNY") != 20000 || c.balance("refunds:CNY") != 9900 || c.payment(p.ID()).AmountRefunded != 9900 {
		t.Fatalf("refund ledger: %d %d", c.balance("wechatpay:CNY"), c.balance("refunds:CNY"))
	}
	// A refund WeChat Pay closes fails.
	rf2, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), IdempotencyKey: "r2"})
	if err != nil || rf2.Amount != 20000 {
		t.Fatalf("refund the rest: %+v %v", rf2, err)
	}
	c.wechat.SetRefundStatus(rf2.ID, "CLOSED")
	c.clock.Add(11 * time.Minute)
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.store.Refund(c.ctx, rf2.ID, false); got.Status != domain.RefundFailed {
		t.Fatalf("closed refund: %+v", got)
	}
	if c.balance("wechatpay:CNY") != 20000 {
		t.Fatalf("a failed refund moved money: %d", c.balance("wechatpay:CNY"))
	}
	if events := c.events("shop"); !slices.Equal(events, []string{"payment.succeeded", "refund.succeeded", "refund.failed"}) {
		t.Fatalf("events %v", events)
	}
}

func TestChinaApps(t *testing.T) {
	c := newChina(t)
	mini := c.create(backend, domain.WeChatMiniProgram, "mini", 100, domain.Order)
	if mini.JSAPI == nil || mini.JSAPI.AppID != wechatpaytest.MiniProgramAppID {
		t.Fatalf("mini program: %+v", mini)
	}
	app := c.create(backend, domain.WeChatApp, "app", 200, domain.Order)
	if app.WeChatApp == nil || app.WeChatApp.PartnerID != wechatpaytest.MerchantID || app.WeChatApp.Sign == "" {
		t.Fatalf("app: %+v", app)
	}
	// Asked again, the app gets parameters signed afresh for the same order.
	if again := c.create(backend, domain.WeChatApp, "app", 200, domain.Order); again.ID() != app.ID() || again.WeChatApp == nil ||
		again.WeChatApp.PrepayID != app.WeChatApp.PrepayID {
		t.Fatalf("app again: %+v", again)
	}
	ali := c.create(backend, domain.AlipayApp, "ali", 300, domain.Order)
	if ali.OrderString == "" || ali.RedirectURL != "" {
		t.Fatalf("alipay app: %+v", ali)
	}
	// The stored payment keeps them until it is paid.
	if got := c.payment(ali.ID()); got.OrderString != ali.OrderString {
		t.Fatalf("stored: %+v", got)
	}
	for _, id := range []string{mini.ID(), app.ID()} {
		if err := c.wechat.Pay(id); err != nil {
			t.Fatal(err)
		}
		c.notifyWeChat(id)
	}
	if _, err := c.alipay.OpenOrder(ali.OrderString); err != nil {
		t.Fatal(err)
	}
	if _, err := c.alipay.PayTrade(ali.ID()); err != nil {
		t.Fatal(err)
	}
	c.notifyAlipay(ali.ID())
	for _, id := range []string{mini.ID(), app.ID(), ali.ID()} {
		if got := c.payment(id); got.Status != domain.Succeeded || got.JSAPI != nil || got.WeChatApp != nil || got.OrderString != "" {
			t.Fatalf("paid: %+v", got)
		}
	}
	if c.balance("wechatpay:CNY") != 300 || c.balance("alipay:CNY") != 300 {
		t.Fatalf("ledger: %d %d", c.balance("wechatpay:CNY"), c.balance("alipay:CNY"))
	}
}

func TestChinaH5AndJSAPI(t *testing.T) {
	c := newChina(t)
	h5 := c.create(backend, domain.WeChatH5, "h5", 100, domain.Order)
	if h5.RedirectURL == "" || h5.ClientIP != "203.0.113.7" {
		t.Fatalf("h5: %+v", h5)
	}
	js := c.create(backend, domain.WeChatJSAPI, "js", 100, domain.Order)
	if js.JSAPI == nil || js.JSAPI.AppID != wechatpaytest.JSAPIAppID || js.JSAPI.PaySign == "" {
		t.Fatalf("jsapi: %+v", js)
	}
	// Asked again, JSAPI's parameters are signed afresh for the same
	// prepay_id.
	again := c.create(backend, domain.WeChatJSAPI, "js", 100, domain.Order)
	if again.JSAPI == nil || again.JSAPI.Package != js.JSAPI.Package {
		t.Fatalf("jsapi again: %+v", again)
	}
	// H5 needs the payer's address.
	if _, err := c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.WeChatH5,
		Amount: 1, Currency: "CNY", IdempotencyKey: "h5-no-ip"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("h5 without ip: %v", err)
	}
	// A user behind the gateway: the address the gateway signed is taken,
	// not the one the request names.
	gated := alice
	gated.ClientIP = "198.51.100.9"
	userH5, err := c.svc.CreatePayment(c.ctx, gated, domain.PaymentRequest{Purpose: domain.TopUp, Flow: domain.WeChatH5,
		Amount: 500, Currency: "CNY", IdempotencyKey: "user-h5", ClientIP: "10.0.0.1"})
	if err != nil || userH5.ClientIP != "198.51.100.9" {
		t.Fatalf("user h5: %+v %v", userH5, err)
	}
	if o, ok := c.wechat.Order(userH5.ID()); !ok || o.PayerIP != "198.51.100.9" {
		t.Fatalf("order of user h5: %+v", o)
	}
	// Other flows keep no address of the user.
	userNative, err := c.svc.CreatePayment(c.ctx, gated, domain.PaymentRequest{Purpose: domain.TopUp, Flow: domain.WeChatNative,
		Amount: 500, Currency: "CNY", IdempotencyKey: "user-native"})
	if err != nil || userNative.ClientIP != "" {
		t.Fatalf("user native: %+v %v", userNative, err)
	}
	// A user with an access token, whom no gateway vouches for, names it.
	userToken, err := c.svc.CreatePayment(c.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Flow: domain.WeChatH5,
		Amount: 500, Currency: "CNY", IdempotencyKey: "user-token-h5", ClientIP: "203.0.113.8"})
	if err != nil || userToken.ClientIP != "203.0.113.8" {
		t.Fatalf("user token h5: %+v %v", userToken, err)
	}
	// A backend's client_ip is its own, whatever the caller carries.
	backendGated := backend
	backendGated.ClientIP = "198.51.100.9"
	if p := c.create(backendGated, domain.WeChatH5, "backend-h5", 100, domain.Order); p.ClientIP != "203.0.113.7" {
		t.Fatalf("backend h5: %+v", p)
	}
}

func TestChinaAlipayTopUp(t *testing.T) {
	c := newChina(t)
	// A user tops up with Alipay's cashier for phones.
	p := c.create(alice, domain.AlipayWap, "top-1", 5000, domain.TopUp)
	if p.RedirectURL == "" || p.Provider != domain.Alipay {
		t.Fatalf("created: %+v", p)
	}
	// Before the customer opens the cashier Alipay has no trade, and the
	// poller waits.
	c.clock.Add(11 * time.Minute)
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if got := c.payment(p.ID()); got.Status != domain.RequiresPayment {
		t.Fatalf("not opened: %s", got.Status)
	}
	if _, err := c.alipay.Pay(p.RedirectURL); err != nil {
		t.Fatal(err)
	}
	c.notifyAlipay(p.ID())
	if got := c.payment(p.ID()); got.Status != domain.Succeeded || got.ProviderTrade == "" {
		t.Fatalf("paid: %+v", got)
	}
	if c.balance("credit:shop:alice:CNY") != 5000 || c.balance("alipay:CNY") != 5000 {
		t.Fatalf("credit %d alipay %d", c.balance("credit:shop:alice:CNY"), c.balance("alipay:CNY"))
	}
	// The same notification again is a duplicate.
	body := c.alipay.Notification(p.ID())
	n, _ := c.ach.ParseNotification(nil, body)
	for range 2 {
		if err := c.svc.HandleNotification(c.ctx, domain.Alipay, n); err != nil {
			t.Fatal(err)
		}
	}
	// A notification naming a payment of the other provider changes
	// nothing.
	if err := c.svc.HandleNotification(c.ctx, domain.WeChatPay, provider.Notification{ID: "x", OrderID: p.ID()}); err != nil {
		t.Fatal(err)
	}
	// Alipay refunds at once; a top-up's refund takes the credit back.
	rf, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 2000, IdempotencyKey: "r1"})
	if err != nil || rf.Status != domain.RefundSucceeded {
		t.Fatalf("refund: %+v %v", rf, err)
	}
	if c.balance("credit:shop:alice:CNY") != 3000 || c.balance("alipay:CNY") != 3000 {
		t.Fatalf("after refund: credit %d alipay %d", c.balance("credit:shop:alice:CNY"), c.balance("alipay:CNY"))
	}
	// Spent credit cannot be refunded.
	if _, err := c.svc.Spend(c.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "alice", Currency: "CNY", Amount: 2500}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), IdempotencyKey: "r2"}); !errors.Is(err, domain.ErrInsufficientCredit) {
		t.Fatalf("spent: %v", err)
	}
	// Refused by Alipay, a refund fails and gives the credit back.
	c.alipay.Fail("alipay.trade.refund", "ACQ.SELLER_BALANCE_NOT_ENOUGH", 1)
	rf3, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 500, IdempotencyKey: "r3"})
	if err != nil || rf3.Status != domain.RefundFailed {
		t.Fatalf("refused refund: %+v %v", rf3, err)
	}
	if c.balance("credit:shop:alice:CNY") != 500 {
		t.Fatalf("credit after a refused refund: %d", c.balance("credit:shop:alice:CNY"))
	}
}

func TestChinaCancelAndExpire(t *testing.T) {
	c := newChina(t)
	// Canceled before it was opened: nothing at Alipay to close.
	p := c.create(backend, domain.AlipayPage, "a1", 100, domain.Order)
	got, err := c.svc.CancelPayment(c.ctx, backend, p.ID())
	if err != nil || got.Status != domain.Canceled {
		t.Fatalf("cancel: %+v %v", got, err)
	}
	// Opened and canceled: the trade is closed at Alipay.
	p2 := c.create(backend, domain.AlipayPage, "a2", 100, domain.Order)
	if _, err := c.alipay.Open(p2.RedirectURL); err != nil {
		t.Fatal(err)
	}
	if got, err := c.svc.CancelPayment(c.ctx, backend, p2.ID()); err != nil || got.Status != domain.Canceled {
		t.Fatalf("cancel opened: %+v %v", got, err)
	}
	if tr, _ := c.alipay.Trade(p2.ID()); tr.Status != "TRADE_CLOSED" {
		t.Fatalf("trade %+v", tr)
	}
	// Paid while it was being canceled: it succeeded.
	p3 := c.create(backend, domain.WeChatNative, "w3", 100, domain.Order)
	_ = c.wechat.Pay(p3.ID())
	if _, err := c.svc.CancelPayment(c.ctx, backend, p3.ID()); !errors.Is(err, domain.ErrNotCancelable) {
		t.Fatalf("cancel paid: %v", err)
	}
	if got := c.payment(p3.ID()); got.Status != domain.Succeeded {
		t.Fatalf("cancel paid: %+v", got)
	}
	// Not paid by its time_expire: the poller closes it.
	p4 := c.create(backend, domain.WeChatNative, "w4", 100, domain.Order)
	c.clock.Add(2*time.Hour + 2*time.Minute)
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if got := c.payment(p4.ID()); got.Status != domain.Canceled {
		t.Fatalf("expired: %s", got.Status)
	}
	if o, _ := c.wechat.Order(p4.ID()); o.State != "CLOSED" {
		t.Fatalf("order %+v", o)
	}
	if events := c.events("shop"); !slices.Equal(events, []string{"payment.canceled", "payment.canceled", "payment.succeeded", "payment.canceled"}) {
		t.Fatalf("events %v", events)
	}
}

func TestChinaProviderDown(t *testing.T) {
	c := newChina(t)
	c.wechat.Fail("/v3/pay/transactions/native", 503, "SYSTEM_ERROR", 1)
	_, err := c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.WeChatNative,
		Amount: 100, Currency: "CNY", IdempotencyKey: "down"})
	if !errors.Is(err, domain.ErrProviderUnavailable) {
		t.Fatalf("down: %v", err)
	}
	p, err := c.store.PaymentByKey(c.ctx, "shop", "down", false)
	if err != nil || p.Status != domain.Pending {
		t.Fatalf("pending: %+v %v", p, err)
	}
	// The poller submits it.
	c.clock.Add(11 * time.Minute)
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if got := c.payment(p.ID()); got.Status != domain.RequiresPayment || got.CodeURL == "" {
		t.Fatalf("submitted: %+v", got)
	}
	// A key that WeChat Pay does not take leaves payments and refunds for the
	// next one.
	c.wechat.Fail("/v3/pay/transactions/native", 401, "SIGN_ERROR", 1)
	r := domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.WeChatNative, Amount: 100, Currency: "CNY", IdempotencyKey: "key"}
	if _, err = c.svc.CreatePayment(c.ctx, backend, r); !errors.Is(err, domain.ErrProviderUnavailable) {
		t.Fatalf("key refused: %v", err)
	}
	if p, err := c.svc.CreatePayment(c.ctx, backend, r); err != nil || p.Status != domain.RequiresPayment {
		t.Fatalf("with the next key: %+v %v", p, err)
	}
	// Refused: canceled.
	c.wechat.Fail("/v3/pay/transactions/native", 400, "PARAM_ERROR", 1)
	_, err = c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.WeChatNative,
		Amount: 100, Currency: "CNY", IdempotencyKey: "refused"})
	if !errors.Is(err, domain.ErrProviderRejected) {
		t.Fatalf("refused: %v", err)
	}
	if p, _ := c.store.PaymentByKey(c.ctx, "shop", "refused", false); p.Status != domain.Canceled || p.FailureCode != "PARAM_ERROR" {
		t.Fatalf("refused payment: %+v", p)
	}
}

func TestChinaOnly(t *testing.T) {
	c := newChina(t)
	// No Stripe: its flows and subscriptions fail clearly.
	_, err := c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 100, Currency: "CNY",
		IdempotencyKey: "stripe"})
	if !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("stripe flow: %v", err)
	}
	if _, err := c.svc.CreateSubscription(c.ctx, backend, domain.SubscriptionRequest{Customer: "alice", Plan: "pro", IdempotencyKey: "s"}); !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("subscription: %v", err)
	}
	if _, err := c.svc.Plans(c.ctx, backend); !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("plans: %v", err)
	}
	if _, err := c.svc.CancelSubscription(c.ctx, backend, "sub_x", false); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cancel subscription: %v", err)
	}
	if err := c.svc.RefreshPrices(c.ctx); err != nil {
		t.Fatal(err)
	}
	// Only CNY.
	if _, err := c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.AlipayPage,
		Amount: 100, Currency: "USD", IdempotencyKey: "usd"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("usd: %v", err)
	}
}

func TestChinaReconcile(t *testing.T) {
	c := newChina(t)
	day := c.clock.Now()
	paid := c.create(backend, domain.WeChatNative, "paid", 300, domain.Order)
	lost := c.create(backend, domain.WeChatNative, "lost", 200, domain.Order)
	_ = c.create(backend, domain.WeChatNative, "open", 100, domain.Order)
	_ = c.wechat.Pay(paid.ID())
	c.notifyWeChat(paid.ID())
	// Paid, but its notification was lost.
	_ = c.wechat.Pay(lost.ID())
	r, err := c.svc.Reconcile(c.ctx, day)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != payments.ReconciledOK || r.Transactions != 3 || r.Matched != 2 || r.Posted != 1 {
		t.Fatalf("reconciliation %+v", r)
	}
	if got := c.payment(lost.ID()); got.Status != domain.Succeeded {
		t.Fatalf("lost: %s", got.Status)
	}
	// Run again, it posts nothing twice.
	if r, err = c.svc.Reconcile(c.ctx, day); err != nil || r.Posted != 0 || c.balance("wechatpay:CNY") != 500 {
		t.Fatalf("again %+v %v, %d", r, err, c.balance("wechatpay:CNY"))
	}
	// A trade the provider says otherwise of is reported.
	c.wechat.SetState(paid.ID(), "CLOSED")
	if r, err = c.svc.Reconcile(c.ctx, day); err != nil || r.Status != payments.ReconciledProblems || r.Problems[0].Kind != "status_mismatch" {
		t.Fatalf("mismatch %+v %v", r, err)
	}
}
