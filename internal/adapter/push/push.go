// Package push tells customers' connected devices that their credit,
// payments or subscriptions changed: it sends Push frames through pier,
// with a moor router over pier's route bucket and node inboxes, to every
// connection of the customer in the app, keyed <app>:<customer> as pier
// keys them.
//
// A push is at most once and best effort. The service hands it over once
// the change commits; it waits in a bounded queue, which drops what does
// not fit, and one worker delivers the queue in order. A push that cannot
// be delivered is dropped: a client that reconnects reads the state again.
package push

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/luminyra/moor"
	pier "github.com/luminyra/pier/api"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/wire"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/protobuf/proto"
)

// The methods of till's push commands, the low 16 bits of a command whose
// high 16 bits are the configured service.
const (
	MethodBalance      uint16 = 1
	MethodPayment      uint16 = 2
	MethodSubscription uint16 = 3
)

// DefaultService is the service of till's push commands, 0x0010.
const DefaultService uint16 = 16

// Router delivers frames to connections, as *moor.Router does.
type Router interface {
	Deliver(ctx context.Context, f moor.Frame, targets ...moor.Target) error
}

// Credit reads a customer's credit and the entry a transfer posted to it,
// as payments.Service.CreditChange does.
type Credit func(ctx context.Context, app, customer, currency, transfer string) (payments.Balance, *payments.Entry, error)

// Config configures a Pusher.
type Config struct {
	// Service is the high 16 bits of the commands; zero means
	// DefaultService.
	Service uint16
	// Queue bounds the pushes waiting; zero means 1024.
	Queue int
	// Timeout bounds the delivery of one push; zero means five seconds.
	Timeout time.Duration
	// Router returns the router, and is called again after it fails, so
	// that pushes start once pier's bucket can be reached.
	Router func(ctx context.Context) (Router, error)
	// Credit reads balances for BalancePush.
	Credit Credit
	Logger *slog.Logger
	// Meter, when set, counts the pushes as till.pushes, by kind and
	// outcome: delivered, dropped or failed.
	Meter metric.Meter
}

type job struct {
	app, customer, kind string
	method              uint16
	build               func(context.Context) (proto.Message, error)
}

// Pusher is a service.Pusher that delivers through pier. Run it with srv,
// or Start it and Shutdown it.
type Pusher struct {
	cfg     Config
	log     *slog.Logger
	queue   chan job
	counter metric.Int64Counter

	mu     sync.Mutex
	router Router
	retry  time.Time

	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
	started bool
}

var _ payments.Pusher = (*Pusher)(nil)

// New returns a pusher.
func New(cfg Config) (*Pusher, error) {
	if cfg.Router == nil {
		return nil, errors.New("push: Router is required")
	}
	cfg.Service = cmp.Or(cfg.Service, DefaultService)
	cfg.Queue = cmp.Or(cfg.Queue, 1024)
	cfg.Timeout = cmp.Or(cfg.Timeout, 5*time.Second)
	p := &Pusher{cfg: cfg, log: cmp.Or(cfg.Logger, slog.Default()), queue: make(chan job, cfg.Queue),
		stop: make(chan struct{}), done: make(chan struct{})}
	if cfg.Meter != nil {
		c, err := cfg.Meter.Int64Counter("till.pushes", metric.WithUnit("{push}"),
			metric.WithDescription("Pushes to customers' devices, by kind and outcome."))
		if err != nil {
			return nil, err
		}
		p.counter = c
	}
	return p, nil
}

// Command returns the command of a method.
func (p *Pusher) Command(method uint16) uint32 { return pier.Command(p.cfg.Service, method) }

// Balance pushes a BalancePush, read when it is delivered.
func (p *Pusher) Balance(app, customer, currency, transfer string) {
	p.enqueue(job{app: app, customer: customer, kind: "balance", method: MethodBalance,
		build: func(ctx context.Context) (proto.Message, error) {
			if p.cfg.Credit == nil {
				return nil, errors.New("push: no Credit")
			}
			b, e, err := p.cfg.Credit(ctx, app, customer, currency, transfer)
			if err != nil {
				return nil, err
			}
			return wire.BalancePush(b, e), nil
		}})
}

// Payment pushes a PaymentPush.
func (p *Pusher) Payment(payment domain.Payment) {
	msg := wire.PaymentPush(payment)
	p.enqueue(job{app: payment.App, customer: payment.Customer, kind: "payment", method: MethodPayment,
		build: func(context.Context) (proto.Message, error) { return msg, nil }})
}

// Subscription pushes a SubscriptionPush.
func (p *Pusher) Subscription(sub domain.Subscription) {
	msg := wire.SubscriptionPush(sub)
	p.enqueue(job{app: sub.App, customer: sub.Customer, kind: "subscription", method: MethodSubscription,
		build: func(context.Context) (proto.Message, error) { return msg, nil }})
}

func (p *Pusher) enqueue(j job) {
	select {
	case p.queue <- j:
	default:
		p.count(j.kind, "dropped")
		p.log.Warn("push dropped: the queue is full", slog.String("kind", j.kind), slog.String("app", j.app))
	}
}

func (p *Pusher) count(kind, outcome string) {
	if p.counter != nil {
		p.counter.Add(context.Background(), 1, metric.WithAttributes(attribute.String("kind", kind), attribute.String("outcome", outcome)))
	}
}

// Start starts the worker.
func (p *Pusher) Start(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started {
		p.started = true
		go p.run()
	}
	return nil
}

// Wait blocks until the worker stops.
func (p *Pusher) Wait() error {
	<-p.done
	return nil
}

// Shutdown delivers what is queued, until ctx ends, and stops.
func (p *Pusher) Shutdown(ctx context.Context) error {
	p.once.Do(func() { close(p.stop) })
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if !started {
		return nil
	}
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Pusher) run() {
	defer close(p.done)
	for {
		select {
		case j := <-p.queue:
			p.deliver(j)
		case <-p.stop:
			for {
				select {
				case j := <-p.queue:
					p.deliver(j)
				default:
					return
				}
			}
		}
	}
}

// routerFor returns the router, made on first use, and again a while after
// making it failed.
func (p *Pusher) routerFor(ctx context.Context) (Router, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.router != nil {
		return p.router, nil
	}
	if time.Now().Before(p.retry) {
		return nil, errors.New("push: router not ready")
	}
	r, err := p.cfg.Router(ctx)
	if err != nil {
		p.retry = time.Now().Add(10 * time.Second)
		return nil, err
	}
	p.router = r
	return r, nil
}

func (p *Pusher) deliver(j job) {
	ctx, cancel := context.WithTimeout(context.Background(), p.cfg.Timeout)
	defer cancel()
	err := func() error {
		router, err := p.routerFor(ctx)
		if err != nil {
			return err
		}
		msg, err := j.build(ctx)
		if err != nil {
			return err
		}
		payload, err := proto.Marshal(msg)
		if err != nil {
			return err
		}
		frame := moor.Frame{Kind: moor.KindPush, Command: p.Command(j.method), Payload: payload}
		return router.Deliver(ctx, frame, moor.Target{User: pier.UserKey(j.app, j.customer)})
	}()
	if err != nil {
		p.count(j.kind, "failed")
		p.log.Warn("push failed", slog.String("kind", j.kind), slog.String("app", j.app), slog.Any("error", err))
		return
	}
	p.count(j.kind, "delivered")
}
