package simulated_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/simulated"
	"github.com/luminyra/till/internal/domain"
)

// memory is a store for one goroutine.
type memory struct {
	trades  map[string]simulated.Trade
	refunds map[string]int64
	err     error
}

func (m *memory) PlaceTrade(_ context.Context, t simulated.Trade) (simulated.Trade, error) {
	if _, ok := m.trades[t.OrderID]; !ok {
		m.trades[t.OrderID] = t
	}
	return m.trades[t.OrderID], m.err
}

func (m *memory) Trade(_ context.Context, order string) (simulated.Trade, error) {
	t, ok := m.trades[order]
	if !ok {
		return t, domain.ErrNotFound
	}
	return t, m.err
}

func (m *memory) TradeByToken(_ context.Context, token string) (simulated.Trade, error) {
	for _, t := range m.trades {
		if t.Token == token {
			return t, m.err
		}
	}
	return simulated.Trade{}, domain.ErrNotFound
}

func (m *memory) EndTrade(_ context.Context, order, state string, now time.Time) error {
	if t := m.trades[order].At(now); t.State == simulated.Unpaid {
		t.State = state
		m.trades[order] = t
	}
	return m.err
}

func (m *memory) RefundTrade(_ context.Context, order, id string, amount int64, _ time.Time) error {
	if _, ok := m.refunds[order+id]; !ok && m.trades[order].State == simulated.Paid && amount <= m.trades[order].Amount {
		m.refunds[order+id] = amount
	}
	return m.err
}

func (m *memory) TradeRefund(_ context.Context, order, id string) (int64, error) {
	return m.refunds[order+id], m.err
}

type env struct {
	*memory
	t       *testing.T
	now     time.Time
	url     string
	settled []string
	fail    error
}

func newEnv(t *testing.T) *env {
	e := &env{memory: &memory{trades: map[string]simulated.Trade{}, refunds: map[string]int64{}}, t: t, now: time.Unix(1_800_000_000, 0)}
	mux := http.NewServeMux()
	c := simulated.Cashier{Store: e, Now: func() time.Time { return e.now }, Logger: slog.New(slog.DiscardHandler),
		Settle: func(_ context.Context, of domain.Provider, order string) error {
			e.settled = append(e.settled, string(of)+" "+order)
			return e.fail
		}}
	for pattern, h := range c.Handlers() {
		mux.Handle(pattern, h)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

func (e *env) channel(of domain.Provider) *simulated.Channel {
	return &simulated.Channel{Of: of, Store: e, URL: e.url + "/", ReturnURL: "https://shop.example/default", Now: func() time.Time { return e.now }}
}

func (e *env) create(c *simulated.Channel, o provider.Order) domain.Checkout {
	e.t.Helper()
	co, err := c.Create(e.t.Context(), o)
	if err != nil {
		e.t.Fatal(err)
	}
	return co
}

func (e *env) call(method, url, lang string) (int, string, string) {
	e.t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	req.Header.Set("Accept-Language", lang)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header.Get("Location")
}

func TestPayAndRefund(t *testing.T) {
	e := newEnv(t)
	c := e.channel(domain.Alipay)
	o := provider.Order{ID: "pay_1", Flow: domain.AlipayPage, Amount: 3005, Currency: "CNY", Description: `<b>Pro</b>`, ReturnURL: "https://shop.example/paid", ExpiresAt: e.now.Add(time.Hour)}
	co := e.create(c, o)
	if co.CodeURL != "" || !strings.HasPrefix(co.RedirectURL, e.url+"/simulated/") || e.create(c, o).RedirectURL != co.RedirectURL {
		t.Fatalf("%+v", co)
	}
	code, body, _ := e.call(http.MethodGet, co.RedirectURL, "zh-CN,en;q=0.8")
	if code != http.StatusOK || !strings.Contains(body, "不会真的扣钱") || !strings.Contains(body, "¥30.05") || strings.Contains(body, "<b>Pro") {
		t.Fatalf("%d %s", code, body)
	}
	if _, body, _ = e.call(http.MethodGet, co.RedirectURL, "de, zh;q=0.5"); !strings.Contains(body, "No money moves") {
		t.Fatal(body)
	}
	if q, err := c.Query(t.Context(), "pay_1"); err != nil || q.Status != provider.TradeUnpaid {
		t.Fatalf("%+v %v", q, err)
	}
	if code, _, to := e.call(http.MethodPost, co.RedirectURL+"/pay", "en"); code != http.StatusSeeOther || to != "https://shop.example/paid" {
		t.Fatalf("%d to %q", code, to)
	}
	if q, err := c.Query(t.Context(), "pay_1"); err != nil || q.Status != provider.TradePaid || q.Amount != 3005 || q.ID == "" || len(e.settled) != 1 || e.settled[0] != "alipay pay_1" {
		t.Fatalf("%+v %v, settled %v", q, err, e.settled)
	}
	// What is paid is not closed, and not made again.
	if code, body, _ = e.call(http.MethodPost, co.RedirectURL+"/refuse", "en"); code != http.StatusConflict || !strings.Contains(body, "Paid") {
		t.Fatalf("%d %s", code, body)
	}
	if _, err := c.Create(t.Context(), o); provider.Rejected(err) == nil {
		t.Fatalf("made again: %v", err)
	}
	r := provider.RefundOrder{ID: "re_1", OrderID: "pay_1", Amount: 1000}
	if x, err := c.QueryRefund(t.Context(), r); err != nil || x.Status != provider.RefundNotFound {
		t.Fatalf("%+v %v", x, err)
	}
	if x, err := c.Refund(t.Context(), r); err != nil || x.Status != provider.RefundSucceeded || x.Amount != 1000 {
		t.Fatalf("%+v %v", x, err)
	}
	r.ID, r.Amount = "re_2", 9000
	if _, err := c.Refund(t.Context(), r); provider.Rejected(err) == nil {
		t.Fatalf("more than was paid: %v", err)
	}
}

func TestRefuseAndExpire(t *testing.T) {
	e := newEnv(t)
	c := e.channel(domain.WeChatPay)
	e.fail = errors.New("later")
	o := provider.Order{ID: "pay_1", Flow: domain.WeChatNative, Amount: 100, Currency: "CNY", CancelURL: "https://shop.example/left", ExpiresAt: e.now.Add(time.Hour)}
	co := e.create(c, o)
	if co.CodeURL != co.RedirectURL || co.CodeURL == "" {
		t.Fatalf("%+v", co)
	}
	// That till cannot look now is not the customer's to know.
	if code, _, to := e.call(http.MethodPost, co.RedirectURL+"/refuse", "en"); code != http.StatusSeeOther || to != o.CancelURL {
		t.Fatalf("%d to %q", code, to)
	}
	if q, _ := c.Query(t.Context(), "pay_1"); q.Status != provider.TradeClosed {
		t.Fatalf("%+v", q)
	}
	if _, err := c.Create(t.Context(), o); provider.Rejected(err) == nil {
		t.Fatalf("made again: %v", err)
	}

	o.ID = "pay_2"
	co = e.create(c, o)
	if _, err := c.Create(t.Context(), provider.Order{ID: "pay_2", Flow: o.Flow, Amount: 5, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Fatalf("another amount: %v", err)
	}
	e.now = e.now.Add(2 * time.Hour)
	if code, body, _ := e.call(http.MethodPost, co.RedirectURL+"/pay", "zh"); code != http.StatusConflict || !strings.Contains(body, "订单已关闭") {
		t.Fatalf("%d %s", code, body)
	}
	if q, _ := c.Query(t.Context(), "pay_2"); q.Status != provider.TradeClosed {
		t.Fatalf("%+v", q)
	}

	o.ID, o.CancelURL, o.ExpiresAt, c.ReturnURL = "pay_3", "", time.Time{}, ""
	co = e.create(c, o)
	if code, body, _ := e.call(http.MethodPost, co.RedirectURL+"/pay", "en"); code != http.StatusOK || !strings.Contains(body, "close this page") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestNotServed(t *testing.T) {
	e := newEnv(t)
	c := e.channel(domain.WeChatPay)
	if _, err := c.Create(t.Context(), provider.Order{ID: "p", Flow: domain.WeChatJSAPI}); !errors.Is(err, domain.ErrUnsupported) || c.Supports(domain.AlipayPage) {
		t.Fatal(err)
	}
	if code, _, _ := e.call(http.MethodGet, e.url+"/simulated/nope", "en"); code != http.StatusNotFound {
		t.Fatal(code)
	}
	if _, err := c.ParseNotification(nil, nil); !errors.Is(err, provider.ErrInvalidNotification) {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if c.Acknowledge(w, nil); w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
	if _, err := c.Bill(t.Context(), e.now); err == nil {
		t.Fatal("a bill")
	}
	if q, err := c.Query(t.Context(), "none"); err != nil || q.Status != provider.TradeNotFound {
		t.Fatalf("%+v %v", q, err)
	}
	co := e.create(c, provider.Order{ID: "p", Flow: domain.WeChatH5, Amount: 1, Currency: "CNY"})
	if q, _ := e.channel(domain.Alipay).Query(t.Context(), "p"); q.Status != provider.TradeNotFound {
		t.Fatalf("another provider's: %+v", q)
	}
	e.err = errors.New("database away")
	for method, path := range map[string]string{http.MethodGet: "", http.MethodPost: "/pay"} {
		if code, _, _ := e.call(method, co.RedirectURL+path, "en"); code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d", method, code)
		}
	}
	for name, err := range map[string]error{"create": second(c.Create(t.Context(), provider.Order{ID: "q", Flow: domain.WeChatH5, Amount: 1})),
		"query": second(c.Query(t.Context(), "p")), "refund": second(c.Refund(t.Context(), provider.RefundOrder{ID: "r", OrderID: "p", Amount: 1})), "close": c.Close(t.Context(), "p")} {
		if err == nil || provider.Rejected(err) != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }
