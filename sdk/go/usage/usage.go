// Package usage charges customers' prepaid credit in till for what is only
// priced once it was used, such as a call to a model: it holds the most a
// call may cost, asks a [Meter] what it did cost, and takes that much.
//
// Every charge is in a [Store] of the app's before till hears of it, and
// every step may be repeated without a second effect. So a charge is taken
// once and none is lost, whatever stops in between: till, the meter, the
// database or the app itself.
//
// The package knows no meter. That of weir, a model gateway, is
// github.com/luminyra/weir/sdk/go/meter.
package usage

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/resil"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

var (
	// ErrNoCredit is a hold that the customer has too little credit for.
	ErrNoCredit = errors.New("usage: not enough credit")
	// ErrCustomerDeleted is a hold for a customer whose account was deleted,
	// of whom till takes nothing any more.
	ErrCustomerDeleted = errors.New("usage: the customer was deleted")
	// ErrExists is a hold under the ID of another charge or spend, or with
	// the Ref of another charge.
	ErrExists = errors.New("usage: the charge exists")
	// ErrInvalid is a hold that cannot be, by its ID or another field.
	ErrInvalid = errors.New("usage: invalid request")
	// ErrNotFound is a charge that the store does not have.
	ErrNotFound = errors.New("usage: no such charge")
	// ErrStale is a save of a charge that changed since it was read.
	ErrStale = errors.New("usage: the charge has changed")
)

// State is where a charge stands.
type State string

const (
	// Open is a charge whose cost is not known yet.
	Open State = "open"
	// Priced is a charge whose cost is known and not taken yet.
	Priced State = "priced"

	// Charged is a charge whose cost was taken in full.
	Charged State = "charged"
	// Free is a charge of no cost, whose hold was given back.
	Free State = "free"
	// Short is a charge that cost more than its hold, or outlived it, while
	// the customer had too little credit left for the rest. The rest is
	// taken whole or not at all: of what the customer had left nothing was
	// taken, and nothing will be. Paid is less than Cost.
	Short State = "short"
	// Unmetered is a charge that the meter knows no usage of, as when the
	// app stopped before it made the call. Its hold was given back.
	Unmetered State = "unmetered"
	// Unpriced is a charge whose cost the meter does not know, and will not
	// or did not in time, or said what makes no sense, such as a negative
	// cost. Its hold was given back; what to do about it is the app's to
	// decide.
	Unpriced State = "unpriced"
	// Refused is a charge that the customer had too little credit for. Its
	// ID may be used again.
	Refused State = "refused"
)

// Charge is what a store keeps of one charge.
type Charge struct {
	// ID names the charge, and its spend in till.
	ID string
	// Customer pays, in Currency.
	Customer, Currency string
	// Ref is what the meter finds the usage by, such as a trace ID.
	Ref string
	// Note describes the charge on the customer's statement.
	Note string
	// State is where the charge stands.
	State State
	// Max was held, Cost is what the meter said and Paid is what was taken.
	Max, Cost, Paid int64
	CreatedAt       time.Time
	// EndsAt is when the call is over: at the latest, until Done.
	EndsAt time.Time
	// AbsentAt is when the meter first knew no usage, and UnknownAt when it
	// first could not tell the cost. A reading of another kind clears them.
	AbsentAt, UnknownAt time.Time
	// DueAt is when to go on with the charge. It is zero once nothing is
	// left to do.
	DueAt time.Time
	// Attempts counts the tries of the present step, and Error says why the
	// last one failed.
	Attempts int
	Error    string
	// Version counts the changes of the charge.
	Version int64
}

// Store keeps the charges in the app's own database. [Postgres] is one.
type Store interface {
	// Add adds a charge, or fails with ErrExists when its ID is taken. It
	// should fail so too when another charge that was not Refused has its
	// Ref, unless that is empty.
	Add(ctx context.Context, c Charge) error
	// Get returns a charge, or ErrNotFound.
	Get(ctx context.Context, id string) (Charge, error)
	// Save replaces the charge that has the ID and the version of c by c
	// with the next version. It fails with ErrStale when there is none, and
	// with ErrExists when Add would for the Ref: a refused charge tried
	// again may come with another's.
	Save(ctx context.Context, c Charge) error
	// Claim returns the charges whose DueAt is set and not after now, in any
	// order, but only the limit longest due. In the same step it moves their
	// DueAt to until and their version on, so that no other claim has them.
	Claim(ctx context.Context, now, until time.Time, limit int) ([]Charge, error)
}

// Status is what a meter knows of the usage of a charge.
type Status int

const (
	// Pending is usage whose cost is still to come: ask again.
	Pending Status = iota
	// Final is usage whose cost is known and will not change.
	Final
	// Absent is no usage that the meter knows of.
	Absent
	// Unknown is usage whose cost the meter does not know, and most likely
	// never will: ask again for a while.
	Unknown
)

// Reading is a meter's answer. Its zero value is Pending.
type Reading struct {
	Status Status
	// Cost is in the charge's currency, when Status is Final.
	Cost int64
}

// Meter says what the usage of a charge cost. An error means that it could
// not be asked, and it is asked again.
type Meter interface {
	Read(ctx context.Context, c Charge) (Reading, error)
}

// MeterFunc is a function that is a Meter.
type MeterFunc func(ctx context.Context, c Charge) (Reading, error)

// Read calls f.
func (f MeterFunc) Read(ctx context.Context, c Charge) (Reading, error) { return f(ctx, c) }

// Credits is what the package calls of till. The Credits of an SDK client
// implement it.
type Credits interface {
	SpendCredit(ctx context.Context, in *paymentv1.SpendCreditRequest, opts ...grpc.CallOption) (*paymentv1.Spend, error)
	GetSpend(ctx context.Context, in *paymentv1.GetSpendRequest, opts ...grpc.CallOption) (*paymentv1.Spend, error)
	CaptureSpend(ctx context.Context, in *paymentv1.CaptureSpendRequest, opts ...grpc.CallOption) (*paymentv1.Spend, error)
	ReleaseSpend(ctx context.Context, in *paymentv1.ReleaseSpendRequest, opts ...grpc.CallOption) (*paymentv1.Spend, error)
}

// Config configures Charges. Zero fields mean the defaults.
//
// The times are by the clocks of the app's machines, which have to agree to
// well within Grace: a machine whose clock is ahead by more gives holds back
// before the meter has its records, and those calls are not charged.
type Config struct {
	// CallTimeout is how long a call may take. A charge whose app stopped
	// during the call is settled this long after its hold. The default is
	// 10 minutes.
	CallTimeout time.Duration
	// Grace is how long the meter may know no usage of a call that is over
	// before the hold is given back: longer than it takes the meter to
	// write its records. The default is 2 minutes.
	Grace time.Duration
	// UnknownGrace is how long the meter may not know the cost before the
	// charge ends Unpriced: longer than a meter that was cut off from its
	// database takes to catch up. The default is DefaultUnknownGrace.
	UnknownGrace time.Duration
	// GiveUp is how long after the call its cost may be pending before the
	// charge ends Unpriced. The default is 24 hours; CallTimeout and GiveUp
	// are at most 30 days together, the longest hold in till.
	GiveUp time.Duration
	// Interval is the time between looks for work. The default is half a
	// second.
	Interval time.Duration
	// Settled, when set, is called with every charge that ended, but for
	// those that Hold refused: to tell the customer, for one. It is called
	// until it returns nil, so more than once when the app stops during the
	// call.
	Settled func(ctx context.Context, c Charge) error
	// Logger gets what failed and is tried again. The default is
	// slog.Default.
	Logger *slog.Logger
}

// DefaultUnknownGrace is the UnknownGrace of a Config that has none, for a
// Meter that has to know it.
const DefaultUnknownGrace = 5 * time.Minute

const (
	// batch is how many charges are settled at a time.
	batch = 16
	// stepTimeout bounds a claim, the work on one charge and its last save,
	// and lease is how long no other process takes the charge.
	stepTimeout = 10 * time.Second
	lease       = 3 * stepTimeout
	// rest ends the ID of the spend of what a hold did not cover, and of no
	// charge. maxID leaves room for it in till's 128 bytes.
	rest  = ":rest"
	maxID = 128 - len(rest)
	// maxError is how much of an error a store keeps, in bytes.
	maxError = 1000
	// maxHold is the longest hold in till.
	maxHold = 30 * 24 * time.Hour
)

// retry spaces the tries of a step.
var retry = resil.Retry{Delay: 500 * time.Millisecond, MaxDelay: 30 * time.Second, Multiplier: 2, Jitter: 0.2}

// Charges holds and settles charges. It is safe for concurrent use, and
// several processes may share a store.
type Charges struct {
	credits Credits
	meter   Meter
	store   Store
	cfg     Config
	wake    chan struct{}
}

// New returns Charges of the credit in till, by what meter says, kept in
// store. Run settles them.
func New(credits Credits, meter Meter, store Store, cfg Config) (*Charges, error) {
	if credits == nil || meter == nil || store == nil {
		return nil, errors.New("usage: credits, a meter and a store are required")
	}
	cfg.CallTimeout = cmp.Or(cfg.CallTimeout, 10*time.Minute)
	cfg.Grace = cmp.Or(cfg.Grace, 2*time.Minute)
	cfg.UnknownGrace = cmp.Or(cfg.UnknownGrace, DefaultUnknownGrace)
	cfg.GiveUp = cmp.Or(cfg.GiveUp, 24*time.Hour)
	cfg.Interval = cmp.Or(cfg.Interval, 500*time.Millisecond)
	cfg.Logger = cmp.Or(cfg.Logger, slog.Default())
	if min(cfg.CallTimeout, cfg.Grace, cfg.UnknownGrace, cfg.GiveUp, cfg.Interval) < 0 || cfg.CallTimeout > maxHold || cfg.GiveUp > maxHold-cfg.CallTimeout {
		return nil, errors.New("usage: a negative time, or CallTimeout and GiveUp over 30 days")
	}
	return &Charges{credits: credits, meter: meter, store: store, cfg: cfg, wake: make(chan struct{}, 1)}, nil
}

// Request asks for a hold.
type Request struct {
	// ID names the charge within the app, such as its customer's request:
	// at most 123 letters, digits and ._:@/+=-, not ending in :rest. It is
	// the ID of a spend in till, so none of the app's other spends may have
	// it.
	ID string
	// Customer pays at most Max, in Currency.
	Customer, Currency string
	Max                int64
	// Ref is what the meter finds the usage by, such as a trace ID. Every
	// charge needs one of its own: two with the same Ref would both be
	// charged for all of its usage.
	Ref string
	// Note describes the charge on the customer's statement.
	Note string
}

// Hold sets aside the most a call may cost. Make the call only when it
// returns nil, have it over by the charge's EndsAt, and then call Done.
//
// It fails with ErrNoCredit when the customer has too little, with
// ErrCustomerDeleted when their account was deleted, with ErrExists
// when the ID or the Ref was used before, and with ErrInvalid when no hold
// can be like r. After any other error, what till may have held is given
// back.
func (cs *Charges) Hold(ctx context.Context, r Request) (Charge, error) {
	if r.ID == "" || len(r.ID) > maxID || strings.HasSuffix(r.ID, rest) || r.Customer == "" || r.Currency == "" || r.Max <= 0 {
		return Charge{}, fmt.Errorf("%w: a hold needs an ID of at most %d bytes that does not end in %s, a customer, a currency and a positive Max",
			ErrInvalid, maxID, rest)
	}
	now := time.Now()
	c := Charge{ID: r.ID, Customer: r.Customer, Currency: r.Currency, Ref: r.Ref, Note: r.Note, State: Open, Max: r.Max,
		CreatedAt: now, EndsAt: now.Add(cs.cfg.CallTimeout), DueAt: now.Add(cs.cfg.CallTimeout)}
	if err := cs.add(ctx, &c); err != nil {
		return Charge{}, err
	}
	sp, err := cs.credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{Id: c.ID, CustomerId: c.Customer, Currency: c.Currency,
		Amount: c.Max, Hold: true, HoldTimeout: durationpb.New(cs.cfg.CallTimeout + cs.cfg.GiveUp), Description: c.Note})
	switch {
	case err == nil && sp.GetStatus() == paymentv1.SpendStatus_SPEND_STATUS_HELD:
		return c, nil
	case err == nil, reason(err) == conflict:
		// The ID is that of a spend that the store does not know. It is not
		// this charge's to give back.
		err = ErrExists
		c.State, c.DueAt = Refused, time.Time{}
	case status.Code(err) == codes.InvalidArgument:
		err = fmt.Errorf("%w: %w", ErrInvalid, err)
		c.State, c.DueAt = Refused, time.Time{}
	case reason(err) == "TILL_INSUFFICIENT_CREDIT":
		err = ErrNoCredit
		c.State, c.DueAt = Refused, time.Time{}
	case reason(err) == customerDeleted:
		err = fmt.Errorf("%w: %w", ErrCustomerDeleted, err)
		c.State, c.DueAt = Refused, time.Time{}
	default:
		// till may have the hold, or get it yet. There will be no call, so
		// the charge costs nothing.
		err = fmt.Errorf("usage: hold %s: %w", c.ID, err)
		c.State, c.EndsAt, c.DueAt = Priced, time.Now(), time.Now().Add(cs.cfg.Grace)
	}
	// Unsaved, the charge is settled when the call would have ended.
	cs.record(ctx, c)
	return Charge{}, err
}

// add adds c to the store, in place of a refused charge of its ID.
func (cs *Charges) add(ctx context.Context, c *Charge) error {
	err := cs.store.Add(ctx, *c)
	if !errors.Is(err, ErrExists) {
		return err
	}
	old, err := cs.store.Get(ctx, c.ID)
	if errors.Is(err, ErrNotFound) { // another charge has the Ref
		return ErrExists
	}
	if err != nil {
		return err
	}
	if old.State != Refused {
		return ErrExists
	}
	c.Version = old.Version
	if err = cs.save(ctx, c); errors.Is(err, ErrStale) {
		return ErrExists
	}
	return err
}

// Done says that the call of a charge is over, whatever came of it, also
// when it was never made. The charge is settled from then on, by Run. If the
// meter turns out to know the call by another Ref, set that in c first.
func (cs *Charges) Done(ctx context.Context, c Charge) {
	c.EndsAt = time.Now()
	c.DueAt = c.EndsAt
	// Unsaved, the charge is settled when the call would have ended.
	cs.record(ctx, c)
	select {
	case cs.wake <- struct{}{}:
	default:
	}
}

// Get returns a charge, or ErrNotFound.
func (cs *Charges) Get(ctx context.Context, id string) (Charge, error) { return cs.store.Get(ctx, id) }

// Run settles charges until ctx ends, those that another process left too.
// It finishes the step it is at.
func (cs *Charges) Run(ctx context.Context) {
	t := time.NewTicker(cs.cfg.Interval)
	defer t.Stop()
	for {
		n, err := cs.settleDue(ctx)
		if err != nil && ctx.Err() == nil {
			cs.cfg.Logger.WarnContext(ctx, "charges not read", slog.Any("error", err))
		}
		if n == batch && ctx.Err() == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-cs.wake:
		}
	}
}

// settleDue goes on with a batch of what is due and returns its size.
func (cs *Charges) settleDue(ctx context.Context) (int, error) {
	now := time.Now()
	claim, cancel := context.WithTimeout(ctx, stepTimeout)
	due, err := cs.store.Claim(claim, now, now.Add(lease), batch)
	cancel()
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	for _, c := range due {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stepTimeout)
			defer cancel()
			cs.settle(ctx, c)
		})
	}
	wg.Wait()
	return len(due), nil
}

// settle takes c as far as it goes, and has it tried again later when that
// is not to its end.
func (cs *Charges) settle(ctx context.Context, c Charge) {
	done, err := cs.advance(ctx, &c)
	if errors.Is(err, ErrStale) {
		return // another process has gone on with it
	}
	c.Error = ""
	if err != nil {
		cs.warn(ctx, c, err)
		c.Error = clean(err.Error())
	}
	if done {
		c.DueAt, c.Attempts = time.Time{}, 0
	} else {
		c.Attempts++
		c.DueAt = time.Now().Add(retry.Backoff(c.Attempts))
	}
	// Unsaved, the step is repeated once the lease is over.
	cs.record(ctx, c)
}

// advance reports whether nothing is left to do for c.
func (cs *Charges) advance(ctx context.Context, c *Charge) (bool, error) {
	if c.State == Open {
		if err := cs.price(ctx, c); err != nil || c.State == Open {
			return false, err
		}
		// Saved before anything is taken, the cost is the same in every try.
		if err := cs.save(ctx, c); err != nil {
			return false, err
		}
	}
	if c.State == Priced {
		if err := cs.take(ctx, c); err != nil {
			return false, err
		}
		if err := cs.save(ctx, c); err != nil {
			return false, err
		}
	}
	if cs.cfg.Settled != nil {
		if err := cs.cfg.Settled(ctx, *c); err != nil {
			return false, fmt.Errorf("settled: %w", err)
		}
	}
	return true, nil
}

// price asks the meter. The charge stays Open when it is to be asked again.
func (cs *Charges) price(ctx context.Context, c *Charge) error {
	r, err := cs.meter.Read(ctx, *c)
	if err != nil {
		return fmt.Errorf("meter: %w", err)
	}
	now := time.Now()
	if r.Status != Absent {
		c.AbsentAt = time.Time{}
	}
	if r.Status != Unknown {
		c.UnknownAt = time.Time{}
	}
	if r.Status < Pending || r.Status > Unknown || r.Cost < 0 {
		// The meter may be put right, so it is asked for as long as if the
		// cost were pending.
		err = fmt.Errorf("meter: status %d, cost %d", r.Status, r.Cost)
		r.Status = Pending
	}
	switch r.Status {
	case Final:
		c.State, c.Cost, c.Attempts = Priced, r.Cost, 0
	case Pending:
		if now.Sub(c.EndsAt) < cs.cfg.GiveUp {
			return err
		}
		return cs.release(ctx, c, Unpriced)
	case Absent:
		if c.AbsentAt.IsZero() {
			c.AbsentAt = now
		}
		if now.Sub(c.AbsentAt) < cs.cfg.Grace {
			return nil
		}
		return cs.release(ctx, c, Unmetered)
	case Unknown:
		if c.UnknownAt.IsZero() {
			c.UnknownAt = now
		}
		if now.Sub(c.UnknownAt) < cs.cfg.UnknownGrace {
			return nil
		}
		return cs.release(ctx, c, Unpriced)
	}
	return nil
}

// release gives the hold back and ends the charge in state.
func (cs *Charges) release(ctx context.Context, c *Charge, state State) error {
	if err := cs.giveBack(ctx, c); err != nil {
		return err
	}
	c.State, c.Attempts = state, 0
	return nil
}

// giveBack releases the hold of c, if there still is one. Unless till's
// answer to the hold arrived, a spend with the ID of c may be another's, so
// it looks before it does.
func (cs *Charges) giveBack(ctx context.Context, c *Charge) error {
	sp, err := cs.credits.GetSpend(ctx, &paymentv1.GetSpendRequest{Id: c.ID})
	if err == nil && sp.GetStatus() == paymentv1.SpendStatus_SPEND_STATUS_HELD && sp.GetCustomerId() == c.Customer &&
		strings.EqualFold(sp.GetCurrency(), c.Currency) && sp.GetAmount() == c.Max && sp.GetDescription() == c.Note {
		_, err = cs.credits.ReleaseSpend(ctx, &paymentv1.ReleaseSpendRequest{Id: c.ID})
	}
	if err != nil && !over(err) {
		return fmt.Errorf("release: %w", err)
	}
	return nil
}

// over reports whether till has no such hold: it ended, or never was.
func over(err error) bool {
	return reason(err) == "TILL_SPEND_CLOSED" || status.Code(err) == codes.NotFound
}

// take takes the cost: from the hold, and what the hold does not cover, or
// all when it ran out, from the rest of the customer's credit.
func (cs *Charges) take(ctx context.Context, c *Charge) error {
	if c.Cost == 0 { // to till, a capture of 0 is one of the whole hold
		return cs.release(ctx, c, Free)
	}
	paid := min(c.Cost, c.Max)
	if _, err := cs.credits.CaptureSpend(ctx, &paymentv1.CaptureSpendRequest{Id: c.ID, Amount: paid}); err != nil {
		if !over(err) {
			return fmt.Errorf("capture: %w", err)
		}
		// A hold that ran out keeps its credit from the customer until till
		// comes by, unless it is given back.
		if err := cs.giveBack(ctx, c); err != nil {
			return err
		}
		paid = 0
	}
	state := Charged
	if more := c.Cost - paid; more > 0 {
		switch err := cs.takeRest(ctx, c, more); {
		case err == nil:
			paid = c.Cost
		case reason(err) == "TILL_INSUFFICIENT_CREDIT", reason(err) == customerDeleted:
			state = Short
		default:
			return fmt.Errorf("spend the rest: %w", err)
		}
	}
	c.State, c.Paid, c.Attempts = state, paid, 0
	return nil
}

// takeRest takes amount beside the hold. The ID is the charge's with the
// suffix rest, which no charge's own has. A spend of the app's may still, or
// a charge from before that was so: then the rest is taken under an ID that
// is made from the charge's and that nobody else comes by.
func (cs *Charges) takeRest(ctx context.Context, c *Charge, amount int64) error {
	var err error
	for _, id := range []string{c.ID + rest, fmt.Sprintf("%x", sha256.Sum256([]byte(c.ID))) + rest} {
		var sp *paymentv1.Spend
		sp, err = cs.credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{Id: id, CustomerId: c.Customer,
			Currency: c.Currency, Amount: amount, Description: c.Note})
		switch {
		case err == nil && sp.GetStatus() == paymentv1.SpendStatus_SPEND_STATUS_POSTED:
			return nil
		case err == nil:
			err = fmt.Errorf("%s is %s", id, sp.GetStatus())
		case reason(err) != conflict:
			return err
		}
	}
	return err
}

// record saves c even when ctx has ended. A stale c is another process's to
// go on with.
func (cs *Charges) record(ctx context.Context, c Charge) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stepTimeout)
	defer cancel()
	if err := cs.save(ctx, &c); !errors.Is(err, ErrStale) {
		cs.warn(ctx, c, err)
	}
}

func (cs *Charges) save(ctx context.Context, c *Charge) error {
	err := cs.store.Save(ctx, *c)
	if err == nil {
		c.Version++
	}
	return err
}

func (cs *Charges) warn(ctx context.Context, c Charge, err error) {
	if err != nil {
		cs.cfg.Logger.WarnContext(ctx, "charge not settled yet", slog.String("charge", c.ID), slog.String("state", string(c.State)), slog.Any("error", err))
	}
}

// clean makes an error fit for a store: text, without the NUL that PostgreSQL
// does not take, and at most maxError bytes of it.
func clean(s string) string {
	s = s[:min(len(s), 2*maxError)]
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	return strings.ToValidUTF8(s[:min(len(s), maxError)], "")
}

// conflict is till's reason to refuse an ID that something else has.
const conflict = "TILL_IDEMPOTENCY_CONFLICT"

// customerDeleted is the reason of a spend of a deleted customer.
const customerDeleted = "TILL_CUSTOMER_DELETED"

// reason is that of till's error, such as TILL_SPEND_CLOSED.
func reason(err error) string {
	s, _ := status.FromError(err)
	for _, d := range s.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			return info.GetReason()
		}
	}
	return ""
}
