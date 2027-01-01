package simulated

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/luminyra/till/internal/domain"
)

//go:embed cashier.html
var cashierHTML string

var page = template.Must(template.New("cashier").Parse(cashierHTML))

// Cashier is where the customer pays a simulated trade, or refuses to. Who has
// the address of a trade may do either: it moves no money.
type Cashier struct {
	Store Store
	// Settle has till look at what became of a payment.
	Settle func(ctx context.Context, of domain.Provider, order string) error
	Logger *slog.Logger
	Now    func() time.Time
}

// Handlers are the cashier's endpoints, by pattern.
func (c *Cashier) Handlers() map[string]http.Handler {
	return map[string]http.Handler{
		"GET " + Path + "{token}":         http.HandlerFunc(c.show),
		"POST " + Path + "{token}/pay":    c.end(Paid),
		"POST " + Path + "{token}/refuse": c.end(Closed),
	}
}

func (c *Cashier) show(w http.ResponseWriter, r *http.Request) {
	if t, ok := c.find(w, r); ok {
		c.render(w, r, http.StatusOK, t)
	}
}

// end pays a trade or closes it, and sends the customer back to the app.
func (c *Cashier) end(state string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t, ok := c.find(w, r)
		if !ok {
			return
		}
		if err := c.Store.EndTrade(r.Context(), t.OrderID, state, c.Now()); err != nil {
			c.failed(w, r, err)
			return
		}
		if t, ok = c.find(w, r); !ok {
			return
		}
		// A customer who leaves now has paid all the same.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
		defer cancel()
		if err := c.Settle(ctx, t.Provider, t.OrderID); err != nil {
			// till asks for it again by itself.
			c.Logger.ErrorContext(ctx, "simulated payment not settled yet", slog.String("payment", t.OrderID), slog.Any("error", err))
		}
		switch {
		case t.State != state:
			c.render(w, r, http.StatusConflict, t)
		case t.back() != "":
			http.Redirect(w, r, t.back(), http.StatusSeeOther)
		default:
			c.render(w, r, http.StatusOK, t)
		}
	})
}

// back is where the customer goes from a trade that is over.
func (t Trade) back() string {
	switch {
	case t.State == Paid:
		return t.ReturnURL
	case t.State == Closed && t.CancelURL != "":
		return t.CancelURL
	case t.State == Closed:
		return t.ReturnURL
	}
	return ""
}

func (c *Cashier) find(w http.ResponseWriter, r *http.Request) (Trade, bool) {
	t, err := c.Store.TradeByToken(r.Context(), r.PathValue("token"))
	switch {
	case errors.Is(err, domain.ErrNotFound):
		c.render(w, r, http.StatusNotFound, Trade{})
		return t, false
	case err != nil:
		c.failed(w, r, err)
		return t, false
	}
	return t.At(c.Now()), true
}

func (c *Cashier) failed(w http.ResponseWriter, r *http.Request, err error) {
	c.Logger.ErrorContext(r.Context(), "simulated cashier", slog.Any("error", err))
	http.Error(w, "not ready, try again", http.StatusServiceUnavailable)
}

func (c *Cashier) render(w http.ResponseWriter, r *http.Request, status int, t Trade) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	w.WriteHeader(status)
	lang, text := textFor(r.Header.Get("Accept-Language"))
	err := page.Execute(w, map[string]any{"Lang": lang, "Text": text, "Trade": t, "Back": t.back(),
		"Title": text[string(t.Provider)], "State": text[t.State], "Amount": fmt.Sprintf("%d.%02d", t.Amount/100, t.Amount%100)})
	if err != nil {
		c.Logger.WarnContext(r.Context(), "simulated cashier not sent", slog.Any("error", err))
	}
}

var texts = map[string]map[string]string{
	"zh-CN": {
		"": "没有这笔订单", "alipay": "支付宝（模拟）", "wechatpay": "微信支付（模拟）",
		"note": "这是模拟付款，不会真的扣钱。", "pay": "确认付款", "refuse": "不付了，关闭订单", "back": "返回应用",
		"paid": "已付款", "closed": "订单已关闭", "done": "可以关掉这一页，回到应用。", "missing": "链接不完整，或者订单已经清除。",
	},
	"en": {
		"": "No such order", "alipay": "Alipay (simulated)", "wechatpay": "WeChat Pay (simulated)",
		"note": "This payment is simulated. No money moves.", "pay": "Pay", "refuse": "Do not pay, close the order", "back": "Back to the app",
		"paid": "Paid", "closed": "Order closed", "done": "You can close this page and go back to the app.", "missing": "The link is incomplete, or the order was deleted.",
	},
}

// textFor returns the page's texts in Chinese for who reads it first.
func textFor(accept string) (string, map[string]string) {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(accept)), "zh") {
		return "zh-CN", texts["zh-CN"]
	}
	return "en", texts["en"]
}
