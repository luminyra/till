package main

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/till/internal/stripe/stripetest"
)

var page = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · stripe-fake</title>
<style>
body { font: 16px/1.5 system-ui, sans-serif; max-width: 30rem; margin: 3rem auto; padding: 0 1rem; color: #222; }
.warning { background: #fff3cd; border: 1px solid #e0c36c; padding: .75rem 1rem; border-radius: .5rem; }
.amount { font-size: 2rem; font-weight: 600; margin: 1.5rem 0 .25rem; }
.message { color: #a40000; }
form { display: inline; }
button { font: inherit; padding: .5rem 1rem; margin: .25rem .25rem .25rem 0; border-radius: .4rem; border: 1px solid #888; cursor: pointer; }
button.pay { background: #635bff; color: #fff; border-color: #635bff; }
code { font-size: .85em; }
</style>
</head>
<body>
<p class="warning"><strong>Not Stripe.</strong> This page belongs to stripe-fake, a fake for local development. No card is read and no money moves. 这是模拟收银台，不会真的扣款。</p>
<h1>{{.Title}}</h1>
{{if .Amount}}<p class="amount">{{.Amount}}</p>{{end}}
<p><code>{{.ID}}</code> · {{.Status}}</p>
{{if .Message}}<p class="message">{{.Message}}</p>{{end}}
{{if .Open}}
<form method="post"><input type="hidden" name="payment_method" value="pm_card_visa"><button class="pay">Pay with a test Visa</button></form>
<form method="post"><input type="hidden" name="payment_method" value="pm_card_chargeDeclined"><button>Decline</button></form>
{{if .ThreeDS}}<form method="post"><input type="hidden" name="payment_method" value="pm_card_threeDSecure2Required"><button>Ask for 3-D Secure</button></form>{{end}}
{{if .CancelURL}}<p><a href="{{.CancelURL}}">Cancel and go back</a></p>{{end}}
{{else if .Next}}<p><a href="{{.Next}}">Continue</a></p>{{end}}
</body>
</html>
`))

type pageData struct {
	Title, ID, Status, Amount, Message string
	Open, ThreeDS                      bool
	CancelURL, Next                    string
}

// The currencies whose amounts do not have two decimals at Stripe, as in the
// console's web/src/lib/money.ts. UGX is on Stripe's list of those without
// decimals too, but its special cases say that 5 UGX is an amount of 500:
// https://docs.stripe.com/currencies#special-cases
var (
	zeroDecimal  = []string{"BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG", "RWF", "VND", "VUV", "XAF", "XOF", "XPF"}
	threeDecimal = []string{"BHD", "JOD", "KWD", "OMR", "TND"}
)

// money formats an amount in minor units, which is not negative, as the
// fake's pages show it.
func money(amount int64, currency string) string {
	currency = strings.ToUpper(currency)
	switch {
	case slices.Contains(zeroDecimal, currency):
		return fmt.Sprintf("%d %s", amount, currency)
	case slices.Contains(threeDecimal, currency):
		return fmt.Sprintf("%d.%03d %s", amount/1000, amount%1000, currency)
	}
	return fmt.Sprintf("%d.%02d %s", amount/100, amount%100, currency)
}

func render(w http.ResponseWriter, status int, d pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = page.Execute(w, d)
}

func notFound(w http.ResponseWriter, err error) {
	render(w, http.StatusNotFound, pageData{Title: "Not found", Message: err.Error()})
}

func (f *fake) home(w http.ResponseWriter, _ *http.Request) {
	render(w, http.StatusOK, pageData{Title: "stripe-fake", Status: "Open /pay/<client secret> or a Checkout URL to pay."})
}

func (f *fake) sessionPage(cs stripetest.SessionInfo, message string) pageData {
	d := pageData{Title: "Checkout", ID: cs.ID, Status: cs.Status, Amount: money(cs.Amount, cs.Currency), Message: message,
		Open: cs.Status == "open", CancelURL: cs.CancelURL}
	if cs.Mode == "subscription" {
		d.Title = "Subscribe"
		d.Amount += " per period"
	}
	if cs.Status == "complete" {
		d.Next = successURL(cs)
	}
	return d
}

// successURL is where Stripe sends the customer after paying, with
// {CHECKOUT_SESSION_ID} filled in.
func successURL(cs stripetest.SessionInfo) string {
	return strings.ReplaceAll(cs.SuccessURL, "{CHECKOUT_SESSION_ID}", url.QueryEscape(cs.ID))
}

func (f *fake) checkoutPage(w http.ResponseWriter, r *http.Request) {
	cs, err := f.stripe.LookupSession(r.PathValue("id"))
	if err != nil {
		notFound(w, err)
		return
	}
	render(w, http.StatusOK, f.sessionPage(cs, ""))
}

func (f *fake) checkoutSubmit(w http.ResponseWriter, r *http.Request) {
	m, err := method(r)
	if err != nil || m == stripetest.CardThreeDS {
		http.Error(w, "unknown payment method", http.StatusBadRequest)
		return
	}
	cs, err := f.stripe.CompleteSession(r.PathValue("id"), m)
	switch {
	case errors.Is(err, stripetest.ErrNotFound):
		notFound(w, err)
		return
	case err != nil:
		render(w, http.StatusConflict, f.sessionPage(cs, "This session can no longer be paid."))
		return
	}
	f.emitSession(cs)
	if cs.Status == "complete" && cs.SuccessURL != "" {
		http.Redirect(w, r, successURL(cs), http.StatusSeeOther)
		return
	}
	render(w, http.StatusPaymentRequired, f.sessionPage(cs, "Your card was declined."))
}

func (f *fake) intentPage(pi stripetest.IntentInfo, message string) pageData {
	d := pageData{Title: "Pay", ID: pi.ID, Status: pi.Status, Amount: money(pi.Amount, pi.Currency), Message: message,
		Open: pi.Status == stripe.RequiresPaymentMethod || pi.Status == stripe.RequiresAction, ThreeDS: pi.Status == stripe.RequiresPaymentMethod}
	if pi.Status == stripe.RequiresAction && message == "" {
		d.Message = "Your bank asks you to authenticate: Pay completes it, Decline fails it."
	}
	if pi.Invoice != "" {
		d.Title = "Pay the invoice"
	}
	return d
}

func (f *fake) payPage(w http.ResponseWriter, r *http.Request) {
	pi, err := f.stripe.LookupIntent(intentID(r.PathValue("secret")))
	if err != nil {
		notFound(w, err)
		return
	}
	render(w, http.StatusOK, f.intentPage(pi, ""))
}

func (f *fake) paySubmit(w http.ResponseWriter, r *http.Request) {
	m, err := method(r)
	if err != nil {
		http.Error(w, "unknown payment method", http.StatusBadRequest)
		return
	}
	pi, err := f.stripe.Confirm(intentID(r.PathValue("secret")), m)
	switch {
	case errors.Is(err, stripetest.ErrNotFound):
		notFound(w, err)
		return
	case err != nil:
		render(w, http.StatusConflict, f.intentPage(pi, "This payment can no longer be paid."))
		return
	}
	f.emitIntent(pi.ID)
	message := ""
	switch pi.Status {
	case stripe.Succeeded:
		message = "Paid."
	case stripe.RequiresPaymentMethod:
		message = "Your card was declined."
	}
	render(w, http.StatusOK, f.intentPage(pi, message))
}
