//go:build integration

package till_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/till"
)

// A till with Alipay alone sells a plan over the HTTP API that clients call:
// the customer pays the first period and the next, and changes the plan.
func TestPrepaidOverHTTP(t *testing.T) {
	ali := alipaytest.New()
	t.Cleanup(ali.Close)
	old := fmt.Sprintf(`apps = [{ id = "shop", keys = [%q], plans = [
  { id = "basic", name = "Basic", amount = 3000, currency = "cny", interval = "month", user_selectable = true },
  { id = "pro", name = "Pro", amount = 9000, interval = "month", interval_count = 1, user_selectable = true },
] }]

[alipay]
app_id = %q
seller_id = %q
public_key = """%s"""
gateway = %q
notify_url = "https://till.example.cn/alipay/notify"
return_url = "https://shop.example.cn/paid"
flows = ["alipay_page"]
`, tillKey, alipaytest.AppID, alipaytest.SellerID, alipaytest.AlipayPublicKeyPEM(), ali.Gateway())
	cfg := imported(t, old, `payments = { currencies = ["cny"] }`, map[string]string{
		"TILL_SECRETS_KEY":             masterKey,
		"TILL_CHANNELS_ALLOW_NETWORKS": "127.0.0.0/8",
		"TILL_HTTP_PUBLIC_URL":         "https://till.example.cn",
		"TILL_ALIPAY_PRIVATE_KEY":      alipaytest.AppPrivateKeyPEM(),
		"TILL_DATABASE_URL":            casktest.URL(t, "TILL_TEST_DATABASE_URL"),
		"TILL_HTTP_ADDR":               "127.0.0.1:0",
		"TILL_GRPC_ADDR":               "127.0.0.1:0",
		"TILL_INTERNAL_ADDR":           "127.0.0.1:0",
		"TILL_LIFECYCLE_DRAIN_DELAY":   "0s",
	}, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan map[string]net.Addr, 1), make(chan error, 1)
	var logs bytes.Buffer
	go func() {
		done <- till.Serve(ctx, cfg, till.Options{Log: &logs, Started: func(a map[string]net.Addr) { started <- a }})
	}()
	var base string
	select {
	case addrs := <-started:
		base = "http://" + addrs["http"].String()
	case err := <-done:
		t.Fatalf("till stopped: %v\n%s", err, logs.String())
	case <-time.After(30 * time.Second):
		t.Fatal("till did not start")
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("till: %v", err)
		}
		if t.Failed() {
			t.Log(logs.String())
		}
	})

	type subscription struct {
		ID, Status, PlanID, Provider, CurrentPeriodStart, CurrentPeriodEnd string
		Prepaid                                                            bool
		Payment                                                            *struct{ ID, Amount, RedirectURL string }
	}
	call := func(method, path string, body, out any) int {
		t.Helper()
		req := must(http.NewRequest(method, base+path, bytes.NewReader(must(json.Marshal(body)))))
		req.Header.Set("Authorization", "Bearer "+tillKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data := must(io.ReadAll(resp.Body))
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
		}
		return resp.StatusCode
	}
	pay := func(s subscription) (now subscription) {
		t.Helper()
		if s.Payment == nil || !s.Prepaid {
			t.Fatalf("nothing to pay: %+v", s)
		}
		if _, err := ali.Pay(s.Payment.RedirectURL); err != nil {
			t.Fatal(err)
		}
		resp, err := http.Post(base+"/alipay/notify", "application/x-www-form-urlencoded", bytes.NewReader(ali.Notification(s.Payment.ID)))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if code := call(http.MethodGet, "/v1/subscriptions/"+s.ID, nil, &now); code != http.StatusOK || now.Payment != nil {
			t.Fatalf("%d %+v", code, now)
		}
		return now
	}

	var plans struct {
		Plans []struct {
			ID, Amount, Currency, Interval string
			Prepaid                        bool
			Flows                          []string
		}
	}
	if code := call(http.MethodGet, "/v1/plans", nil, &plans); code != http.StatusOK || len(plans.Plans) != 2 || !plans.Plans[0].Prepaid ||
		plans.Plans[0].Amount != "3000" || plans.Plans[0].Currency != "CNY" || fmt.Sprint(plans.Plans[0].Flows) != "[FLOW_ALIPAY_PAGE]" {
		t.Fatalf("plans: %d %+v", code, plans)
	}
	var sub subscription
	if code := call(http.MethodPost, "/v1/subscriptions", map[string]string{"customerId": "ada", "planId": "basic", "flow": "FLOW_ALIPAY_PAGE", "idempotencyKey": "s1"}, &sub); code != http.StatusOK ||
		sub.Status != "SUBSCRIPTION_STATUS_INCOMPLETE" {
		t.Fatalf("subscribe: %d %+v", code, sub)
	}
	first := pay(sub)
	if first.Status != "SUBSCRIPTION_STATUS_ACTIVE" || first.Provider != "PROVIDER_ALIPAY" || first.CurrentPeriodEnd == "" {
		t.Fatalf("paid: %+v", first)
	}
	path := "/v1/subscriptions/" + sub.ID + ":pay"
	var next subscription
	if code := call(http.MethodPost, path, map[string]string{"flow": "FLOW_ALIPAY_PAGE", "idempotencyKey": "p1"}, &next); code != http.StatusOK || next.Payment == nil || next.Payment.Amount != "3000" {
		t.Fatalf("renew: %d %+v", code, next)
	}
	second := pay(next)
	if second.CurrentPeriodStart != first.CurrentPeriodStart || second.CurrentPeriodEnd <= first.CurrentPeriodEnd {
		t.Fatalf("renewed: %+v, before %+v", second, first)
	}
	if code := call(http.MethodPost, path, map[string]string{"planId": "pro", "flow": "FLOW_ALIPAY_PAGE", "idempotencyKey": "p2"}, &next); code != http.StatusOK || next.Payment == nil || next.Payment.Amount >= "3100" {
		// Two periods of 3000 are left of 9000, but for these seconds.
		t.Fatalf("change: %d %+v", code, next)
	}
	if changed := pay(next); changed.PlanID != "pro" || changed.CurrentPeriodEnd >= second.CurrentPeriodEnd {
		t.Fatalf("changed: %+v", changed)
	}
	var refused struct{ Reason, Message string }
	if code := call(http.MethodPost, "/v1/subscriptions/"+sub.ID+":resume", map[string]string{}, &refused); code == http.StatusOK {
		t.Fatalf("resumed: %+v", refused)
	}
}
