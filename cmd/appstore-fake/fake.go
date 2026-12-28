package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/fakestate"
)

// fake is the fake App Store and its control API.
type fake struct {
	cfg     config
	store   *appstoretest.Server
	state   *fakestate.File
	log     *slog.Logger
	notices chan []byte
	client  *http.Client
	// retries are the waits between attempts to post a notification. One
	// that fails them all is left to the notification history.
	retries []time.Duration
}

func newFake(cfg config, store *appstoretest.Server, logger *slog.Logger) (*fake, error) {
	state, err := fakestate.Open(cfg.stateFile, map[string]fakestate.Keeper{"appstore": store})
	if err != nil {
		return nil, err
	}
	return &fake{cfg: cfg, store: store, state: state, log: logger, notices: make(chan []byte, 1024), client: &http.Client{Timeout: 15 * time.Second},
		retries: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 30 * time.Second}}, nil
}

func (f *fake) handler() http.Handler {
	mux := http.NewServeMux()
	api := f.store.Handler()
	mux.Handle("/inApps/", api)
	mux.Handle("/ocsp", api)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /fake/transactions", f.list)
	mux.HandleFunc("POST /fake/purchases", f.purchase)
	mux.HandleFunc("POST /fake/transactions/{id}/refund", f.refund)
	mux.HandleFunc("POST /fake/transactions/{id}/reverse-refund", f.change("REFUND_REVERSED", "", func(r *http.Request) (appstoretest.Transaction, error) {
		return f.store.ReverseRefund(r.PathValue("id"))
	}))
	sub := func(path, typ, subtype string, do func(original string) (appstoretest.Transaction, error)) {
		mux.HandleFunc("POST /fake/subscriptions/{id}/"+path, f.change(typ, subtype, func(r *http.Request) (appstoretest.Transaction, error) { return do(r.PathValue("id")) }))
	}
	status := func(st appstore.Status) func(string) (appstoretest.Transaction, error) {
		return func(id string) (appstoretest.Transaction, error) { return f.store.SetStatus(id, st) }
	}
	renews := func(on bool) func(string) (appstoretest.Transaction, error) {
		return func(id string) (appstoretest.Transaction, error) { return f.store.SetRenews(id, on) }
	}
	sub("renew", "DID_RENEW", "", f.store.Renew)
	sub("grace", "DID_FAIL_TO_RENEW", "GRACE_PERIOD", status(appstore.GracePeriod))
	sub("fail", "DID_FAIL_TO_RENEW", "", status(appstore.BillingRetry))
	sub("expire", "EXPIRED", "VOLUNTARY", status(appstore.Expired))
	sub("cancel", "DID_CHANGE_RENEWAL_STATUS", "AUTO_RENEW_DISABLED", renews(false))
	sub("resume", "DID_CHANGE_RENEWAL_STATUS", "AUTO_RENEW_ENABLED", renews(true))
	mux.HandleFunc("POST /fake/subscriptions/{id}/upgrade", f.upgrade)
	return f.state.Handler(mux, func(err error) { f.log.Error("state not written", slog.Any("error", err)) })
}

// view is a transaction as the control API returns it.
type view struct {
	ID       string `json:"transaction_id"`
	Original string `json:"original_transaction_id"`
	Product  string `json:"product_id"`
	Token    string `json:"app_account_token,omitempty"`
	Price    int64  `json:"price"`
	Currency string `json:"currency"`
	Refunded int64  `json:"revocation_percentage,omitempty"`
	// Signed is what StoreKit would give the app to hand in to till.
	Signed string `json:"signed_transaction,omitempty"`
}

func viewOf(t appstoretest.Transaction) view {
	return view{ID: t.ID, Original: t.Original, Product: t.Product, Token: t.Token, Price: t.Price, Currency: t.Currency, Refunded: t.Share}
}

func (f *fake) answer(w http.ResponseWriter, t appstoretest.Transaction) {
	v := viewOf(t)
	v.Signed = f.store.Signed(t.ID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fake) list(w http.ResponseWriter, _ *http.Request) {
	out := []view{}
	for _, t := range f.store.Transactions() {
		out = append(out, viewOf(t))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"transactions": out})
}

// purchase buys a product, with the app account token that till gave the app.
func (f *fake) purchase(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("product")
	p, ok := f.cfg.products[id]
	if !ok {
		http.Error(w, "no such product: give it with -product", http.StatusNotFound)
		return
	}
	quantity, err := strconv.ParseInt(cmp.Or(r.FormValue("quantity"), "1"), 10, 64)
	if err != nil || quantity < 1 || quantity > 10 {
		http.Error(w, "quantity must be 1 to 10", http.StatusBadRequest)
		return
	}
	in := appstoretest.Purchase{Account: cmp.Or(r.FormValue("account"), r.FormValue("token")), Product: id, Token: r.FormValue("token"),
		Price: p.price, Currency: p.currency, Period: p.period, Trial: r.FormValue("trial") == "true"}
	var t appstoretest.Transaction
	typ, subtype := "ONE_TIME_CHARGE", ""
	if p.period > 0 {
		t, typ, subtype = f.store.Subscribe(in), "SUBSCRIBED", "INITIAL_BUY"
		if t.Original != t.ID {
			subtype = "RESUBSCRIBE"
		}
	} else {
		in.Quantity, in.Price = quantity, p.price*quantity
		t = f.store.Buy(in)
	}
	f.notify(typ, subtype, t.ID)
	f.answer(w, t)
}

// change serves a change of a transaction, and posts its notification.
func (f *fake) change(typ, subtype string, do func(*http.Request) (appstoretest.Transaction, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, err := do(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		f.notify(typ, subtype, t.ID)
		f.answer(w, t)
	}
}

func (f *fake) refund(w http.ResponseWriter, r *http.Request) {
	percent, err := strconv.ParseInt(cmp.Or(r.FormValue("percent"), "100"), 10, 64)
	if err != nil || percent < 1 || percent > 100 {
		http.Error(w, "percent must be 1 to 100", http.StatusBadRequest)
		return
	}
	f.change("REFUND", "", func(r *http.Request) (appstoretest.Transaction, error) {
		return f.store.Refund(r.PathValue("id"), percent*1000)
	})(w, r)
}

func (f *fake) upgrade(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("product")
	p, ok := f.cfg.products[id]
	if !ok || p.period == 0 {
		http.Error(w, "no such subscription: give it with -product", http.StatusNotFound)
		return
	}
	f.change("DID_CHANGE_RENEWAL_PREF", "UPGRADE", func(r *http.Request) (appstoretest.Transaction, error) {
		return f.store.Upgrade(r.PathValue("id"), id, p.price)
	})(w, r)
}

// notify makes a notification and queues it. Until it is delivered, the
// notification history lists it as missed.
func (f *fake) notify(typ, subtype, id string) {
	body := f.store.Notification(typ, subtype, id, true)
	if f.cfg.notifyURL == "" {
		return
	}
	select {
	case f.notices <- body:
	default:
		f.log.Warn("too many notifications waiting; left to the history", slog.String("type", typ))
	}
}

// deliver posts the notifications, one after another, until ctx is done.
func (f *fake) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case body := <-f.notices:
			if !sleep(ctx, f.cfg.notifyDelay) {
				return
			}
			for i := 0; !f.post(ctx, body); i++ {
				if i == len(f.retries) {
					f.log.Warn("notification not taken; left to the history")
					break
				}
				if !sleep(ctx, f.retries[i]) {
					return
				}
			}
		}
	}
}

func (f *fake) post(ctx context.Context, body []byte) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.cfg.notifyURL, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		f.log.Info("till not reached", slog.Any("error", err))
		return false
	}
	_ = resp.Body.Close()
	// Apple takes 200 to 206 for a success.
	if resp.StatusCode < 200 || resp.StatusCode > 206 {
		f.log.Info("notification refused", slog.Int("status", resp.StatusCode))
		return false
	}
	f.store.Delivered(body)
	return true
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
