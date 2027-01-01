package payments

import (
	"context"
	"slices"
	"strings"

	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

// till's use cases are writ commands, each in a file of its own: an input
// and its handler. There are two kinds.
//
// The use cases that apps and the providers call, such as CreatePayment or
// HandleStripeEvent, talk to the providers and so run in no transaction:
// a request to Stripe must not hold a lock, and what the provider was
// asked for must be recorded before it is asked. Their layers are the
// Layers of Deps, such as otelwrit's, then writ.Log, which logs what till
// refuses at info level, then the checks of
// the caller and the input.
//
// The changes, such as ApplyIntent or SettleRefund, change a payment or a
// subscription as a provider says it stands, in one transaction: they lock
// the aggregate, apply the change, whose rules are the aggregate's, post
// to the ledger what the change asks for and save the aggregate, which
// writes only at the version it read. Their layers are the Layers of Deps,
// then writsql.CommitTo, which runs the rest in a transaction and hands the
// events the aggregates recorded to two sinks in it: notify.Webhooks queues
// them for the apps' webhooks, and the outbox stages them for NATS, with
// till's headers only.
//
// Reads stay plain methods of Service: they change nothing, and their
// callers check the caller.

type commands struct {
	createPayment      writ.Command[CreatePayment, domain.Payment]
	cancelPayment      writ.Command[CancelPayment, domain.Payment]
	refundPayment      writ.Command[RefundPayment, domain.Refund]
	handleStripeEvent  writ.Command[HandleStripeEvent, struct{}]
	handleNotification writ.Command[HandleNotification, struct{}]
	submitAppStore     writ.Command[SubmitAppStoreTransaction, AppStoreResult]
	handleAppStore     writ.Command[HandleAppStoreNotification, struct{}]

	createSubscription writ.Command[CreateSubscription, domain.Subscription]
	cancelSubscription writ.Command[CancelSubscription, domain.Subscription]
	resumeSubscription writ.Command[ResumeSubscription, domain.Subscription]
	changeSubscription writ.Command[ChangeSubscription, domain.Subscription]
	paySubscription    writ.Command[PaySubscription, domain.Subscription]

	grant        writ.Command[Grant, Balance]
	spend        writ.Command[Spend, domain.Spend]
	captureSpend writ.Command[CaptureSpend, domain.Spend]
	releaseSpend writ.Command[ReleaseSpend, domain.Spend]

	recordPayment  writ.Command[RecordPayment, domain.Payment]
	applyIntent    writ.Command[ApplyIntent, domain.Payment]
	applySession   writ.Command[ApplySession, domain.Payment]
	applyCheckout  writ.Command[ApplyCheckout, domain.Payment]
	applyTrade     writ.Command[ApplyTrade, domain.Payment]
	rejectPayment  writ.Command[RejectPayment, domain.Payment]
	cancelPending  writ.Command[CancelPending, domain.Payment]
	recordFee      writ.Command[RecordFee, struct{}]
	recordBilled   writ.Command[RecordBilled, Billed]
	requestRefund  writ.Command[RequestRefund, domain.Refund]
	applyRefund    writ.Command[ApplyRefund, domain.Refund]
	settleRefund   writ.Command[SettleRefund, domain.Refund]
	recordExternal writ.Command[RecordExternalRefund, domain.Refund]
	recordSub      writ.Command[RecordSubscription, domain.Subscription]
	applySub       writ.Command[ApplySubscription, domain.Subscription]
	applySubSess   writ.Command[ApplySubscriptionSession, domain.Subscription]
	applyInvoice   writ.Command[ApplyInvoice, struct{}]
	endPending     writ.Command[EndPending, domain.Subscription]
	warnTrialEnds  writ.Command[WarnTrialEnding, struct{}]
	recordPeriod   writ.Command[RecordPeriod, domain.Subscription]
	endPrepaid     writ.Command[EndPrepaid, domain.Subscription]
	lapse          writ.Command[Lapse, struct{}]
	closeCustomer  writ.Command[CloseCustomer, bool]
	settleCustomer writ.Command[SettleCustomer, struct{}]

	recordAppStore   writ.Command[RecordAppStorePurchase, domain.Payment]
	applyAppStoreSub writ.Command[ApplyAppStoreSubscription, AppStoreApplied]
	recordCharges    writ.Command[RecordAppStoreCharges, bool]
	revokeAppStore   writ.Command[ApplyAppStoreRevocation, bool]
}

// buildCommands builds the commands once, with their layers.
func (s *Service) buildCommands(d Deps) {
	commit := d.Commit
	if commit == nil {
		commit = writ.Transaction(s.store)
	}
	log := writ.Log(s.log, writ.RefusedWhen(refused))
	useCase := func(extra ...writ.Layer) []writ.Layer {
		l := append(slices.Clone(d.Layers), s.pinned(), log)
		return append(l, extra...)
	}
	change := func() []writ.Layer {
		return append(slices.Clone(d.Layers), s.pinned(), commit)
	}
	validate := writ.Validate()
	// A till without Stripe has subscriptions too: those of the App Store, that
	// it cannot change, and prepaid ones. Their use cases say so.
	billed := writ.Middleware(func(ctx context.Context, _ writ.Call, next func(context.Context) error) error {
		if err := s.billing(ctx); err != nil && s.use(ctx).AppStore == nil && len(s.use(ctx).Channels) == 0 {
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
		submitAppStore:     writ.NewCommand("appstore.SubmitTransaction", submitAppStoreTransaction{s}, useCase()...),
		handleAppStore:     writ.NewCommand("appstore.HandleNotification", handleAppStoreNotification{s}, useCase()...),

		createSubscription: writ.NewCommand("subscriptions.CreateSubscription", createSubscription{s}, useCase()...),
		cancelSubscription: writ.NewCommand("subscriptions.CancelSubscription", cancelSubscription{s}, useCase(billed)...),
		resumeSubscription: writ.NewCommand("subscriptions.ResumeSubscription", resumeSubscription{s}, useCase(billed)...),
		changeSubscription: writ.NewCommand("subscriptions.ChangeSubscription", changeSubscription{s}, useCase(billed, validate)...),
		paySubscription:    writ.NewCommand("subscriptions.PaySubscription", paySubscription{s}, useCase(billed, validate)...),

		grant:        writ.NewCommand("credit.Grant", grant{s}, useCase(backendOnly("grant credit"), validate)...),
		spend:        writ.NewCommand("credit.Spend", spend{s}, useCase(backendOnly("spend credit"), validate)...),
		captureSpend: writ.NewCommand("credit.CaptureSpend", captureSpend{s}, useCase(backendOnly("read spends"))...),
		releaseSpend: writ.NewCommand("credit.ReleaseSpend", releaseSpend{s}, useCase(backendOnly("read spends"))...),

		recordPayment:  writ.NewCommand("payments.RecordPayment", recordPayment{s}, change()...),
		applyIntent:    writ.NewCommand("payments.ApplyIntent", applyIntent{s}, change()...),
		applySession:   writ.NewCommand("payments.ApplySession", applySession{s}, change()...),
		applyCheckout:  writ.NewCommand("payments.ApplyCheckout", applyCheckout{s}, change()...),
		applyTrade:     writ.NewCommand("payments.ApplyTrade", applyTrade{s}, change()...),
		rejectPayment:  writ.NewCommand("payments.RejectPayment", rejectPayment{s}, change()...),
		cancelPending:  writ.NewCommand("payments.CancelPending", cancelPending{s}, change()...),
		recordFee:      writ.NewCommand("payments.RecordFee", recordFee{s}, change()...),
		recordBilled:   writ.NewCommand("payments.RecordBilled", recordBilled{s}, change()...),
		requestRefund:  writ.NewCommand("refunds.RequestRefund", requestRefund{s}, change()...),
		applyRefund:    writ.NewCommand("refunds.ApplyRefund", applyRefund{s}, change()...),
		settleRefund:   writ.NewCommand("refunds.SettleRefund", settleRefund{s}, change()...),
		recordExternal: writ.NewCommand("refunds.RecordExternalRefund", recordExternalRefund{s}, change()...),
		recordSub:      writ.NewCommand("subscriptions.RecordSubscription", recordSubscription{s}, change()...),
		applySub:       writ.NewCommand("subscriptions.ApplySubscription", applySubscription{s}, change()...),
		applySubSess:   writ.NewCommand("subscriptions.ApplySubscriptionSession", applySubscriptionSession{s}, change()...),
		applyInvoice:   writ.NewCommand("subscriptions.ApplyInvoice", applyInvoice{s}, change()...),
		endPending:     writ.NewCommand("subscriptions.EndPending", endPending{s}, change()...),
		warnTrialEnds:  writ.NewCommand("subscriptions.WarnTrialEnding", warnTrialEnding{s}, change()...),
		recordPeriod:   writ.NewCommand("subscriptions.RecordPeriod", recordPeriod{s}, change()...),
		endPrepaid:     writ.NewCommand("subscriptions.EndPrepaid", endPrepaid{s}, change()...),
		lapse:          writ.NewCommand("subscriptions.Lapse", lapse{s}, change()...),
		closeCustomer:  writ.NewCommand("customers.CloseCustomer", closeCustomer{s}, change()...),
		settleCustomer: writ.NewCommand("customers.SettleCustomer", settleCustomer{s}, change()...),

		recordAppStore:   writ.NewCommand("appstore.RecordPurchase", recordAppStorePurchase{s}, change()...),
		applyAppStoreSub: writ.NewCommand("appstore.ApplySubscription", applyAppStoreSubscription{s}, change()...),
		recordCharges:    writ.NewCommand("appstore.RecordCharges", recordAppStoreCharges{s}, change()...),
		revokeAppStore:   writ.NewCommand("appstore.ApplyRevocation", applyAppStoreRevocation{s}, change()...),
	}
}

// backendOnly refuses a use case to a user: only the app's backend may do
// what. The input names the caller by embedding Caller; an input that does
// not is refused, so that a command missing it fails closed.
func backendOnly(what string) writ.Middleware {
	return func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
		in, ok := call.Input.(interface{ caller() Caller })
		if !ok {
			return domain.Fail(domain.ErrForbidden, "", "%s: input %T names no caller", what, call.Input)
		}
		if err := in.caller().backendOnly(what); err != nil {
			return err
		}
		return next(ctx)
	}
}

// refused reports whether err is one that till refuses, such as an invalid
// request or a payment that cannot be refunded, rather than a failure, for
// writ.Log: a till error whose code does not say that a provider is
// unavailable.
func refused(err error) bool {
	code, ok := errs.Code.Outer(err)
	return ok && strings.HasPrefix(code, "TILL_") && !strings.HasSuffix(code, "_UNAVAILABLE")
}
