package main

import (
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	ward "github.com/luminyra/ward/sdk/go"
)

// shop serves the pages.
type shop struct {
	config
	log           *slog.Logger
	verifier      *ward.Verifier
	client        *http.Client
	payments      paymentv1.PaymentServiceClient
	subscriptions paymentv1.SubscriptionServiceClient
}

// handler serves the shop under the path of its URL. Every page but the
// sign-in's needs an operator.
func (s *shop) handler() http.Handler {
	pages := http.NewServeMux()
	pages.HandleFunc("GET /{$}", s.home)
	pages.HandleFunc("POST /buy", s.buy)
	pages.HandleFunc("GET /back/{reference}", s.back)
	pages.HandleFunc("GET /payments/{id}", s.payment)
	pages.HandleFunc("POST /payments/{id}/cancel", s.cancel)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", s.login)
	mux.HandleFunc("GET /callback", s.callback)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, style)
	})
	mux.Handle("/", s.operators(pages))

	u, _ := url.Parse(s.url)
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	root.Handle(u.Path+"/", http.StripPrefix(u.Path, mux))
	if u.Path != "" {
		root.Handle(u.Path, http.RedirectHandler(s.url+"/", http.StatusSeeOther))
	}
	return headers(http.NewCrossOriginProtection().Handler(root))
}

// policy is what a page may do, with styles from where they are.
func policy(styles string) string {
	return "default-src 'none'; style-src " + styles + "; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
}

// headers are of every answer: nothing of a page runs, is framed or kept.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy("'self'"))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Robots-Tag", "noindex")
		next.ServeHTTP(w, r)
	})
}

// cashierURL is the provider-hosted checkout page returned by till.
func (s *shop) cashierURL(p *paymentv1.Payment) string {
	if p.GetFlow() == paymentv1.Flow_FLOW_CHECKOUT {
		u, err := url.Parse(p.GetCheckoutUrl())
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			return p.GetCheckoutUrl()
		}
	}
	return ""
}

func open(p *paymentv1.Payment) bool {
	return p.GetStatus() == paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_PAYMENT || p.GetStatus() == paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_ACTION
}

// refused is what the shop, or till, does not take.
type refused string

func (e refused) Error() string { return string(e) }

// said answers a failed call: with till's own words when it refused.
func (s *shop) said(w http.ResponseWriter, r *http.Request, err error) {
	if no, ok := errors.AsType[refused](err); ok {
		s.failed(w, r, http.StatusBadRequest, string(no), err)
		return
	}
	if st, ok := status.FromError(err); ok {
		code := http.StatusConflict
		switch st.Code() {
		case codes.InvalidArgument:
			code = http.StatusBadRequest
		case codes.NotFound:
			code = http.StatusNotFound
		case codes.Unavailable, codes.DeadlineExceeded, codes.Internal, codes.Unknown, codes.Unauthenticated:
			code = http.StatusBadGateway
		}
		s.failed(w, r, code, st.Message(), err)
		return
	}
	s.failed(w, r, http.StatusBadGateway, "Something did not answer. Try again.", err)
}

// home is the shop: what there is to buy, and what was bought.
func (s *shop) home(w http.ResponseWriter, r *http.Request) {
	ctx, me := r.Context(), person(r).UserID
	v := view{Title: "Try a payment", Me: person(r), CanStripe: true}
	packs, err := s.payments.ListPacks(ctx, &paymentv1.ListPacksRequest{})
	if err != nil {
		s.said(w, r, err)
		return
	}
	v.Packs = packs.GetPacks()
	plans, err := s.subscriptions.ListPlans(ctx, &paymentv1.ListPlansRequest{})
	if err != nil {
		s.said(w, r, err)
		return
	}
	v.Plans = plans.GetPlans()
	subs, err := s.subscriptions.ListSubscriptions(ctx, &paymentv1.ListSubscriptionsRequest{CustomerId: me, PageSize: 10})
	if err != nil {
		s.said(w, r, err)
		return
	}
	for _, sub := range subs.GetSubscriptions() {
		v.Subscriptions = append(v.Subscriptions, subscription{Subscription: sub, Cashier: sub.GetCheckoutUrl()})
	}
	made, err := s.payments.ListPayments(ctx, &paymentv1.ListPaymentsRequest{CustomerId: me, PageSize: 20})
	if err != nil {
		s.said(w, r, err)
		return
	}
	v.Payments = made.GetPayments()
	s.render(w, r, http.StatusOK, "home", v)
}

// The ways to pay, by the value of the form's field.
var flows = map[string]paymentv1.Flow{
	"checkout": paymentv1.Flow_FLOW_CHECKOUT,
}

var amountPattern = regexp.MustCompile(`^([0-9]{1,6})(?:\.([0-9]{1,2}))?$`)

// cents reads an amount such as 12.50. The shop's currencies, CNY and USD,
// have two decimals.
func cents(s string) (int64, error) {
	m := amountPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, refused("Give an amount such as 12.50.")
	}
	n, err := strconv.ParseInt(m[1]+(m[2] + "00")[:2], 10, 64)
	if err != nil || n == 0 {
		return 0, refused("Give an amount such as 12.50.")
	}
	return n, nil
}

// buy makes a payment, or a subscription, and shows it. What to buy is
// order, credit, pack:<id> or plan:<id>.
func (s *shop) buy(w http.ResponseWriter, r *http.Request) {
	what, id, _ := strings.Cut(r.FormValue("what"), ":")
	method := r.FormValue("method")
	me, reference := person(r).UserID, "demo-"+strings.ToLower(rand.Text()[:12])
	flow, ok := flows[method]
	if !ok {
		s.said(w, r, refused("Choose a way to pay."))
		return
	}
	if what == "plan" {
		if flow != paymentv1.Flow_FLOW_CHECKOUT {
			s.said(w, r, refused("A plan is paid at Stripe Checkout."))
			return
		}
		sub, err := s.subscriptions.CreateSubscription(r.Context(), &paymentv1.CreateSubscriptionRequest{CustomerId: me, PlanId: id, Flow: flow,
			Reference: reference, IdempotencyKey: reference, SuccessUrl: s.url + "/", CancelUrl: s.url + "/"})
		if err != nil {
			s.said(w, r, err)
			return
		}
		to := sub.GetCheckoutUrl()
		if to == "" {
			to = s.url + "/"
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	req := &paymentv1.CreatePaymentRequest{CustomerId: me, Flow: flow, Reference: reference, IdempotencyKey: reference,
		SuccessUrl: s.url + "/back/" + reference, CancelUrl: s.url + "/back/" + reference}
	switch what {
	case "pack":
		req.Pack, req.Description = id, "Credit pack"
	case "order", "credit":
		amount, err := cents(r.FormValue("amount"))
		if err != nil {
			s.said(w, r, err)
			return
		}
		req.Amount, req.Currency = amount, r.FormValue("currency")
		req.Purpose, req.Description = paymentv1.Purpose_PURPOSE_ORDER, "Demo order"
		if what == "credit" {
			req.Purpose, req.Description = paymentv1.Purpose_PURPOSE_TOP_UP, "Credit"
		}
	default:
		s.said(w, r, refused("Choose what to buy."))
		return
	}
	p, err := s.payments.CreatePayment(r.Context(), req)
	if err != nil {
		s.said(w, r, err)
		return
	}
	http.Redirect(w, r, s.url+"/payments/"+url.PathEscape(p.GetId()), http.StatusSeeOther)
}

// back is where a cashier sends the customer: the payment of a reference,
// which has its ID only once it was made.
func (s *shop) back(w http.ResponseWriter, r *http.Request) {
	made, err := s.payments.ListPayments(r.Context(), &paymentv1.ListPaymentsRequest{CustomerId: person(r).UserID, PageSize: 100})
	if err != nil {
		s.said(w, r, err)
		return
	}
	var to strings.Builder
	to.WriteString(s.url + "/")
	for _, p := range made.GetPayments() {
		if p.GetReference() == r.PathValue("reference") {
			to.WriteString("payments/" + url.PathEscape(p.GetId()))
			break
		}
	}
	http.Redirect(w, r, to.String(), http.StatusSeeOther)
}

// mine reads a payment of the person's own.
func (s *shop) mine(r *http.Request) (*paymentv1.Payment, error) {
	p, err := s.payments.GetPayment(r.Context(), &paymentv1.GetPaymentRequest{Id: r.PathValue("id")})
	if err == nil && p.GetCustomerId() != person(r).UserID {
		return nil, refused("This payment is somebody else's: look at it in the console.")
	}
	return p, err
}

func (s *shop) payment(w http.ResponseWriter, r *http.Request) {
	p, err := s.mine(r)
	if err != nil {
		s.said(w, r, err)
		return
	}
	v := view{Title: "Payment", Me: person(r), Payment: p, Open: open(p), Cashier: s.cashierURL(p), Refresh: !settled(p)}
	if s.console != "" {
		v.ConsoleLink = s.console + "/#/till/payments/" + url.PathEscape(p.GetId())
	}
	s.render(w, r, http.StatusOK, "payment", v)
}

// settled reports whether a payment waits for nobody.
func settled(p *paymentv1.Payment) bool {
	return p.GetStatus() == paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED || p.GetStatus() == paymentv1.PaymentStatus_PAYMENT_STATUS_CANCELED
}

func (s *shop) cancel(w http.ResponseWriter, r *http.Request) {
	p, err := s.mine(r)
	if err == nil {
		_, err = s.payments.CancelPayment(r.Context(), &paymentv1.CancelPaymentRequest{Id: p.GetId()})
	}
	if err != nil {
		s.said(w, r, err)
		return
	}
	http.Redirect(w, r, s.url+"/payments/"+url.PathEscape(p.GetId()), http.StatusSeeOther)
}
