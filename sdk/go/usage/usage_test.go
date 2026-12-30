package usage_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/sdk/go/usage"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

func refusal(code codes.Code, reason string) error {
	s, err := status.New(code, reason).WithDetails(&errdetails.ErrorInfo{Reason: reason, Domain: "till.luminyra.dev"})
	if err != nil {
		panic(err)
	}
	return s.Err()
}

var (
	errInsufficient = refusal(codes.FailedPrecondition, "TILL_INSUFFICIENT_CREDIT")
	errDeleted      = refusal(codes.FailedPrecondition, "TILL_CUSTOMER_DELETED")
	errClosed       = refusal(codes.FailedPrecondition, "TILL_SPEND_CLOSED")
	errConflict     = refusal(codes.AlreadyExists, "TILL_IDEMPOTENCY_CONFLICT")
	errNoSpend      = refusal(codes.NotFound, "TILL_NOT_FOUND")
	errInvalid      = refusal(codes.InvalidArgument, "TILL_INVALID_ARGUMENT")
	errDown         = status.Error(codes.Unavailable, "down")
	errCrashed      = errors.New("the process is gone")
)

type spend struct {
	amount, captured int64
	request          *paymentv1.SpendCreditRequest
	status           paymentv1.SpendStatus
	expires          time.Time
}

// sweep is how long after its end till may take to give back a hold, which
// can not be captured by then.
const sweep = time.Minute

// ledger is a till with one customer, as far as spends go.
type ledger struct {
	mu        sync.Mutex
	available int64
	spends    map[string]*spend
	// deleted is set once the customer's account was deleted.
	deleted bool
}

func newLedger(credit int64) *ledger { return &ledger{available: credit, spends: map[string]*spend{}} }

// remove deletes the customer's account, as till does: what is held goes back.
func (l *ledger) remove() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deleted = true
	for _, s := range l.spends {
		if s.status == paymentv1.SpendStatus_SPEND_STATUS_HELD {
			s.status = paymentv1.SpendStatus_SPEND_STATUS_RELEASED
			l.available += s.amount
		}
	}
}

func (l *ledger) find(id string) *spend {
	for _, s := range l.spends {
		if s.status == paymentv1.SpendStatus_SPEND_STATUS_HELD && !time.Now().Before(s.expires.Add(sweep)) {
			s.status = paymentv1.SpendStatus_SPEND_STATUS_EXPIRED
			l.available += s.amount
		}
	}
	return l.spends[id]
}

func (s *spend) proto(id string) *paymentv1.Spend {
	return &paymentv1.Spend{Id: id, CustomerId: s.request.CustomerId, Currency: s.request.Currency, Amount: s.amount,
		CapturedAmount: s.captured, Status: s.status, Description: s.request.Description}
}

func (l *ledger) SpendCredit(_ context.Context, r *paymentv1.SpendCreditRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.Contains(r.Id, " ") {
		return nil, errInvalid
	}
	if s := l.find(r.Id); s != nil {
		if s.amount != r.Amount || s.request.Hold != r.Hold {
			return nil, errConflict
		}
		return s.proto(r.Id), nil
	}
	if l.deleted {
		return nil, errDeleted
	}
	if r.Amount > l.available {
		return nil, errInsufficient
	}
	l.available -= r.Amount
	s := &spend{amount: r.Amount, request: r, status: paymentv1.SpendStatus_SPEND_STATUS_POSTED}
	if r.Hold {
		s.status, s.expires = paymentv1.SpendStatus_SPEND_STATUS_HELD, time.Now().Add(r.HoldTimeout.AsDuration())
	}
	l.spends[r.Id] = s
	return s.proto(r.Id), nil
}

func (l *ledger) GetSpend(_ context.Context, r *paymentv1.GetSpendRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.find(r.Id); s != nil {
		return s.proto(r.Id), nil
	}
	return nil, errNoSpend
}

func (l *ledger) CaptureSpend(_ context.Context, r *paymentv1.CaptureSpendRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, amount := l.find(r.Id), r.Amount
	switch {
	case s == nil:
		return nil, errNoSpend
	case s.status == paymentv1.SpendStatus_SPEND_STATUS_CAPTURED:
		if amount != 0 && amount != s.captured {
			return nil, errConflict
		}
		return s.proto(r.Id), nil
	case s.status != paymentv1.SpendStatus_SPEND_STATUS_HELD, !time.Now().Before(s.expires):
		return nil, errClosed
	case amount > s.amount || amount < 0:
		return nil, status.Error(codes.InvalidArgument, "amount")
	case amount == 0: // as till does
		amount = s.amount
	}
	s.status, s.captured = paymentv1.SpendStatus_SPEND_STATUS_CAPTURED, amount
	l.available += s.amount - amount
	return s.proto(r.Id), nil
}

func (l *ledger) ReleaseSpend(_ context.Context, r *paymentv1.ReleaseSpendRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.find(r.Id)
	switch {
	case s == nil:
		return nil, errNoSpend
	case s.status == paymentv1.SpendStatus_SPEND_STATUS_CAPTURED:
		return nil, errClosed
	case s.status == paymentv1.SpendStatus_SPEND_STATUS_HELD:
		s.status = paymentv1.SpendStatus_SPEND_STATUS_RELEASED
		l.available += s.amount
	}
	return s.proto(r.Id), nil
}

// memory is a Store.
type memory struct {
	mu   sync.Mutex
	byID map[string]usage.Charge
}

func newMemory() *memory { return &memory{byID: map[string]usage.Charge{}} }

func (m *memory) Add(_ context.Context, c usage.Charge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byID[c.ID]; ok || m.shared(c) {
		return usage.ErrExists
	}
	m.byID[c.ID] = c
	return nil
}

func (m *memory) Get(_ context.Context, id string) (usage.Charge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.byID[id]
	if !ok {
		return c, usage.ErrNotFound
	}
	return c, nil
}

func (m *memory) Save(_ context.Context, c usage.Charge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.byID[c.ID]; !ok || old.Version != c.Version {
		return usage.ErrStale
	}
	if m.shared(c) {
		return usage.ErrExists
	}
	c.Version++
	m.byID[c.ID] = c
	return nil
}

// shared reports whether another charge has the Ref of c.
func (m *memory) shared(c usage.Charge) bool {
	for _, old := range m.byID {
		if old.ID != c.ID && c.Ref != "" && old.Ref == c.Ref && old.State != usage.Refused && c.State != usage.Refused {
			return true
		}
	}
	return false
}

func (m *memory) Claim(_ context.Context, now, until time.Time, limit int) ([]usage.Charge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []usage.Charge
	for _, c := range m.byID {
		if !c.DueAt.IsZero() && !c.DueAt.After(now) {
			due = append(due, c)
		}
	}
	slices.SortFunc(due, func(a, b usage.Charge) int { return a.DueAt.Compare(b.DueAt) })
	due = due[:min(len(due), limit)]
	for i := range due {
		due[i].DueAt = until
		due[i].Version++
		m.byID[due[i].ID] = due[i]
	}
	return due, nil
}

// plan makes calls fail: fail says what becomes of the nth call of a
// process, before and after its effect.
type plan struct {
	mu   sync.Mutex
	n    int
	fail func(n int, name string) (before, after error)
}

func through[T any](p *plan, name string, f func() (T, error)) (T, error) {
	var before, after, zero = error(nil), error(nil), *new(T)
	if p != nil && p.fail != nil {
		p.mu.Lock()
		p.n++
		before, after = p.fail(p.n, name)
		p.mu.Unlock()
	}
	if before != nil {
		return zero, before
	}
	v, err := f()
	if after != nil {
		return zero, after
	}
	return v, err
}

func only(f func() error) func() (struct{}, error) {
	return func() (struct{}, error) { return struct{}{}, f() }
}

// process is an app's process: its calls to the ledger, the store and the
// meter go through plan.
type process struct {
	*plan
	l *ledger
	m usage.Store
	r usage.Meter
}

func (p process) SpendCredit(ctx context.Context, r *paymentv1.SpendCreditRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	return through(p.plan, "spend", func() (*paymentv1.Spend, error) { return p.l.SpendCredit(ctx, r) })
}

func (p process) GetSpend(ctx context.Context, r *paymentv1.GetSpendRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	return through(p.plan, "look", func() (*paymentv1.Spend, error) { return p.l.GetSpend(ctx, r) })
}

func (p process) CaptureSpend(ctx context.Context, r *paymentv1.CaptureSpendRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	return through(p.plan, "capture", func() (*paymentv1.Spend, error) { return p.l.CaptureSpend(ctx, r) })
}

func (p process) ReleaseSpend(ctx context.Context, r *paymentv1.ReleaseSpendRequest, _ ...grpc.CallOption) (*paymentv1.Spend, error) {
	return through(p.plan, "release", func() (*paymentv1.Spend, error) { return p.l.ReleaseSpend(ctx, r) })
}

func (p process) Read(ctx context.Context, c usage.Charge) (usage.Reading, error) {
	return through(p.plan, "read", func() (usage.Reading, error) { return p.r.Read(ctx, c) })
}

func (p process) Add(ctx context.Context, c usage.Charge) error {
	_, err := through(p.plan, "add", only(func() error { return p.m.Add(ctx, c) }))
	return err
}

func (p process) Get(ctx context.Context, id string) (usage.Charge, error) {
	return through(p.plan, "get", func() (usage.Charge, error) { return p.m.Get(ctx, id) })
}

func (p process) Save(ctx context.Context, c usage.Charge) error {
	_, err := through(p.plan, "save", only(func() error { return p.m.Save(ctx, c) }))
	return err
}

func (p process) Claim(ctx context.Context, now, until time.Time, limit int) ([]usage.Charge, error) {
	return through(p.plan, "claim", func() ([]usage.Charge, error) { return p.m.Claim(ctx, now, until, limit) })
}

func (p process) charges(t *testing.T, cfg usage.Config) *usage.Charges {
	t.Helper()
	cfg.Logger = slog.New(slog.DiscardHandler)
	cs, err := usage.New(p, p, p, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// run runs cs until stop is called.
func run(cs *usage.Charges) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { cs.Run(ctx) })
	return func() { cancel(); wg.Wait() }
}

func costs(n int64) usage.Meter {
	return usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
		return usage.Reading{Status: usage.Final, Cost: n}, nil
	})
}

func says(s usage.Status) usage.Meter {
	return usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) { return usage.Reading{Status: s}, nil })
}

var request = usage.Request{ID: "u1:r1", Customer: "u1", Currency: "MCU", Max: 100, Ref: "trace", Note: "Request r1"}

func ended(t *testing.T, s usage.Store, id string, state usage.State, paid int64) usage.Charge {
	t.Helper()
	c, err := s.Get(t.Context(), id)
	if err != nil || c.State != state || c.Paid != paid || !c.DueAt.IsZero() {
		t.Errorf("the charge is %+v, %v; want %s with %d paid", c, err, state, paid)
	}
	return c
}

func (l *ledger) left(t *testing.T, want int64) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for id := range l.spends {
		if s := l.find(id); s.status == paymentv1.SpendStatus_SPEND_STATUS_HELD {
			t.Errorf("%s still holds %d", id, s.amount)
		}
	}
	if l.available != want {
		t.Errorf("%d left, want %d", l.available, want)
	}
}

func TestSettling(t *testing.T) {
	var n int
	later := func(first usage.Status, times int, then usage.Reading) usage.Meter {
		return usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
			if n++; n <= times {
				return usage.Reading{Status: first}, nil
			}
			return then, nil
		})
	}
	for name, test := range map[string]struct {
		meter  usage.Meter
		credit int64
		after  time.Duration
		state  usage.State
		paid   int64
	}{
		"part of the hold":          {costs(30), 1000, time.Second, usage.Charged, 30},
		"all of the hold":           {costs(100), 100, time.Second, usage.Charged, 100},
		"nothing":                   {costs(0), 100, time.Second, usage.Free, 0},
		"more than the hold":        {costs(130), 1000, time.Second, usage.Charged, 130},
		"more than there is":        {costs(130), 110, time.Second, usage.Short, 100},
		"a cost that comes later":   {later(usage.Pending, 5, usage.Reading{Status: usage.Final, Cost: 30}), 100, time.Hour, usage.Charged, 30},
		"a record that comes later": {later(usage.Absent, 3, usage.Reading{Status: usage.Final, Cost: 30}), 100, time.Minute, usage.Charged, 30},
		"no record":                 {says(usage.Absent), 100, 4 * time.Minute, usage.Unmetered, 0},
		"a cost that never comes":   {says(usage.Pending), 100, 25 * time.Hour, usage.Unpriced, 0},
		"a cost nobody knows":       {says(usage.Unknown), 100, 6 * time.Minute, usage.Unpriced, 0},
		"a cost found after all":    {later(usage.Unknown, 9, usage.Reading{Status: usage.Final, Cost: 30}), 100, 4 * time.Minute, usage.Charged, 30},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n = 0
				l, m := newLedger(test.credit), newMemory()
				var told []usage.Charge
				cs := process{nil, l, m, test.meter}.charges(t, usage.Config{Settled: func(_ context.Context, c usage.Charge) error {
					told = append(told, c)
					return nil
				}})
				defer run(cs)()
				c, err := cs.Hold(t.Context(), request)
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute) // the call
				if c, err := cs.Get(t.Context(), c.ID); err != nil || c.State != usage.Open {
					t.Fatalf("during the call: %+v, %v", c, err)
				}
				cs.Done(t.Context(), c)
				time.Sleep(test.after)
				ended(t, m, c.ID, test.state, test.paid)
				l.left(t, test.credit-test.paid)
				if len(told) != 1 || told[0].State != test.state || told[0].Paid != test.paid {
					t.Errorf("told %+v", told)
				}
			})
		})
	}
}

func TestHoldRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(50), newMemory()
		cs := process{nil, l, m, costs(30)}.charges(t, usage.Config{Settled: func(_ context.Context, c usage.Charge) error {
			if c.State == usage.Refused {
				t.Error("a refused charge settled")
			}
			return nil
		}})
		defer run(cs)()
		for _, bad := range []usage.Request{{}, {ID: strings.Repeat("a", 124), Customer: "u", Currency: "USD", Max: 1}, {ID: "a", Customer: "u", Currency: "USD"}, {ID: "a b", Customer: "u", Currency: "USD", Max: 1}} {
			if _, err := cs.Hold(t.Context(), bad); !errors.Is(err, usage.ErrInvalid) {
				t.Errorf("hold of %+v: %v", bad, err)
			}
		}
		if _, err := cs.Hold(t.Context(), request); !errors.Is(err, usage.ErrNoCredit) {
			t.Fatalf("hold: %v", err)
		}
		time.Sleep(time.Hour)
		ended(t, m, request.ID, usage.Refused, 0)

		// Once there is credit, the same request may be made again, once.
		l.mu.Lock()
		l.available = 100
		l.mu.Unlock()
		var won []usage.Charge
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				c, err := cs.Hold(t.Context(), request)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					won = append(won, c)
				} else if !errors.Is(err, usage.ErrExists) {
					t.Errorf("hold: %v", err)
				}
			})
		}
		wg.Wait()
		if len(won) != 1 {
			t.Fatalf("%d of the same request were let through", len(won))
		}
		cs.Done(t.Context(), won[0])
		time.Sleep(time.Second)
		ended(t, m, request.ID, usage.Charged, 30)
		l.left(t, 70)

		// An app that lost its store must not serve what was paid before.
		cs = process{nil, l, newMemory(), costs(30)}.charges(t, usage.Config{})
		if _, err := cs.Hold(t.Context(), request); !errors.Is(err, usage.ErrExists) {
			t.Errorf("hold of a spend that is over: %v", err)
		}
		if _, err := cs.Get(t.Context(), "nope"); !errors.Is(err, usage.ErrNotFound) {
			t.Errorf("get: %v", err)
		}
	})
}

// A hold whose answer was lost is given back, and without a call.
func TestHoldAnswerLost(t *testing.T) {
	for _, reached := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			l, m := newLedger(100), newMemory()
			p := process{&plan{fail: func(_ int, name string) (error, error) {
				if name != "spend" {
					return nil, nil
				}
				if reached {
					return nil, errDown
				}
				return errDown, nil
			}}, l, m, says(usage.Unknown)}
			cs := p.charges(t, usage.Config{})
			defer run(cs)()
			if _, err := cs.Hold(t.Context(), request); status.Code(err) != codes.Unavailable {
				t.Fatalf("hold: %v", err)
			}
			time.Sleep(4 * time.Minute)
			ended(t, m, request.ID, usage.Free, 0)
			l.left(t, 100)
		})
	}
}

// Whatever fails, and however often, it is tried again until it works.
func TestOutages(t *testing.T) {
	for _, down := range []string{"capture", "read", "save", "claim", "spend rest"} {
		synctest.Test(t, func(t *testing.T) {
			l, m := newLedger(1000), newMemory()
			var out bool
			p := process{&plan{fail: func(_ int, name string) (error, error) {
				if out && strings.HasPrefix(down, name) {
					return errDown, nil
				}
				return nil, nil
			}}, l, m, costs(130)}
			cs := p.charges(t, usage.Config{})
			defer run(cs)()
			c, err := cs.Hold(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			synctest.Wait() // for a claim under way, which would still work
			p.mu.Lock()
			out = true
			p.mu.Unlock()
			cs.Done(t.Context(), c)
			// Longer than the hold lasts, for one of them.
			wait := time.Hour
			if down == "read" {
				wait = 48 * time.Hour
			}
			time.Sleep(wait)
			if c, err := m.Get(t.Context(), c.ID); err != nil || c.DueAt.IsZero() || down != "save" && down != "claim" && c.Error == "" {
				t.Errorf("%s: during the outage: %+v, %v", down, c, err)
			}
			p.mu.Lock()
			out = false
			p.mu.Unlock()
			time.Sleep(2 * time.Minute)
			if c := ended(t, m, c.ID, usage.Charged, 130); c.Error != "" {
				t.Errorf("%s: the error stayed: %s", down, c.Error)
			}
			l.left(t, 870)
		})
	}
}

// A cost is given up on only once it was unknown for UnknownGrace on end.
func TestUnknownForAWhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m, start := newLedger(100), newMemory(), time.Now()
		cs := process{nil, l, m, usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
			if at := time.Since(start); at > 4*time.Minute && at < 5*time.Minute {
				return usage.Reading{Status: usage.Pending}, nil
			}
			return usage.Reading{Status: usage.Unknown}, nil
		})}.charges(t, usage.Config{})
		defer run(cs)()
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		cs.Done(t.Context(), c)
		time.Sleep(9*time.Minute + 30*time.Second)
		if c, err := m.Get(t.Context(), c.ID); err != nil || c.State != usage.Open || c.UnknownAt.IsZero() {
			t.Errorf("%+v, %v", c, err)
		}
		if sp, err := l.GetSpend(t.Context(), &paymentv1.GetSpendRequest{Id: c.ID}); err != nil || sp.Status != paymentv1.SpendStatus_SPEND_STATUS_HELD {
			t.Errorf("the hold: %v, %v", sp, err)
		}
		time.Sleep(2 * time.Minute)
		ended(t, m, c.ID, usage.Unpriced, 0)
		l.left(t, 100)
	})
}

// A call that the meter knows by another Ref than was asked for is charged
// by that.
func TestRefOfTheMeter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(100), newMemory()
		cs := process{nil, l, m, usage.MeterFunc(func(_ context.Context, c usage.Charge) (usage.Reading, error) {
			if c.Ref != "the meter's" {
				return usage.Reading{Status: usage.Absent}, nil
			}
			return usage.Reading{Status: usage.Final, Cost: 30}, nil
		})}.charges(t, usage.Config{})
		defer run(cs)()
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		c.Ref = "the meter's"
		cs.Done(t.Context(), c)
		time.Sleep(time.Second)
		ended(t, m, c.ID, usage.Charged, 30)
		l.left(t, 70)
	})
}

// An answer that makes no sense is asked for again, since the meter may be
// put right, but not for ever.
func TestBadMeter(t *testing.T) {
	for _, r := range []usage.Reading{{Status: usage.Final, Cost: -1}, {Status: 9}} {
		synctest.Test(t, func(t *testing.T) {
			l, m, told := newLedger(100), newMemory(), 0
			cs := process{nil, l, m, usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) { return r, nil })}.charges(t,
				usage.Config{Settled: func(context.Context, usage.Charge) error { told++; return nil }})
			defer run(cs)()
			c, err := cs.Hold(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			cs.Done(t.Context(), c)
			time.Sleep(time.Minute)
			if c, err := m.Get(t.Context(), c.ID); err != nil || c.State != usage.Open || c.Error == "" {
				t.Errorf("%+v, %v", c, err)
			}
			time.Sleep(25 * time.Hour)
			ended(t, m, c.ID, usage.Unpriced, 0)
			l.left(t, 100)
			if told != 1 {
				t.Errorf("told %d times", told)
			}
		})
	}
}

// A hold under the ID of a spend that the store does not know, such as one
// of the app's own, leaves that spend alone, also when till's answer to the
// hold is lost.
func TestForeignSpend(t *testing.T) {
	for _, lost := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			l, m := newLedger(1000), newMemory()
			p := process{&plan{fail: func(_ int, name string) (error, error) {
				if lost && name == "spend" {
					return nil, errDown
				}
				return nil, nil
			}}, l, m, costs(30)}
			cs := p.charges(t, usage.Config{})
			defer run(cs)()
			theirs := &paymentv1.SpendCreditRequest{Id: request.ID, CustomerId: "u1", Currency: "MCU", Amount: 300, Hold: true, HoldTimeout: durationpb.New(time.Hour)}
			if _, err := l.SpendCredit(t.Context(), theirs); err != nil {
				t.Fatal(err)
			}
			want, state := usage.ErrExists, usage.Refused
			if lost {
				want, state = errDown, usage.Free
			}
			if _, err := cs.Hold(t.Context(), request); !errors.Is(err, want) {
				t.Errorf("hold: %v", err)
			}
			time.Sleep(30 * time.Minute)
			ended(t, m, request.ID, state, 0)
			if sp, err := l.CaptureSpend(t.Context(), &paymentv1.CaptureSpendRequest{Id: request.ID, Amount: 300}); err != nil || sp.CapturedAmount != 300 {
				t.Errorf("their capture: %v, %v", sp, err)
			}
		})
	}
}

// A hold that ended is still taken from what is available until till sweeps
// it. A cost that comes just then is taken all the same.
func TestCostAfterTheHold(t *testing.T) {
	for _, late := range []time.Duration{time.Second, 59 * time.Second, 2 * time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			l, m := newLedger(100), newMemory()
			from := time.Now().Add(24*time.Hour + 10*time.Minute + late)
			cs := process{nil, l, m, usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
				if time.Now().Before(from) {
					return usage.Reading{}, errDown
				}
				return usage.Reading{Status: usage.Final, Cost: 60}, nil
			})}.charges(t, usage.Config{})
			c, err := cs.Hold(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Until(from))
			defer run(cs)()
			time.Sleep(20 * time.Second)
			ended(t, m, c.ID, usage.Charged, 60)
			l.left(t, 40)
		})
	}
}

// What a hold does not cover is taken whatever other spends are called.
func TestRestOfItsOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(1000), newMemory()
		cs := process{nil, l, m, costs(130)}.charges(t, usage.Config{})
		r := request
		r.ID, r.Ref = request.ID+":rest", "another trace"
		if _, err := cs.Hold(t.Context(), r); !errors.Is(err, usage.ErrInvalid) {
			t.Errorf("hold of %s: %v", r.ID, err)
		}

		// The charges of an earlier version, and spends of the app's, may
		// have such an ID: here one held in till for a charge in the store.
		if _, err := l.SpendCredit(t.Context(), &paymentv1.SpendCreditRequest{Id: r.ID, Amount: 30, Hold: true, HoldTimeout: durationpb.New(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		old := usage.Charge{ID: r.ID, Customer: r.Customer, Currency: r.Currency, Ref: r.Ref, State: usage.Open, Max: 30,
			CreatedAt: time.Now(), EndsAt: time.Now(), DueAt: time.Now().Add(time.Minute)}
		if err := m.Add(t.Context(), old); err != nil {
			t.Fatal(err)
		}
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		cs.Done(t.Context(), c)
		defer run(cs)()
		time.Sleep(2 * time.Minute)
		ended(t, m, c.ID, usage.Charged, 130)
		ended(t, m, old.ID, usage.Charged, 130)
		l.left(t, 1000-260)
	})
}

// A charge that an earlier version stopped at, after it took the rest and
// before it said so, is not charged for it again.
func TestRestTakenBefore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(1000), newMemory()
		for _, r := range []*paymentv1.SpendCreditRequest{
			{Id: request.ID, Amount: 100, Hold: true, HoldTimeout: durationpb.New(time.Hour)}, {Id: request.ID + ":rest", Amount: 30}} {
			if _, err := l.SpendCredit(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.Add(t.Context(), usage.Charge{ID: request.ID, State: usage.Priced, Max: 100, Cost: 130, DueAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		defer run(process{nil, l, m, costs(0)}.charges(t, usage.Config{}))()
		time.Sleep(time.Minute)
		ended(t, m, request.ID, usage.Charged, 130)
		l.left(t, 870)
	})
}

// Two charges by one reference would both be charged for the same usage.
func TestSharedRef(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(1000), newMemory()
		cs := process{nil, l, m, costs(40)}.charges(t, usage.Config{})
		if _, err := cs.Hold(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		r := request
		r.ID = "u1:r2"
		if _, err := cs.Hold(t.Context(), r); !errors.Is(err, usage.ErrExists) {
			t.Errorf("hold: %v", err)
		}

		// Nor may the ID of a refused charge be tried again with it.
		r.Ref, r.Max = "trace 2", 5000
		if _, err := cs.Hold(t.Context(), r); !errors.Is(err, usage.ErrNoCredit) {
			t.Fatalf("hold: %v", err)
		}
		r.Ref, r.Max = request.Ref, request.Max
		if _, err := cs.Hold(t.Context(), r); !errors.Is(err, usage.ErrExists) {
			t.Errorf("hold after a refusal: %v", err)
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.spends[r.ID] != nil {
			t.Error("it was held")
		}
	})
}

// A store that hangs is asked again.
func TestStoreHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(100), newMemory()
		s := &hanging{Store: m, hangs: true}
		p := process{nil, l, m, costs(30)}
		cs, err := usage.New(p, p, s, usage.Config{Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		defer run(cs)()
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		cs.Done(t.Context(), c)
		time.Sleep(time.Minute)
		s.mu.Lock()
		s.hangs = false
		s.mu.Unlock()
		time.Sleep(time.Minute)
		ended(t, m, c.ID, usage.Charged, 30)
	})
}

// hanging is a Store whose claims hang while hangs is set.
type hanging struct {
	usage.Store
	mu    sync.Mutex
	hangs bool
}

func (h *hanging) Claim(ctx context.Context, now, until time.Time, limit int) ([]usage.Charge, error) {
	h.mu.Lock()
	hangs := h.hangs
	h.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return h.Store.Claim(ctx, now, until, limit)
}

// What a store is given to keep of an error is short, and text.
func TestErrorText(t *testing.T) {
	for name, text := range map[string]string{"bytes": "a\x00b\xffc", "long": strings.Repeat("é", 1<<20)} {
		synctest.Test(t, func(t *testing.T) {
			m := newMemory()
			cs := process{nil, newLedger(100), m, usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
				return usage.Reading{}, errors.New(text)
			})}.charges(t, usage.Config{})
			defer run(cs)()
			c, err := cs.Hold(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			cs.Done(t.Context(), c)
			time.Sleep(time.Second)
			c, err = m.Get(t.Context(), c.ID)
			if err != nil || !strings.HasPrefix(c.Error, "meter: ") || len(c.Error) > 1024 || !utf8.ValidString(c.Error) || strings.Contains(c.Error, "\x00") {
				t.Errorf("%s: %.40q, %d bytes, %v", name, c.Error, len(c.Error), err)
			}
		})
	}
}

// The process stops at every step there is, before and after its effect.
// The next one, or another that runs beside it, brings the charge to the
// same end.
func TestCrashAtEveryStep(t *testing.T) {
	for _, test := range []struct {
		cost, paid int64
		state      usage.State
	}{{30, 30, usage.Charged}, {0, 0, usage.Free}, {130, 130, usage.Charged}} {
		for step, crashed := 1, true; crashed; step++ {
			for _, after := range []bool{false, true} {
				name := fmt.Sprintf("cost %d, step %d, after %t", test.cost, step, after)
				synctest.Test(t, func(t *testing.T) {
					l, m := newLedger(1000), newMemory()
					called, told, gone := false, 0, false
					meter := usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
						if !called {
							return usage.Reading{Status: usage.Absent}, nil
						}
						return usage.Reading{Status: usage.Final, Cost: test.cost}, nil
					})
					cfg := usage.Config{Settled: func(context.Context, usage.Charge) error { told++; return nil }}
					first := process{&plan{fail: func(n int, _ string) (error, error) {
						switch {
						case n > step || n == step && !after:
							gone = true
							return errCrashed, nil
						case n == step:
							gone = true
							return nil, errCrashed
						}
						return nil, nil
					}}, l, m, meter}
					cs := first.charges(t, cfg)
					stop := run(cs)
					c, err := cs.Hold(t.Context(), request)
					first.mu.Lock()
					if err == nil && !gone {
						called = true
					}
					first.mu.Unlock()
					if err == nil {
						cs.Done(t.Context(), c)
					}
					time.Sleep(5 * time.Second)
					stop()
					first.mu.Lock()
					crashed = gone
					first.mu.Unlock()

					stop = run(process{nil, l, m, meter}.charges(t, cfg))
					time.Sleep(15 * time.Minute)
					stop()
					switch got, err := m.Get(t.Context(), request.ID); {
					case errors.Is(err, usage.ErrNotFound) && !called:
						l.left(t, 1000)
					case !called:
						if !got.DueAt.IsZero() || got.Paid != 0 {
							t.Errorf("no call: %+v", got)
						}
						l.left(t, 1000)
					default:
						ended(t, m, request.ID, test.state, test.paid)
						l.left(t, 1000-test.paid)
						if told == 0 {
							t.Error("nobody was told")
						}
					}
				})
				if t.Failed() {
					t.Fatal(name)
				}
			}
		}
	}
}

// Processes that share a store settle each charge once.
func TestProcessesShareAStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(100_000), newMemory()
		var mu sync.Mutex
		told := map[string]int{}
		cfg := usage.Config{Settled: func(_ context.Context, c usage.Charge) error {
			mu.Lock()
			defer mu.Unlock()
			told[c.ID]++
			return nil
		}}
		var all []*usage.Charges
		for range 3 {
			cs := process{nil, l, m, costs(7)}.charges(t, cfg)
			defer run(cs)()
			all = append(all, cs)
		}
		var wg sync.WaitGroup
		for i := range 200 {
			wg.Go(func() {
				r := request
				r.ID, r.Ref = fmt.Sprint("r", i), fmt.Sprint("trace", i)
				cs := all[i%3]
				c, err := cs.Hold(t.Context(), r)
				if err != nil {
					t.Error(err)
					return
				}
				cs.Done(t.Context(), c)
			})
		}
		wg.Wait()
		time.Sleep(time.Minute)
		l.left(t, 100_000-200*7)
		mu.Lock()
		defer mu.Unlock()
		for i := range 200 {
			if n := told[fmt.Sprint("r", i)]; n != 1 {
				t.Errorf("r%d was told %d times", i, n)
			}
		}
	})
}

// A process that sleeps through its lease does not undo what another did.
func TestLeaseLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(100), newMemory()
		slow := usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
			time.Sleep(2 * time.Minute)
			return usage.Reading{Status: usage.Final, Cost: 99}, nil
		})
		cs := process{nil, l, m, slow}.charges(t, usage.Config{})
		stop := run(cs)
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		cs.Done(t.Context(), c)
		time.Sleep(time.Second)
		defer run(process{nil, l, m, costs(30)}.charges(t, usage.Config{}))()
		time.Sleep(5 * time.Minute)
		stop()
		ended(t, m, c.ID, usage.Charged, 30)
		l.left(t, 70)
	})
}

// What Settled does is repeated until it works.
func TestSettledAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m, n := newLedger(100), newMemory(), 0
		cs := process{nil, l, m, costs(30)}.charges(t, usage.Config{Settled: func(context.Context, usage.Charge) error {
			if n++; n < 4 {
				return errDown
			}
			return nil
		}})
		defer run(cs)()
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		cs.Done(t.Context(), c)
		time.Sleep(time.Minute)
		if ended(t, m, c.ID, usage.Charged, 30); n != 4 {
			t.Errorf("told %d times", n)
		}
		l.left(t, 70)
	})
}

func TestNew(t *testing.T) {
	p := process{nil, newLedger(0), newMemory(), costs(0)}
	if _, err := usage.New(nil, p, p, usage.Config{}); err == nil {
		t.Error("no credits")
	}
	for _, bad := range []usage.Config{{Grace: -1}, {UnknownGrace: -1}, {CallTimeout: 40 * 24 * time.Hour}, {GiveUp: 30 * 24 * time.Hour}} {
		if _, err := usage.New(p, p, p, bad); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
	if _, err := usage.New(p, p, p, usage.Config{}); err != nil {
		t.Error(err)
	}
}

// The cost that was read first is the one that is taken, also when the
// meter says something else the next time.
func TestPriceStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m, reads, lost := newLedger(100), newMemory(), int64(0), false
		p := process{&plan{fail: func(_ int, name string) (error, error) {
			if name == "capture" && !lost {
				lost = true
				return nil, errDown
			}
			return nil, nil
		}}, l, m, usage.MeterFunc(func(context.Context, usage.Charge) (usage.Reading, error) {
			reads++
			return usage.Reading{Status: usage.Final, Cost: 29 + reads}, nil
		})}
		// The first process loses its answer and stops there.
		cs, err := usage.New(p, p, frozen{p, &lost}, usage.Config{Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		stop := run(cs)
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		cs.Done(t.Context(), c)
		time.Sleep(time.Second)
		stop()
		defer run(p.charges(t, usage.Config{}))()
		time.Sleep(time.Minute)
		ended(t, m, c.ID, usage.Charged, 30)
		l.left(t, 70)
	})
}

// frozen saves nothing once stopped is set.
type frozen struct {
	usage.Store
	stopped *bool
}

func (f frozen) Save(ctx context.Context, c usage.Charge) error {
	if *f.stopped {
		return errCrashed
	}
	return f.Store.Save(ctx, c)
}

// TestDeletedCustomer has the customer deleted during a call: till gave the
// hold back and takes nothing more, so the charge ends unpaid, once.
func TestDeletedCustomer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLedger(1000), newMemory()
		cs := process{nil, l, m, costs(40)}.charges(t, usage.Config{})
		defer run(cs)()
		c, err := cs.Hold(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		l.remove()
		cs.Done(t.Context(), c)
		time.Sleep(time.Hour)
		ended(t, m, request.ID, usage.Short, 0)
		l.left(t, 1000)

		r := request
		r.ID, r.Ref = "u1:r2", "trace 2"
		if _, err := cs.Hold(t.Context(), r); !errors.Is(err, usage.ErrCustomerDeleted) || errors.Is(err, usage.ErrNoCredit) {
			t.Fatalf("hold: %v", err)
		}
		ended(t, m, r.ID, usage.Refused, 0)
	})
}
