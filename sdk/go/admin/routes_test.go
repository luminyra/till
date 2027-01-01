package admin_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/luminyra/till/sdk/go/admin"
)

func result(_ any, err error) error { return err }

// Exercise every operator method through the exported client and the HTTP transport.
func TestRoutes(t *testing.T) {
	requests := make(chan string, 2)
	c := setup(t, func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.URL.Path
		fmt.Fprint(w, "{}")
	})
	check := func(want string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", want, err)
		}
		select {
		case got := <-requests:
			if got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		default:
			t.Errorf("no request for %s", want)
		}
	}
	ctx := t.Context()
	check("GET /v1/me", result(c.Me(ctx, operatorToken)))
	check("GET /v1/overview", result(c.Overview(ctx, operatorToken, "app", 7)))
	check("GET /v1/credit/customer", result(c.CreditCustomer(ctx, operatorToken, "app", "customer")))
	check("GET /v1/payments", result(c.Payments(ctx, operatorToken, admin.PaymentFilter{})))
	check("GET /v1/payments/id", result(c.Payment(ctx, operatorToken, "id")))
	check("POST /v1/payments/id/refunds", result(c.Refund(ctx, operatorToken, "id", admin.RefundRequest{})))
	check("GET /v1/credit", result(c.Credit(ctx, operatorToken, admin.CreditFilter{})))
	check("GET /v1/credit/entries", result(c.CreditEntries(ctx, operatorToken, admin.CreditFilter{})))
	check("POST /v1/credit/grants", result(c.Grant(ctx, operatorToken, admin.GrantRequest{})))
	check("GET /v1/subscriptions", result(c.Subscriptions(ctx, operatorToken, admin.SubscriptionFilter{})))
	check("GET /v1/subscriptions/id", result(c.Subscription(ctx, operatorToken, "id")))
	check("POST /v1/subscriptions/id/cancel", result(c.CancelSubscription(ctx, operatorToken, "id", admin.CancelRequest{})))
	check("POST /v1/subscriptions/id/resume", result(c.ResumeSubscription(ctx, operatorToken, "id", admin.ResumeRequest{})))
	check("GET /v1/disputes", result(c.Disputes(ctx, operatorToken, admin.DisputeFilter{})))
	check("GET /v1/reconciliations", result(c.Reconciliations(ctx, operatorToken, admin.Paging{})))
	check("GET /v1/reconciliations/day", result(c.Reconciliation(ctx, operatorToken, "day")))
	check("POST /v1/reconciliations/day/runs", result(c.Reconcile(ctx, operatorToken, "day")))
	check("GET /v1/ledger/accounts", result(c.LedgerAccounts(ctx, operatorToken)))
	check("GET /v1/ledger/entries", result(c.LedgerEntries(ctx, operatorToken, admin.LedgerFilter{})))
	check("GET /v1/audit", result(c.Audit(ctx, operatorToken, admin.AuditFilter{})))
	check("GET /v1/providers", result(c.Providers(ctx, operatorToken)))
	check("PUT /v1/providers/provider", result(c.SaveProvider(ctx, operatorToken, "provider", admin.ProviderSettings{})))
	check("DELETE /v1/providers/provider", result(c.DeleteProvider(ctx, operatorToken, "provider")))
	check("POST /v1/providers/provider/switch", result(c.SwitchProvider(ctx, operatorToken, "provider", admin.SwitchRequest{})))
	check("GET /v1/providers/provider/versions", result(c.ProviderVersions(ctx, operatorToken, "provider")))
	check("POST /v1/providers/provider/versions/2/restore", result(c.RestoreProvider(ctx, operatorToken, "provider", 2)))
	check("GET /v1/admin/apps", result(c.ServedApps(ctx, operatorToken)))
	check("POST /v1/admin/apps", result(c.ServeApp(ctx, operatorToken, admin.ServeRequest{})))
	check("POST /v1/admin/apps/app:setWardKey", result(c.SetServedWardKey(ctx, operatorToken, "app", admin.WardKeyRequest{})))
	check("GET /v1/apps", result(c.Apps(ctx, operatorToken)))
	check("POST /v1/apps", result(c.CreateApp(ctx, operatorToken, admin.CreateAppRequest{})))
	check("GET /v1/apps/app", result(c.App(ctx, operatorToken, "app")))
	check("PUT /v1/apps/app", result(c.SaveApp(ctx, operatorToken, "app", admin.UpdateAppRequest{})))
	check("DELETE /v1/apps/app", c.DeleteApp(ctx, operatorToken, "app"))
	check("PUT /v1/apps/app/ward-key", result(c.SetWardKey(ctx, operatorToken, "app", admin.WardKeyRequest{})))
	check("POST /v1/apps/app/webhook-secret", result(c.RotateWebhookSecret(ctx, operatorToken, "app", admin.RotateRequest{})))
	check("POST /v1/apps/app/keys", result(c.CreateKey(ctx, operatorToken, "app", admin.CreateKeyRequest{})))
	check("DELETE /v1/apps/app/keys/key", c.RevokeKey(ctx, operatorToken, "app", "key"))
	check("PUT /v1/apps/app/plans/id", result(c.SavePlan(ctx, operatorToken, "app", "id", admin.PlanSettings{})))
	check("DELETE /v1/apps/app/plans/id", c.DeletePlan(ctx, operatorToken, "app", "id"))
	check("PUT /v1/apps/app/packs/id", result(c.SavePack(ctx, operatorToken, "app", "id", admin.PackSettings{})))
	check("DELETE /v1/apps/app/packs/id", c.DeletePack(ctx, operatorToken, "app", "id"))
	check("GET /v1/apps/app/prices", result(c.CheckPrices(ctx, operatorToken, "app")))
	check("GET /v1/rules", result(c.Rules(ctx, operatorToken)))
	check("PUT /v1/rules", result(c.UpdateRules(ctx, operatorToken, admin.UpdateRulesRequest{})))
}
