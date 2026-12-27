package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	ward "github.com/luminyra/ward/sdk"
)

// shop serves the pages.
type shop struct {
	config
	log           *slog.Logger
	verifier      *ward.Verifier
	client        *http.Client
	payments      paymentv1.PaymentServiceClient
	subscriptions paymentv1.SubscriptionServiceClient
	apple         paymentv1.AppStoreServiceClient
}

// handler serves the shop under the path of its URL. Every page but the
// sign-in's needs an operator, the fakes' too.
func (s *shop) handler() http.Handler {
	pages := http.NewServeMux()
	pages.HandleFunc("GET /{$}", s.home)
	pages.HandleFunc("POST /buy", s.buy)
	pages.HandleFunc("GET /back/{reference}", s.back)
	pages.HandleFunc("GET /payments/{id}", s.payment)
	pages.HandleFunc("POST /payments/{id}/cancel", s.cancel)
	pages.HandleFunc("POST /payments/{id}/dispute", s.dispute)
	// What a customer's browser opens at a provider, and no more: not the
	// APIs, nor what controls the fakes.
	if s.stripe != "" {
		cashier := s.cashier("/stripe", s.stripe)
		for _, p := range []string{"GET /stripe/checkout/{id}", "POST /stripe/checkout/{id}", "GET /stripe/pay/{secret}", "POST /stripe/pay/{secret}"} {
			pages.Handle(p, cashier)
		}
	}
	if s.china != "" {
		cashier := s.cashier("/china", s.china)
		for _, p := range []string{"GET /china/gateway.do", "POST /china/alipay/trades/{no}/pay", "GET /china/wechatpay/h5/{no}", "POST /china/wechatpay/orders/{no}/pay"} {
			pages.Handle(p, cashier)
		}
	}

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

// cashier passes the pages of a fake on, without who asks for them.
func (s *shop) cashier(prefix, fake string) http.Handler {
	to, _ := url.Parse(fake)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Path, r.Out.URL.RawPath = strings.TrimPrefix(r.Out.URL.Path, prefix), ""
			r.SetURL(to)
			r.Out.Header.Del("Cookie")
			r.Out.Header.Del("Authorization")
		},
		ModifyResponse: func(resp *http.Response) error {
			// Those of headers stand.
			for _, name := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "Cache-Control", "X-Robots-Tag"} {
				resp.Header.Del(name)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Security-Policy", policy("'self'"))
			s.failed(w, r, http.StatusBadGateway, "The simulated cashier cannot be reached.", err)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The fakes write their styles in the page.
		w.Header().Set("Content-Security-Policy", policy("'unsafe-inline'"))
		proxy.ServeHTTP(w, r)
	})
}

// cashierURL is where the customer pays a payment, or empty: only the fakes'
// pages are opened, whatever till was set up with.
func (s *shop) cashierURL(p *paymentv1.Payment) string {
	switch p.GetFlow() {
	case paymentv1.Flow_FLOW_CHECKOUT:
		return s.through("/stripe", s.stripe, p.GetCheckoutUrl())
	case paymentv1.Flow_FLOW_PAYMENT_INTENT:
		if s.stripe != "" && p.GetClientSecret() != "" {
			return s.url + "/stripe/pay/" + url.PathEscape(p.GetClientSecret())
		}
	case paymentv1.Flow_FLOW_ALIPAY_PAGE, paymentv1.Flow_FLOW_ALIPAY_WAP, paymentv1.Flow_FLOW_WECHAT_H5:
		return s.through("/china", s.china, p.GetRedirectUrl())
	case paymentv1.Flow_FLOW_WECHAT_NATIVE:
		// In place of scanning the code, the page of the same order.
		if s.china != "" && p.GetCodeUrl() != "" {
			return s.url + "/china/wechatpay/h5/" + url.PathEscape(p.GetId())
		}
	}
	return ""
}

func (s *shop) through(prefix, fake, address string) string {
	rest, ok := strings.CutPrefix(address, fake+"/")
	if fake == "" || !ok {
		return ""
	}
	return s.url + prefix + "/" + rest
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
	v := view{Title: "Try a payment", Me: person(r), CanStripe: s.stripe != "", CanChina: s.china != "", CanApple: s.appstore != ""}
	packs, err := s.payments.ListPacks(ctx, &paymentv1.ListPacksRequest{})
	if err != nil {
		s.said(w, r, err)
		return
	}
	v.Packs = packs.GetPacks()
	if s.stripe != "" {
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
			v.Subscriptions = append(v.Subscriptions, subscription{Subscription: sub, Cashier: s.through("/stripe", s.stripe, sub.GetCheckoutUrl())})
		}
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
	"checkout":      paymentv1.Flow_FLOW_CHECKOUT,
	"card":          paymentv1.Flow_FLOW_PAYMENT_INTENT,
	"alipay":        paymentv1.Flow_FLOW_ALIPAY_PAGE,
	"wechat-native": paymentv1.Flow_FLOW_WECHAT_NATIVE,
	"wechat-h5":     paymentv1.Flow_FLOW_WECHAT_H5,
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
	if method == "app-store" {
		s.buyInAppStore(w, r, what, id)
		return
	}
	flow, ok := flows[method]
	if !ok {
		s.said(w, r, refused("Choose a way to pay."))
		return
	}
	if what == "plan" {
		if flow != paymentv1.Flow_FLOW_CHECKOUT {
			s.said(w, r, refused("A plan is paid at Stripe Checkout or in the App Store."))
			return
		}
		sub, err := s.subscriptions.CreateSubscription(r.Context(), &paymentv1.CreateSubscriptionRequest{CustomerId: me, PlanId: id, Flow: flow,
			Reference: reference, IdempotencyKey: reference, SuccessUrl: s.url + "/", CancelUrl: s.url + "/"})
		if err != nil {
			s.said(w, r, err)
			return
		}
		to := s.through("/stripe", s.stripe, sub.GetCheckoutUrl())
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
	if flow == paymentv1.Flow_FLOW_WECHAT_H5 {
		// An address of the documentation's: the payer's own is nobody's
		// business here, and the fake does not look at it.
		req.ClientIp = "192.0.2.1"
	}
	p, err := s.payments.CreatePayment(r.Context(), req)
	if err != nil {
		s.said(w, r, err)
		return
	}
	http.Redirect(w, r, s.url+"/payments/"+url.PathEscape(p.GetId()), http.StatusSeeOther)
}

// buyInAppStore buys a pack or a plan as an app does with StoreKit, and hands
// the signed transaction in to till.
func (s *shop) buyInAppStore(w http.ResponseWriter, r *http.Request, what, id string) {
	me := person(r).UserID
	if s.appstore == "" {
		s.said(w, r, refused("Choose a way to pay."))
		return
	}
	account, err := s.apple.GetAppStoreAccount(r.Context(), &paymentv1.GetAppStoreAccountRequest{CustomerId: me})
	if err != nil {
		s.said(w, r, err)
		return
	}
	product := ""
	for _, p := range account.GetProducts() {
		if what == "pack" && p.GetPack() == id || what == "plan" && p.GetPlanId() == id {
			product = p.GetProductId()
		}
	}
	if product == "" || id == "" {
		s.said(w, r, refused("The App Store does not sell this. Choose a pack or a plan that it does."))
		return
	}
	var bought struct {
		Signed string `json:"signed_transaction"`
	}
	if err := s.ask(r.Context(), s.appstore+"/fake/purchases", url.Values{"product": {product}, "token": {account.GetAppAccountToken()}}, &bought); err != nil {
		s.said(w, r, err)
		return
	}
	done, err := s.apple.SubmitAppStoreTransaction(r.Context(), &paymentv1.SubmitAppStoreTransactionRequest{CustomerId: me, SignedTransaction: bought.Signed})
	if err != nil {
		s.said(w, r, err)
		return
	}
	to := s.url + "/"
	if p := done.GetPayment(); p != nil {
		to += "payments/" + url.PathEscape(p.GetId())
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ask posts a form to a fake and reads its answer.
func (s *shop) ask(ctx context.Context, address string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d: %s", req.URL.Path, resp.StatusCode, body)
	}
	return json.Unmarshal(body, out)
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
	v.CanDispute = s.stripe != "" && p.GetStripePaymentIntentId() != "" && p.GetStatus() == paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED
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

// dispute has the customer's bank dispute a card payment, or decide the
// dispute with outcome won or lost.
func (s *shop) dispute(w http.ResponseWriter, r *http.Request) {
	p, err := s.mine(r)
	if err != nil {
		s.said(w, r, err)
		return
	}
	if s.stripe == "" || p.GetStripePaymentIntentId() == "" {
		s.said(w, r, refused("Only a card payment can be disputed."))
		return
	}
	address, form := s.stripe+"/fake/payment_intents/"+url.PathEscape(p.GetStripePaymentIntentId())+"/dispute", url.Values{}
	done := "The bank took the dispute. It is among the disputes in the console in a moment."
	if outcome := r.FormValue("outcome"); outcome != "" {
		address, form = address+"/close", url.Values{"status": {outcome}}
		done = "The bank decided. The console says so in a moment."
	}
	var out struct{}
	if err := s.ask(r.Context(), address, form, &out); err != nil {
		s.failed(w, r, http.StatusConflict, "The simulated bank did not take that: the payment is disputed already, or its dispute is decided.", err)
		return
	}
	s.render(w, r, http.StatusOK, "message", view{Title: "Dispute", Text: done, Link: s.url + "/payments/" + url.PathEscape(p.GetId()), Label: "Back to the payment"})
}
