package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

// ruleValues are the rules in force, or those of the configuration file.
type ruleValues struct {
	// Currencies are those new payments may be made in; empty is any.
	Currencies    []string `json:"currencies"`
	ReconcileAt   string   `json:"reconcile_at"`
	ReconcileDays int      `json:"reconcile_days"`
}

func valuesOf(r domain.Rules) ruleValues {
	return ruleValues{orEmpty(r.Currencies), r.ReconcileAt, r.ReconcileDays}
}

// ruleChoices are what operators set; null follows the configuration file.
type ruleChoices struct {
	Currencies    *[]string `json:"currencies"`
	ReconcileAt   *string   `json:"reconcile_at"`
	ReconcileDays *int      `json:"reconcile_days"`
}

type currencyUseView struct {
	Currency string `json:"currency"`
	// Kind is provider, top_up, plan or pack.
	Kind string `json:"kind"`
	App  string `json:"app,omitempty"`
	ID   string `json:"id,omitempty"`
}

type rulesView struct {
	Revision int64 `json:"revision"`
	ruleChoices
	InForce    ruleValues `json:"in_force"`
	Configured ruleValues `json:"configured"`
	// Uses are what sells in a currency now, which cannot be left out meanwhile.
	Uses []currencyUseView `json:"uses"`
	// ReconcileOff says that the configuration file turns the daily
	// reconciliation off; otherwise NextReconcile is when it runs next.
	ReconcileOff  bool       `json:"reconcile_off"`
	NextReconcile *time.Time `json:"next_reconcile_time,omitempty"`
	UpdateTime    *time.Time `json:"update_time,omitempty"`
	UpdatedBy     string     `json:"updated_by,omitempty"`
}

func (s *Server) rulesNow(ctx context.Context) (any, error) {
	all, err := s.Settings.Everything(ctx)
	if err != nil {
		return nil, err
	}
	r := all.Rules
	out := rulesView{Revision: r.Revision, ruleChoices: ruleChoices{r.Currencies, r.ReconcileAt, r.ReconcileDays},
		InForce: valuesOf(r.Over(s.Defaults)), Configured: valuesOf(s.Defaults), ReconcileOff: s.ReconcileOff, UpdatedBy: r.UpdatedBy,
		Uses: views(all.CurrencyUses(), func(u settings.CurrencyUse) currencyUseView { return currencyUseView(u) })}
	if r.Revision > 0 {
		out.UpdateTime = &r.UpdateTime
	}
	if !s.ReconcileOff {
		next, err := s.Service.NextReconcile(ctx)
		if err != nil {
			return nil, err
		}
		if !next.IsZero() {
			out.NextReconcile = &next
		}
	}
	return out, nil
}

func (s *Server) rules(r *http.Request, _ caller) (any, error) { return s.rulesNow(r.Context()) }

func (s *Server) saveRules(r *http.Request, c caller) (any, error) {
	var in struct {
		Revision int64 `json:"revision"`
		ruleChoices
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	err := s.Settings.UpdateRules(detached(r), by(c), settings.UpdateRules{Revision: in.Revision,
		Currencies: in.Currencies, ReconcileAt: in.ReconcileAt, ReconcileDays: in.ReconcileDays})
	if err != nil {
		return nil, err
	}
	return s.rulesNow(r.Context())
}
