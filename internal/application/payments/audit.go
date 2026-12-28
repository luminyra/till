package payments

import (
	"context"
	"errors"
	"log/slog"
	"maps"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// Operator is a person who works in the console, signed in at ward.
type Operator struct {
	// ID is their ward user ID, by which the audit trail names them.
	ID string
	// Name is what they are shown as: a username or an email address.
	Name string
}

// The actions of the audit trail, and the types of their resources but
// for the reconciliation's, which the store names.
const (
	ActionRefund = "payment.refund"
	ActionGrant  = "credit.grant"
	ActionCancel = "subscription.cancel"
	ActionResume = "subscription.resume"

	ResourcePayment      = "payment"
	ResourceCredit       = "credit"
	ResourceSubscription = "subscription"
)

// audit is an event of the audit trail that a command records with the
// change it makes, in the same transaction. Commands of apps and providers
// carry none: nil records nothing.
type audit struct{ event wake.Event }

// operated returns the audit of an operator's action on a resource of app,
// which names the event's stream.
func operated(op Operator, app, action, resource, id, reason string, attrs map[string]any) *audit {
	all := map[string]any{"operator": op.Name}
	maps.Copy(all, attrs)
	return &audit{wake.Event{Stream: app, Actor: wake.UserActor(op.ID), Action: action,
		Resource: wake.Resource{Type: resource, ID: id}, Reason: reason, Attrs: all}}
}

// record writes the audit with outcome in the transaction of ctx, with more
// attributes.
func (s *Service) record(ctx context.Context, a *audit, outcome wake.Outcome, attrs map[string]any) error {
	if a == nil {
		return nil
	}
	if s.audit == nil {
		return errors.New("till: an operator's change without an audit trail")
	}
	e := a.event
	e.Outcome = outcome
	e.Attrs = maps.Clone(e.Attrs)
	maps.Copy(e.Attrs, attrs)
	_, err := s.audit.Record(ctx, e)
	return err
}

// failed records that an operator's change did not take effect, whatever
// became of the request's context, and returns err.
func (s *Service) failed(ctx context.Context, a *audit, err error) error {
	if a == nil || err == nil {
		return err
	}
	if rerr := s.record(context.WithoutCancel(ctx), a, wake.Failed, map[string]any{"error": err.Error()}); rerr != nil {
		s.log.ErrorContext(ctx, "failed change not recorded in the audit trail", slog.String("action", a.event.Action), slog.Any("error", rerr))
	}
	return err
}

// Audit reads the audit trail, newest first.
func (s *Service) Audit(ctx context.Context, q wake.Query) (wake.Page, error) {
	if s.audit == nil {
		return wake.Page{}, domain.Fail(domain.ErrUnsupported, "", "no audit trail")
	}
	return s.audit.Query(ctx, q)
}
