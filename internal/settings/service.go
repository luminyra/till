package settings

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/providers"
	"github.com/luminyra/veto"
	"github.com/luminyra/wake"
)

// Ward is what the use cases ask of ward.
type Ward interface {
	// Has reports whether ward has an app.
	Has(ctx context.Context, app string) (bool, error)
	// CheckReader reports whether key is one of an app's secret keys that only
	// read. It fails when ward does not say.
	CheckReader(ctx context.Context, app, key string) (bool, error)
}

// Service is the use cases.
type Service struct {
	Store     Store
	Secrets   stored.Sealer
	Providers *providers.Providers
	// Ward, when nil, is not asked: whether it has an app is not checked, and no
	// key at ward is taken.
	Ward Ward
	// ConsoleApp is the app that operators sign in to. till does not serve it:
	// its backend could make its users operators.
	ConsoleApp string
	// Currencies are those payments may be made in; empty is any.
	Currencies []string
	// Changed, when set, is called after each committed change.
	Changed func(ctx context.Context)
	Audit   *wake.Recorder
	Logger  *slog.Logger
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// Operator is who makes a change.
type Operator struct {
	// ID is their ward user ID, and Name what they are shown as.
	ID, Name string
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

// attempts bounds how often a change is planned again because another one came
// first.
const attempts = 5

// errMoved is that the settings are not those that a change was planned with.
var errMoved = errors.New("the settings have changed")

// change makes a change of the settings. plan checks it against all of them as
// they are, and may take its time, such as to ask a provider; what it returns
// writes the change, in a transaction that finds the settings as plan saw them.
// When another change came first, plan is asked again. A plan without a write
// changes nothing.
func (s *Service) change(ctx context.Context, plan func(ctx context.Context, all Everything) (write func(ctx context.Context) error, err error)) error {
	for range attempts {
		// The revision comes first: a change after it is found out.
		revision, err := s.Store.SettingsRevision(ctx)
		if err != nil {
			return err
		}
		all, err := s.Store.Everything(ctx)
		if err != nil {
			return err
		}
		write, err := plan(ctx, all)
		if err != nil || write == nil {
			return err
		}
		err = s.Store.Tx(ctx, func(ctx context.Context) error {
			if err := s.Store.Touch(ctx); err != nil {
				return err
			}
			if now, err := s.Store.SettingsRevision(ctx); err != nil {
				return err
			} else if now != revision+1 {
				return errMoved
			}
			return write(ctx)
		})
		if errors.Is(err, errMoved) {
			continue
		}
		if err == nil && s.Changed != nil {
			s.Changed(ctx)
		}
		return err
	}
	return domain.ErrSettingsChanged
}

// Everything returns all settings. Their secrets are sealed.
func (s *Service) Everything(ctx context.Context) (Everything, error) { return s.Store.Everything(ctx) }

// Open counts what has not ended, of a provider or, when it is empty, of all,
// and so of an app.
func (s *Service) Open(ctx context.Context, p domain.Provider, app string) (Open, error) {
	return s.Store.Open(ctx, p, app)
}

// Billed counts the subscriptions of an app that have not ended, by the price at
// Stripe.
func (s *Service) Billed(ctx context.Context, app string) (map[string]int64, error) {
	return s.Store.Billed(ctx, app)
}

// Stream is the stream of the audit trail about what is of no app.
const Stream = "till"

// The actions of the audit trail, and the types of their resources.
const (
	ActionSaveProvider     = "provider.update"
	ActionSwitchProvider   = "provider.switch"
	ActionRollbackProvider = "provider.rollback"
	ActionDeleteProvider   = "provider.delete"
	ActionCreateApp        = "app.create"
	ActionUpdateApp        = "app.update"
	ActionDeleteApp        = "app.delete"
	ActionWardKey          = "app.ward_key"
	ActionWebhookSecret    = "app.webhook_secret"
	ActionCreateKey        = "key.create"
	ActionRevokeKey        = "key.revoke"
	ActionSavePlan         = "plan.update"
	ActionDeletePlan       = "plan.delete"
	ActionSavePack         = "pack.update"
	ActionDeletePack       = "pack.delete"

	ResourceProvider = "provider"
	ResourceApp      = "app"
	ResourceKey      = "key"
	ResourcePlan     = "plan"
	ResourcePack     = "pack"
)

// record writes a change to the audit trail in the transaction of ctx. attrs
// name settings and versions, never a value that may be secret.
func (s *Service) record(ctx context.Context, op Operator, stream, action, kind, id string, attrs map[string]any) error {
	if s.Audit == nil {
		return nil
	}
	all := map[string]any{"operator": op.Name}
	maps.Copy(all, attrs)
	_, err := s.Audit.Record(ctx, wake.Event{Stream: stream, Actor: actor(op), Action: action,
		Resource: wake.Resource{Type: kind, ID: id}, Outcome: wake.Success, Attrs: all})
	return err
}

func actor(op Operator) wake.Actor {
	if op.ID == "" {
		return wake.SystemActor(op.Name)
	}
	return wake.UserActor(op.ID)
}

// Public returns err as an operator is told of it: what is wrong with a setting
// names it, and shows no value.
func Public(err error) error {
	if bad, ok := errors.AsType[*stored.Error](err); ok {
		return domain.InvalidField(bad.Setting, bad.Message)
	}
	if bad, ok := errors.AsType[*veto.Error](err); ok {
		for _, v := range bad.Violations {
			return domain.InvalidField(v.Field, sentence(v.Field, v.Message))
		}
	}
	return err
}

func sentence(field, message string) string {
	if field == "" {
		return message
	}
	return field + " " + message
}

// differs lists the names whose values are not the same in both.
func differs(pairs map[string]bool) []string {
	return slices.Sorted(func(yield func(string) bool) {
		for name, changed := range pairs {
			if changed && !yield(name) {
				return
			}
		}
	})
}
