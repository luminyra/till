package service

import (
	"context"
	"slices"
	"strings"

	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/notify"
	"github.com/luminyra/writ"
	"github.com/luminyra/writ/writsql"
)

// till's use cases are writ commands, each in a file of its own: an input
// and its handler. There are two kinds.
//
// The use cases that apps and the providers call, such as CreatePayment or
// HandleStripeEvent, talk to the providers and so run in no transaction:
// a request to Stripe must not hold a lock, and what the provider was
// asked for must be recorded before it is asked. Their layers are the
// Layers of Deps, such as otelwrit's, then writ.Log, then the checks of
// the caller and the input.
//
// The changes, such as ApplyIntent or SettleRefund, change a payment or a
// subscription as a provider says it stands, in one transaction: they lock
// the aggregate, apply the change, whose rules are the aggregate's, post
// to the ledger what the change asks for and save the aggregate, which
// writes only at the version it read. Their layers are the Layers of Deps,
// then writsql.Commit, which runs the rest in a transaction and stages the
// events the aggregates recorded in the outbox, then notify.Webhooks,
// which queues them for the apps' webhooks in the same transaction.
//
// Reads stay plain methods of Service: they change nothing, and their
// callers check the caller.

type commands struct {
	createPayment      writ.Command[CreatePayment, domain.Payment]
	cancelPayment      writ.Command[CancelPayment, domain.Payment]
	refundPayment      writ.Command[RefundPayment, domain.Refund]
	handleStripeEvent  writ.Command[HandleStripeEvent, struct{}]
	handleNotification writ.Command[HandleNotification, struct{}]

	createSubscription writ.Command[CreateSubscription, domain.Subscription]
	cancelSubscription writ.Command[CancelSubscription, domain.Subscription]
	resumeSubscription writ.Command[ResumeSubscription, domain.Subscription]
	changeSubscription writ.Command[ChangeSubscription, domain.Subscription]

	grant        writ.Command[Grant, Balance]
	spend        writ.Command[Spend, domain.Spend]
	captureSpend writ.Command[CaptureSpend, domain.Spend]
	releaseSpend writ.Command[ReleaseSpend, domain.Spend]

	recordPayment writ.Command[RecordPayment, domain.Payment]
	applyIntent   writ.Command[ApplyIntent, domain.Payment]
	applySession  writ.Command[ApplySession, domain.Payment]
	applyCheckout writ.Command[ApplyCheckout, domain.Payment]
	applyTrade    writ.Command[ApplyTrade, domain.Payment]
	rejectPayment writ.Command[RejectPayment, domain.Payment]
	cancelPending writ.Command[CancelPending, domain.Payment]
	recordFee     writ.Command[RecordFee, struct{}]
	requestRefund writ.Command[RequestRefund, domain.Refund]
	applyRefund   writ.Command[ApplyRefund, domain.Refund]
	settleRefund  writ.Command[SettleRefund, domain.Refund]
	recordSub     writ.Command[RecordSubscription, domain.Subscription]
	applySub      writ.Command[ApplySubscription, domain.Subscription]
	applySubSess  writ.Command[ApplySubscriptionSession, domain.Subscription]
	applyInvoice  writ.Command[ApplyInvoice, struct{}]
	endPending    writ.Command[EndPending, domain.Subscription]
	warnTrialEnds writ.Command[WarnTrialEnding, struct{}]
}

// buildCommands builds the commands once, with their layers.
func (s *Service) buildCommands(d Deps) {
	commit := writ.Transaction(s.db)
	if d.Events.Outbox != nil {
		commit = writsql.Commit(s.db, d.Events.Outbox, notify.Mapper(d.Events.Prefix, d.Events.Publish))
	}
	webhooks := notify.Webhooks(d.Events.Webhooks, d.Events.HasWebhook)
	useCase := func(extra ...writ.Layer) []writ.Layer {
		l := slices.Clone(d.Layers)
		l = append(l, logRefusals(writ.Log(s.log)))
		return append(l, extra...)
	}
	change := func() []writ.Layer {
		return append(slices.Clone(d.Layers), commit, webhooks)
	}
	validate := writ.Validate()
	billing := writ.Middleware(func(ctx context.Context, _ writ.Call, next func(context.Context) error) error {
		if err := s.billing(); err != nil {
			return err
		}
		return next(ctx)
	})
	s.cmd = commands{
		createPayment:      writ.NewCommand("payments.CreatePayment", createPayment{s}, useCase()...),
		cancelPayment:      writ.NewCommand("payments.CancelPayment", cancelPayment{s}, useCase()...),
		refundPayment:      writ.NewCommand("payments.RefundPayment", refundPayment{s}, useCase(backendOnly("refund"), validate)...),
		handleStripeEvent:  writ.NewCommand("payments.HandleStripeEvent", handleStripeEvent{s}, useCase()...),
		handleNotification: writ.NewCommand("payments.HandleNotification", handleNotification{s}, useCase()...),

		createSubscription: writ.NewCommand("subscriptions.CreateSubscription", createSubscription{s}, useCase(billing)...),
		cancelSubscription: writ.NewCommand("subscriptions.CancelSubscription", cancelSubscription{s}, useCase(billing)...),
		resumeSubscription: writ.NewCommand("subscriptions.ResumeSubscription", resumeSubscription{s}, useCase(billing)...),
		changeSubscription: writ.NewCommand("subscriptions.ChangeSubscription", changeSubscription{s}, useCase(billing, validate)...),

		grant:        writ.NewCommand("credit.Grant", grant{s}, useCase(backendOnly("grant credit"), validate)...),
		spend:        writ.NewCommand("credit.Spend", spend{s}, useCase(backendOnly("spend credit"), validate)...),
		captureSpend: writ.NewCommand("credit.CaptureSpend", captureSpend{s}, useCase(backendOnly("read spends"))...),
		releaseSpend: writ.NewCommand("credit.ReleaseSpend", releaseSpend{s}, useCase(backendOnly("read spends"))...),

		recordPayment: writ.NewCommand("payments.RecordPayment", recordPayment{s}, change()...),
		applyIntent:   writ.NewCommand("payments.ApplyIntent", applyIntent{s}, change()...),
		applySession:  writ.NewCommand("payments.ApplySession", applySession{s}, change()...),
		applyCheckout: writ.NewCommand("payments.ApplyCheckout", applyCheckout{s}, change()...),
		applyTrade:    writ.NewCommand("payments.ApplyTrade", applyTrade{s}, change()...),
		rejectPayment: writ.NewCommand("payments.RejectPayment", rejectPayment{s}, change()...),
		cancelPending: writ.NewCommand("payments.CancelPending", cancelPending{s}, change()...),
		recordFee:     writ.NewCommand("payments.RecordFee", recordFee{s}, change()...),
		requestRefund: writ.NewCommand("refunds.RequestRefund", requestRefund{s}, change()...),
		applyRefund:   writ.NewCommand("refunds.ApplyRefund", applyRefund{s}, change()...),
		settleRefund:  writ.NewCommand("refunds.SettleRefund", settleRefund{s}, change()...),
		recordSub:     writ.NewCommand("subscriptions.RecordSubscription", recordSubscription{s}, change()...),
		applySub:      writ.NewCommand("subscriptions.ApplySubscription", applySubscription{s}, change()...),
		applySubSess:  writ.NewCommand("subscriptions.ApplySubscriptionSession", applySubscriptionSession{s}, change()...),
		applyInvoice:  writ.NewCommand("subscriptions.ApplyInvoice", applyInvoice{s}, change()...),
		endPending:    writ.NewCommand("subscriptions.EndPending", endPending{s}, change()...),
		warnTrialEnds: writ.NewCommand("subscriptions.WarnTrialEnding", warnTrialEnding{s}, change()...),
	}
}

// backendOnly refuses a use case to a user: only the app's backend may do
// what. The input names the caller by embedding Caller.
func backendOnly(what string) writ.Middleware {
	return func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
		if in, ok := call.Input.(interface{ caller() Caller }); ok {
			if err := in.caller().backendOnly(what); err != nil {
				return err
			}
		}
		return next(ctx)
	}
}

// logRefusals runs log, writ.Log's middleware, so that it logs what till
// refuses, such as an invalid request or a payment that cannot be
// refunded, as a refusal rather than a failure, and returns the error
// unchanged.
func logRefusals(log writ.Middleware) writ.Middleware {
	return func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
		err := log(ctx, call, func(ctx context.Context) error {
			err := next(ctx)
			if code, ok := errs.Code.Outer(err); ok && strings.HasPrefix(code, "TILL_") && !strings.HasSuffix(code, "_UNAVAILABLE") {
				return refusal{err}
			}
			return err
		})
		if r, ok := err.(refusal); ok {
			return r.error
		}
		return err
	}
}

// refusal marks an error as the caller's, for writ.Log.
type refusal struct{ error }

func (r refusal) Unwrap() error   { return r.error }
func (r refusal) HTTPStatus() int { return 400 }
