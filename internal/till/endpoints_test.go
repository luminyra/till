package till

import "testing"

func TestWebhookEndpoints(t *testing.T) {
	secret := "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	apps := []App{
		{ID: "on", Webhook: AppWebhook{Enabled: true, URL: "https://on.example/hooks", Secrets: []string{secret}, Types: []string{"payment.*"}}},
		{ID: "off", Webhook: AppWebhook{URL: "ftp://x", Secrets: []string{"nope"}}},
		{ID: "none"},
	}
	got, err := webhookEndpoints(apps)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("endpoints %v; want only on's", got)
	}
	ep, ok := got["on"]
	if !ok || ep.URL != "https://on.example/hooks" || len(ep.Secrets) != 1 || !ep.Accepts("payment.succeeded") {
		t.Fatalf("on: %+v", ep)
	}
	if _, ok := got["off"]; ok {
		t.Fatal("a disabled webhook is sent to")
	}
	apps[1].Webhook.Enabled = true
	if _, err := webhookEndpoints(apps); err == nil {
		t.Fatal("an enabled webhook with a bad secret: want an error")
	}
}
