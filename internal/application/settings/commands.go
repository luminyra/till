package settings

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

// Every control-plane mutation of till's settings is a typed writ.Command
// sharing the same middleware chain: optional outer Layers (e.g. otelwrit),
// writ.Log with writ.RefusedWhen, and writ.Validate.
//
// Reads stay pure methods on Queries / Service (see queries.go) — never
// writ.Query.

type commands struct {
	saveChannel     writ.Command[SaveChannelCommand, struct{}]
	switchChannel   writ.Command[SwitchChannelCommand, struct{}]
	rollbackChannel writ.Command[RollbackChannelCommand, struct{}]
	deleteChannel   writ.Command[DeleteChannelCommand, struct{}]

	createApp           writ.Command[CreateAppCommand, struct{}]
	updateApp           writ.Command[UpdateAppCommand, struct{}]
	setWardKey          writ.Command[SetWardKeyCommand, struct{}]
	rotateWebhookSecret writ.Command[RotateWebhookSecretCommand, string]
	deleteApp           writ.Command[DeleteAppCommand, struct{}]
	retireApp           writ.Command[RetireAppCommand, RetireAppResult]
	createKey           writ.Command[CreateKeyCommand, CreatedKey]
	revokeKey           writ.Command[RevokeKeyCommand, struct{}]

	savePlan   writ.Command[SavePlanCommand, struct{}]
	deletePlan writ.Command[DeletePlanCommand, struct{}]
	savePack   writ.Command[SavePackCommand, struct{}]
	deletePack writ.Command[DeletePackCommand, struct{}]

	updateRules writ.Command[UpdateRulesCommand, struct{}]

	importSettings writ.Command[ImportCommand, map[domain.Provider]domain.ProviderAccount]
	deleteTestData writ.Command[DeleteTestDataCommand, map[string]int64]
}

// SaveChannelCommand is the command input for SaveChannel.
type SaveChannelCommand struct {
	Operator
	SaveChannel
}

// Validate checks the size and overlap bounds before planning the change.
func (c SaveChannelCommand) Validate() error { return c.SaveChannel.validate() }

// SwitchChannelCommand is the command input for SwitchChannel.
type SwitchChannelCommand struct {
	Operator
	Provider domain.Provider
	Enabled  bool
}

// RollbackChannelCommand is the command input for RollbackChannel.
type RollbackChannelCommand struct {
	Operator
	Provider domain.Provider
	Version  int
}

// DeleteChannelCommand is the command input for DeleteChannel.
type DeleteChannelCommand struct {
	Operator
	Provider domain.Provider
}

// CreateAppCommand is the command input for CreateApp.
type CreateAppCommand struct {
	Operator
	App string
}

// UpdateAppCommand is the command input for UpdateApp.
type UpdateAppCommand struct {
	Operator
	UpdateApp
}

// SetWardKeyCommand is the command input for SetWardKey.
type SetWardKeyCommand struct {
	Operator
	App, Key string
}

// Validate checks that a non-empty ward key looks like a read-only key.
func (c SetWardKeyCommand) Validate() error {
	if key := strings.TrimSpace(c.Key); key != "" {
		return ValidateWardKey(key)
	}
	return nil
}

// RotateWebhookSecretCommand is the command input for RotateWebhookSecret.
type RotateWebhookSecretCommand struct {
	Operator
	App string
	// Revision is that of the app when it was read; 0 takes any.
	Revision int64
	Overlap  time.Duration
}

// Validate checks the rotation overlap window.
func (c RotateWebhookSecretCommand) Validate() error {
	if c.Overlap < 0 || c.Overlap > maxOverlap {
		return domain.InvalidField("overlap_hours", "The earlier signing secret can sign for up to 7 days.")
	}
	return nil
}

// DeleteAppCommand is the command input for DeleteApp.
type DeleteAppCommand struct {
	Operator
	App string
}

// RetireAppCommand is the command input for RetireApp.
type RetireAppCommand struct {
	Operator
	App string
}

// RetireAppResult is the outcome of RetireApp.
type RetireAppResult struct {
	Since time.Time
	Found bool
}

// CreateKeyCommand is the command input for CreateKey.
type CreateKeyCommand struct {
	Operator
	App, Name string
}

// Validate checks the key name before generating a secret or touching the store.
func (c CreateKeyCommand) Validate() error {
	name := strings.TrimSpace(c.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return domain.InvalidField("name", "Give the key a name of up to 64 characters, such as what uses it.")
	}
	return nil
}

// CreatedKey is the stored key metadata and the one-time plaintext secret.
type CreatedKey struct {
	Key    Key
	Secret string
}

// RevokeKeyCommand is the command input for RevokeKey.
type RevokeKeyCommand struct {
	Operator
	App, KeyID string
}

// SavePlanCommand is the command input for SavePlan.
type SavePlanCommand struct {
	Operator
	SavePlan
}

// DeletePlanCommand is the command input for DeletePlan.
type DeletePlanCommand struct {
	Operator
	App, PlanID string
}

// SavePackCommand is the command input for SavePack.
type SavePackCommand struct {
	Operator
	SavePack
}

// DeletePackCommand is the command input for DeletePack.
type DeletePackCommand struct {
	Operator
	App, PackID string
}

// ImportCommand is the command input for Import.
type ImportCommand struct {
	Operator
	Import Import
	Write  bool
}

// DeleteTestDataCommand is the command input for DeleteTestData.
type DeleteTestDataCommand struct {
	Operator
	Data  TestData
	Write bool
}

func (s *Service) commands() *commands {
	s.once.Do(func() {
		layers := append(slices.Clone(s.Layers), writ.Log(s.logger(), writ.RefusedWhen(refused)), writ.Validate())
		s.cmd = commands{
			saveChannel:     writ.NewCommand("settings.SaveChannel", saveChannelHandler{s}, layers...),
			switchChannel:   writ.NewCommand("settings.SwitchChannel", switchChannelHandler{s}, layers...),
			rollbackChannel: writ.NewCommand("settings.RollbackChannel", rollbackChannelHandler{s}, layers...),
			deleteChannel:   writ.NewCommand("settings.DeleteChannel", deleteChannelHandler{s}, layers...),

			createApp:           writ.NewCommand("settings.CreateApp", createAppHandler{s}, layers...),
			updateApp:           writ.NewCommand("settings.UpdateApp", updateAppHandler{s}, layers...),
			setWardKey:          writ.NewCommand("settings.SetWardKey", setWardKeyHandler{s}, layers...),
			rotateWebhookSecret: writ.NewCommand("settings.RotateWebhookSecret", rotateWebhookSecretHandler{s}, layers...),
			deleteApp:           writ.NewCommand("settings.DeleteApp", deleteAppHandler{s}, layers...),
			retireApp:           writ.NewCommand("settings.RetireApp", retireAppHandler{s}, layers...),
			createKey:           writ.NewCommand("settings.CreateKey", createKeyHandler{s}, layers...),
			revokeKey:           writ.NewCommand("settings.RevokeKey", revokeKeyHandler{s}, layers...),

			savePlan:   writ.NewCommand("settings.SavePlan", savePlanHandler{s}, layers...),
			deletePlan: writ.NewCommand("settings.DeletePlan", deletePlanHandler{s}, layers...),
			savePack:   writ.NewCommand("settings.SavePack", savePackHandler{s}, layers...),
			deletePack: writ.NewCommand("settings.DeletePack", deletePackHandler{s}, layers...),

			updateRules: writ.NewCommand("settings.UpdateRules", updateRulesHandler{s}, layers...),

			importSettings: writ.NewCommand("settings.Import", importHandler{s}, layers...),
			deleteTestData: writ.NewCommand("settings.DeleteTestData", deleteTestDataHandler{s}, layers...),
		}
	})
	return &s.cmd
}

// refused reports whether err is a domain/validation refusal rather than an
// operational failure, so writ.Log records it at info level.
func refused(err error) bool {
	if errors.Is(err, ErrImported) || errors.Is(err, ErrServing) {
		return true
	}
	code, ok := errs.Code.Outer(err)
	return ok && strings.HasPrefix(code, "TILL_") && !strings.HasSuffix(code, "_UNAVAILABLE")
}
