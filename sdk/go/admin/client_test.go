package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/luminyra/till/sdk/go/admin"
)

const operatorToken = "test.ward.token"

func setup(t *testing.T, fn http.HandlerFunc) *admin.Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+operatorToken {
			t.Error("missing operator token")
		}
		fn(w, r)
	}))
	t.Cleanup(s.Close)
	c, err := admin.New(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTransport(t *testing.T) {
	for _, s := range []string{"http://example.org", "https://user@host", "https://host/api", "https://host?next=x", "https://host#x"} {
		if _, err := admin.New(s); err == nil {
			t.Error(s)
		}
	}
	c := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/me" {
			t.Error("unexpected request")
			return
		}
		http.Redirect(w, r, "/redirect", http.StatusTemporaryRedirect)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Me(ctx, operatorToken); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, token := range []string{"", "till_sk_app", "Bearer " + operatorToken, "a..c"} {
		if _, err := c.Me(t.Context(), token); err == nil {
			t.Error("invalid token accepted")
		}
	}
	if _, err := c.Payment(t.Context(), operatorToken, ".."); err == nil {
		t.Error("bad segment accepted")
	}
	if _, err := c.SetServedWardKey(t.Context(), operatorToken, "", admin.WardKeyRequest{}); err == nil {
		t.Error("empty app accepted")
	}
	var e *admin.Error
	if _, err := c.Me(t.Context(), operatorToken); !errors.As(err, &e) || e.Status != 307 {
		t.Fatal(err)
	}
}

func TestAuditPrecision(t *testing.T) {
	c := setup(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"events":[{"details":{"amount":9007199254740993}}]}`)
	})
	page, err := c.Audit(t.Context(), operatorToken, admin.AuditFilter{})
	if err != nil || len(page.Events) != 1 || page.Events[0].Details["amount"] != json.Number("9007199254740993") {
		t.Fatal(page, err)
	}
	bad := setup(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{}{}")
	})
	if _, err := bad.Me(t.Context(), operatorToken); err == nil {
		t.Error("accepted multiple JSON values")
	}
}

func TestFinance(t *testing.T) {
	c := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/payments":
			q := r.URL.Query()
			if q.Get("q") != "a&b" || q.Get("page_token") != "a+b" || q.Get("page_size") != "2" || q.Get("disputed") != "true" {
				t.Error(q)
			}
			fmt.Fprint(w, `{"payments":[{"id":"p","amount":9007199254740993}],"next_page_token":"next"}`)
		case "POST /v1/payments/p/refunds":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["idempotency_key"] != "req" || body["amount"] != float64(5) {
				t.Error("refund request")
			}
			fmt.Fprint(w, `{"id":"r","status":"pending"}`)
		case "POST /v1/reconciliations/2026-12-11/runs":
			w.WriteHeader(202)
			fmt.Fprint(w, `{"started":true,"day":{"running":true}}`)
		default:
			t.Error(r.URL.Path)
		}
	})
	ctx := t.Context()
	p, err := c.Payments(ctx, operatorToken, admin.PaymentFilter{PageSize: 2, PageToken: "a+b", Search: "a&b", Disputed: true})
	if err != nil || len(p.Payments) != 1 || p.Payments[0].Amount != 9007199254740993 || p.NextPageToken != "next" {
		t.Fatal(p, err)
	}
	rf, err := c.Refund(ctx, operatorToken, "p", admin.RefundRequest{Amount: 5, IdempotencyKey: "req"})
	if err != nil || rf.Status != "pending" {
		t.Fatal(rf, err)
	}
	run, err := c.Reconcile(ctx, operatorToken, "2026-12-11")
	if err != nil || !run.Started || !run.Day.Running {
		t.Fatal(run, err)
	}
}

func TestSettings(t *testing.T) {
	c := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "PUT /v1/apps/a/plans/p":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["revision"] != float64(2) || body["trial_days"] != float64(7) {
				t.Error("plan request")
			}
			w.Header().Set("X-Request-Id", "req")
			w.WriteHeader(409)
			fmt.Fprint(w, `{"code":"CONFLICT","field":"revision"}`)
		case "DELETE /v1/apps/a/keys/k":
			fmt.Fprint(w, "{}")
		case "POST /v1/admin/apps/a:setWardKey":
			fmt.Fprint(w, `{"appId":"a"}`)
		default:
			t.Error(r.URL.Path)
		}
	})
	ctx := t.Context()
	_, err := c.SavePlan(ctx, operatorToken, "a", "p", admin.PlanSettings{Revision: 2, TrialDays: 7})
	var e *admin.Error
	if !errors.As(err, &e) || e.Status != 409 || e.Code != "CONFLICT" || e.Field != "revision" || e.RequestID != "req" {
		t.Fatal(err)
	}
	if err := c.RevokeKey(ctx, operatorToken, "a", "k"); err != nil {
		t.Fatal(err)
	}
	result, err := c.SetServedWardKey(ctx, operatorToken, "a", admin.WardKeyRequest{Key: "sample"})
	if err != nil || result.AppID != "a" {
		t.Fatal(result, err)
	}
}
