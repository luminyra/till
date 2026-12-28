package fakestate_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/fakestate"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
)

type inner struct {
	Shown  string `json:"shown"`
	hidden int64
}

type outer struct {
	Any    any `json:"-"`
	Extra  map[string]any
	text   map[string]string
	ptr    *inner
	none   *inner
	byName map[string]*inner
	list   []inner
	empty  []inner
	body   []byte
	at     time.Time
	on     bool
	inner
}

func TestRoundTrip(t *testing.T) {
	in := outer{Any: "ch_1", Extra: map[string]any{"code": "declined"}, text: map[string]string{"a": "b"},
		ptr: &inner{"x", 1 << 60}, byName: map[string]*inner{"k": {"y", 2}}, list: []inner{{"z", 3}},
		body: []byte("{}\n"), at: time.Date(2026, 12, 26, 1, 2, 3, 4, time.UTC), on: true, inner: inner{"e", 5}}
	data, err := fakestate.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out outer
	if err := fakestate.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("got %+v\nwant %+v", out, in)
	}
}

func TestErrors(t *testing.T) {
	if _, err := fakestate.Marshal(struct{ f func() }{}); err == nil {
		t.Error("a function was kept")
	}
	if _, err := fakestate.Marshal(map[string]chan int{"a": nil}); err == nil {
		t.Error("a channel in a map was kept")
	}
	if _, err := fakestate.Marshal([]func(){nil}); err == nil {
		t.Error("a function in a list was kept")
	}
	for _, data := range []string{`{"gone":1}`, `[]`, `{"ptr":{"hidden":"x"}}`, `{"byName":[]}`, `{"byName":{"k":1}}`, `{"list":{}}`, `{"list":[1]}`} {
		if err := fakestate.Unmarshal([]byte(data), new(outer)); err == nil {
			t.Errorf("%s was read", data)
		}
	}
}

// Every fake says the same after its state went through Save and Restore.
func TestFakes(t *testing.T) {
	stripe := stripetest.Unstarted()
	stripe.AddPrice("price_pro", 1500, "usd", "month", 1)
	declined := stripe.NewIntent(700, "usd", map[string]string{"till_payment": "pay_1"})
	stripe.Pay(declined, stripetest.CardDeclined)
	paid := stripe.NewIntent(900, "usd", nil)
	stripe.Pay(paid, stripetest.CardVisa)
	stripe.RefundDashboard(paid, 100)
	if _, err := stripe.OpenDispute(paid); err != nil {
		t.Fatal(err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	alipaytest.UseKeys(key, key)
	wechatpaytest.UseKeys(key, key)
	alipay := alipaytest.Unstarted()
	alipay.PlaceTrade("pay_a", 500)
	alipay.ConsoleRefund("pay_a", "back", 200)
	alipay.Move(alipaytest.Movement{Type: "提现", Amount: -100})
	wechat := wechatpaytest.Unstarted()
	wechat.PlaceOrder("pay_w", 600)
	refund := wechat.ConsoleRefund("pay_w", 300, "SUCCESS")

	root, appKey := appstoretest.NewRoot(), appstoretest.NewKey()
	apple := appstoretest.Unstarted(root, appKey, "http://fake")
	sub := apple.Subscribe(appstoretest.Purchase{Account: "a", Product: "pro", Price: 100, Currency: "USD"})
	apple.Notification("SUBSCRIBED", "INITIAL_BUY", sub.ID, true)

	again := map[string]fakestate.Keeper{"stripe": stripetest.Unstarted(), "alipay": alipaytest.Unstarted(),
		"wechatpay": wechatpaytest.Unstarted(), "appstore": appstoretest.Unstarted(root, appKey, "http://fake")}
	for name, before := range map[string]fakestate.Keeper{"stripe": stripe, "alipay": alipay, "wechatpay": wechat, "appstore": apple} {
		saved, err := before.Save()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := again[name].Restore(saved); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := again[name].Save(); err != nil || string(got) != string(saved) {
			t.Errorf("%s: %v\n%s\nwant\n%s", name, err, got, saved)
		}
		if err := again[name].Restore([]byte(`{"nope":1}`)); err == nil {
			t.Errorf("%s took a state that is not its own", name)
		}
	}

	s := again["stripe"].(*stripetest.Server)
	if got, want := s.Intent(paid), stripe.Intent(paid); !reflect.DeepEqual(got, want) || got.LatestCharge == nil {
		t.Errorf("intent %+v, want %+v", got, want)
	}
	if d, err := s.CloseDispute(paid, true); err != nil || d.Status != "won" {
		t.Errorf("dispute: %+v, %v", d, err)
	}
	// Both maps of the state hold a refund of WeChat Pay's; the fake changes
	// it by its number.
	w := again["wechatpay"].(*wechatpaytest.Server)
	if w.Refunded("pay_w") != 300 {
		t.Errorf("refunded %d", w.Refunded("pay_w"))
	}
	w.RefundNotification(refund.OutRefundNo)
	// A renewal starts from the latest transaction, and changes it in the list.
	a := again["appstore"].(*appstoretest.Server)
	if _, err := a.Upgrade(sub.ID, "max", 200); err != nil {
		t.Fatal(err)
	}
	if list := a.Transactions(); len(list) != 2 || !list[0].Upgraded {
		t.Errorf("transactions %+v", list)
	}
	if err := a.Restore([]byte(`{"Subs":{"1":{"latest":{"ID":"9"}}}}`)); err == nil {
		t.Error("a subscription without its transaction was taken")
	}
}

// What till knows by its number stays known: a fake that starts over, its file
// lost, or goes on from an older one, gives none of the numbers again.
func TestNumbersAreNotRepeated(t *testing.T) {
	root, appKey := appstoretest.NewRoot(), appstoretest.NewKey()
	seen := map[string]bool{}
	give := func(id string) {
		t.Helper()
		if id == "" || seen[id] {
			t.Errorf("number %q was given twice", id)
		}
		seen[id] = true
	}
	alipay, wechat := alipaytest.Unstarted(), wechatpaytest.Unstarted()
	oldA, errA := alipay.Save()
	oldW, errW := wechat.Save()
	if err := errors.Join(errA, errW); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		switch i {
		case 1: // lost
			alipay, wechat = alipaytest.Unstarted(), wechatpaytest.Unstarted()
		case 2: // older than till's database
			if err := errors.Join(alipay.Restore(oldA), wechat.Restore(oldW)); err != nil {
				t.Fatal(err)
			}
		}
		// A person starts a fake again no sooner than this.
		time.Sleep(20 * time.Millisecond)
		alipay.PlaceTrade("pay_1", 500)
		trade, _ := alipay.Trade("pay_1")
		give("trade " + trade.TradeNo)
		for range 2 {
			v, err := url.ParseQuery(string(alipay.Notification("pay_1")))
			if err != nil {
				t.Fatal(err)
			}
			give("alipay " + v.Get("notify_id"))
		}
		wechat.PlaceOrder("pay_1", 600)
		order, _ := wechat.Order("pay_1")
		give("order " + order.TransactionID)
		refund := wechat.ConsoleRefund("pay_1", 300, "SUCCESS")
		give("refund " + refund.RefundID)
		_, paid := wechat.Notification("pay_1")
		_, refunded := wechat.RefundNotification(refund.OutRefundNo)
		for _, body := range [][]byte{paid, refunded} {
			var n struct{ ID string }
			if err := json.Unmarshal(body, &n); err != nil {
				t.Fatal(err)
			}
			give("wechatpay " + n.ID)
		}
		give("apple " + appstoretest.Unstarted(root, appKey, "http://fake").Subscribe(appstoretest.Purchase{Account: "a", Product: "pro", Price: 100, Currency: "USD"}).ID)
	}
}

// A fake whose file leaves out a map, or has none, takes payments all the same.
func TestMissingMaps(t *testing.T) {
	root, appKey := appstoretest.NewRoot(), appstoretest.NewKey()
	for _, state := range []string{"{}", "null", "of nulls"} {
		stripe, alipay, wechat := stripetest.Unstarted(), alipaytest.Unstarted(), wechatpaytest.Unstarted()
		apple := appstoretest.Unstarted(root, appKey, "http://fake")
		for name, k := range map[string]fakestate.Keeper{"stripe": stripe, "alipay": alipay, "wechatpay": wechat, "appstore": apple} {
			data := []byte(state)
			if state == "of nulls" {
				saved, err := k.Save()
				if err != nil {
					t.Fatal(err)
				}
				data = regexp.MustCompile(`\{\}`).ReplaceAll(saved, []byte("null"))
			}
			if err := k.Restore(data); err != nil {
				t.Fatalf("%s: %s: %v", name, data, err)
			}
		}
		stripe.AddPrice("price_pro", 1500, "usd", "month", 1)
		intent := stripe.NewIntent(900, "usd", nil)
		stripe.Pay(intent, stripetest.CardVisa)
		stripe.RefundDashboard(intent, 100)
		if _, err := stripe.OpenDispute(intent); err != nil {
			t.Error(err)
		}
		alipay.PlaceTrade("pay_1", 500)
		wechat.PlaceOrder("pay_1", 600)
		wechat.ConsoleRefund("pay_1", 300, "SUCCESS")
		apple.Subscribe(appstoretest.Purchase{Account: "a", Product: "pro", Price: 100, Currency: "USD"})
	}
}

type note struct {
	text string
	err  error
}

func (n *note) Save() ([]byte, error) { return fakestate.Marshal(n.text) }
func (n *note) Restore(data []byte) error {
	return errors.Join(n.err, fakestate.Unmarshal(data, &n.text))
}

func TestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	n := &note{text: "first"}
	f, err := fakestate.Open(path, map[string]fakestate.Keeper{"note": n})
	if err != nil {
		t.Fatal(err)
	}
	var failed error
	h := f.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.text = r.URL.Path
		w.Header().Set("X-Fake", "yes")
		w.WriteHeader(http.StatusCreated)
	}), func(err error) { failed = err })
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/second", nil))
	if rec.Code != http.StatusCreated || rec.Header().Get("X-Fake") != "yes" || failed != nil {
		t.Fatalf("answer %d %v, %v", rec.Code, rec.Header(), failed)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file %v, %v", fi, err)
	}
	var read note
	if _, err := fakestate.Open(path, map[string]fakestate.Keeper{"note": &read, "new": &note{}}); err != nil || read.text != "/second" {
		t.Fatalf("read %q, %v", read.text, err)
	}

	if _, err := fakestate.Open(path, map[string]fakestate.Keeper{"note": &note{err: errors.New("no")}}); err == nil || !strings.Contains(err.Error(), "note") {
		t.Errorf("a state that is refused: %v", err)
	}
	if err := os.WriteFile(path, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fakestate.Open(path, nil); err == nil {
		t.Error("a broken file was read")
	}
	if _, err := fakestate.Open(t.TempDir(), nil); err == nil {
		t.Error("a directory was read")
	}
	if _, err := fakestate.Open(filepath.Join(path, "x"), nil); err == nil {
		t.Error("a file under a file was read")
	}
	if _, err := fakestate.Open(filepath.Join(t.TempDir(), "no", "dir"), map[string]fakestate.Keeper{}); err == nil {
		t.Error("a file that cannot be written was taken")
	}

	// The directory goes away while the fake runs: nobody hears of a payment
	// that is not kept.
	if err := os.RemoveAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/third", nil))
	if rec.Code != http.StatusInternalServerError || failed == nil {
		t.Errorf("answer %d, %v", rec.Code, failed)
	}
}

// A write that was killed leaves its temporary file, as large as the state:
// the next start removes it, and nothing that is not one.
func TestLeftovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	others := []string{path + ".old", path + ".", path + ".1a", filepath.Join(filepath.Dir(path), "other.json.12")}
	for _, name := range append([]string{path + ".123", path + ".4567890"}, others...) {
		if err := os.WriteFile(name, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(path+".99", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := fakestate.Open(path, map[string]fakestate.Keeper{"note": &note{text: "x"}}); err != nil {
		t.Fatal(err)
	}
	left, err := filepath.Glob(filepath.Join(filepath.Dir(path), "*"))
	want := append(others, path, path+".99")
	slices.Sort(want)
	if err != nil || !slices.Equal(left, want) {
		t.Errorf("left %q, want %q, %v", left, want, err)
	}
}

func TestNoFile(t *testing.T) {
	f, err := fakestate.Open("", nil)
	if f != nil || err != nil || f.Write() != nil {
		t.Fatalf("%v, %v", f, err)
	}
	called := false
	f.Handler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }), nil).ServeHTTP(nil, nil)
	if !called {
		t.Error("the handler was not served")
	}
}
