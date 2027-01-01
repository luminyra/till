//go:build integration

package till_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// An operator turns simulated payments on without any key, and a backend takes
// one: it is credited, refunded, and refused like any other.
func TestSimulatedPayments(t *testing.T) {
	a := start(t)
	sue, vic := a.operator("sue", consoleApp, "till.settings"), a.operator("vic", consoleApp, "till.viewer")
	rules := a.console(http.MethodGet, "/v1/rules", sue, nil).ok()
	a.console(http.MethodPut, "/v1/rules", sue, map[string]any{"revision": rules["revision"], "currencies": []string{"CNY", "USD", "EUR", "JPY"}}).ok()
	for _, p := range []string{"alipay", "wechatpay"} {
		a.console(http.MethodPut, "/v1/providers/"+p, sue, map[string]any{"enabled": true, "settings": map[string]string{"simulated": "true"}}).ok()
	}
	if r := a.console(http.MethodGet, "/v1/me", vic, nil); !strings.Contains(r.raw, `"alipay"`) || !strings.Contains(r.raw, `"wechatpay"`) {
		t.Fatalf("not among those that take no money: %s", r.raw)
	}
	type payment struct{ ID, Status, RedirectURL, CodeURL string }
	call := func(method, path string, body any) (out payment) {
		t.Helper()
		req := must(http.NewRequest(method, a.http+path, bytes.NewReader(must(json.Marshal(body)))))
		req.Header.Set("Authorization", "Bearer "+tillKey)
		req.Header.Set("Content-Type", "application/json")
		resp := must(http.DefaultClient.Do(req))
		defer func() { _ = resp.Body.Close() }()
		data := must(io.ReadAll(resp.Body))
		if err := json.Unmarshal(data, &out); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
		}
		return out
	}
	// open posts to the cashier, which is under the public address.
	open := func(p payment, what string) {
		t.Helper()
		_, path, ok := strings.Cut(p.RedirectURL, "/simulated/")
		if !ok {
			t.Fatalf("no cashier: %+v", p)
		}
		page := must(http.Get(a.http + "/simulated/" + path))
		_ = page.Body.Close()
		resp := must(http.Post(a.http+"/simulated/"+path+what, "", nil))
		_ = resp.Body.Close()
		if page.StatusCode != http.StatusOK || resp.StatusCode != http.StatusOK || !strings.Contains(page.Header.Get("Content-Security-Policy"), "frame-ancestors") {
			t.Fatalf("cashier: %d, %d", page.StatusCode, resp.StatusCode)
		}
	}
	order := func(flow, key string) payment {
		return call(http.MethodPost, "/v1/payments", map[string]any{"customerId": "ada", "purpose": "PURPOSE_ORDER", "flow": flow, "amount": "3000", "currency": "CNY", "idempotencyKey": key})
	}
	p := order("FLOW_WECHAT_NATIVE", "sim-1")
	if p.CodeURL != p.RedirectURL || p.CodeURL == "" {
		t.Fatalf("%+v", p)
	}
	open(p, "/pay")
	if got := call(http.MethodGet, "/v1/payments/"+p.ID, nil); got.Status != "PAYMENT_STATUS_SUCCEEDED" {
		t.Fatalf("paid: %+v", got)
	}
	if r := call(http.MethodPost, "/v1/payments/"+p.ID+"/refunds", map[string]any{"amount": "1000", "idempotencyKey": "r1"}); r.Status != "REFUND_STATUS_SUCCEEDED" {
		t.Fatalf("refunded: %+v", r)
	}
	p = order("FLOW_ALIPAY_PAGE", "sim-2")
	open(p, "/refuse")
	if got := call(http.MethodGet, "/v1/payments/"+p.ID, nil); got.Status != "PAYMENT_STATUS_CANCELED" {
		t.Fatalf("refused: %+v", got)
	}
	// The console says what it is. The keys of a real account do not take its
	// place once it was used.
	prov := a.console(http.MethodGet, "/v1/providers", sue, nil)
	if !strings.Contains(prov.raw, `"simulated":true`) {
		t.Fatalf("%s", prov.raw)
	}
}
