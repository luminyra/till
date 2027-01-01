package admin

import (
	"context"
	"errors"
	"strconv"
)

type CreatedKey struct {
	Key    Key    `json:"key"`
	Secret string `json:"secret"`
}
type WebhookSecret struct {
	Secret string `json:"secret"`
}
type AppID struct {
	AppID string `json:"appId"`
}

type ProviderList struct {
	Providers []Provider `json:"providers"`
}

func (c *Client) Providers(ctx context.Context, token string) (ProviderList, error) {
	return call[ProviderList](ctx, c, token, "GET", "providers", nil, nil)
}

func (c *Client) SaveProvider(ctx context.Context, token, provider string, in ProviderSettings) (Provider, error) {
	return call[Provider](ctx, c, token, "PUT", "providers/"+segment(provider), nil, in)
}

func (c *Client) DeleteProvider(ctx context.Context, token, provider string) (Provider, error) {
	return call[Provider](ctx, c, token, "DELETE", "providers/"+segment(provider), nil, nil)
}

func (c *Client) SwitchProvider(ctx context.Context, token, provider string, in SwitchRequest) (Provider, error) {
	return call[Provider](ctx, c, token, "POST", "providers/"+segment(provider)+"/switch", nil, in)
}

type VersionList struct {
	Versions []ProviderVersion `json:"versions"`
}

func (c *Client) ProviderVersions(ctx context.Context, token, provider string) (VersionList, error) {
	return call[VersionList](ctx, c, token, "GET", "providers/"+segment(provider)+"/versions", nil, nil)
}

func (c *Client) RestoreProvider(ctx context.Context, token, provider string, version int) (Provider, error) {
	return call[Provider](ctx, c, token, "POST", "providers/"+segment(provider)+"/versions/"+strconv.Itoa(version)+"/restore", nil, nil)
}

type ServedAppList struct {
	Apps []ServedApp `json:"apps"`
}

func (c *Client) ServedApps(ctx context.Context, token string) (ServedAppList, error) {
	return call[ServedAppList](ctx, c, token, "GET", "admin/apps", nil, nil)
}

func (c *Client) ServeApp(ctx context.Context, token string, in ServeRequest) (AppID, error) {
	return call[AppID](ctx, c, token, "POST", "admin/apps", nil, in)
}

func (c *Client) SetServedWardKey(ctx context.Context, token, app string, in WardKeyRequest) (AppID, error) {
	id := segment(app)
	if id == "" {
		return AppID{}, errors.New("till admin: invalid app")
	}
	return call[AppID](ctx, c, token, "POST", "admin/apps/"+id+":setWardKey", nil, in)
}

type AppList struct {
	Apps []AppSummary `json:"apps"`
}

func (c *Client) Apps(ctx context.Context, token string) (AppList, error) {
	return call[AppList](ctx, c, token, "GET", "apps", nil, nil)
}

func (c *Client) CreateApp(ctx context.Context, token string, in CreateAppRequest) (App, error) {
	return call[App](ctx, c, token, "POST", "apps", nil, in)
}

func (c *Client) App(ctx context.Context, token, app string) (App, error) {
	return call[App](ctx, c, token, "GET", "apps/"+segment(app), nil, nil)
}

func (c *Client) SaveApp(ctx context.Context, token, app string, in UpdateAppRequest) (App, error) {
	return call[App](ctx, c, token, "PUT", "apps/"+segment(app), nil, in)
}

func (c *Client) DeleteApp(ctx context.Context, token, app string) error {
	_, err := call[struct{}](ctx, c, token, "DELETE", "apps/"+segment(app), nil, nil)
	return err
}

func (c *Client) SetWardKey(ctx context.Context, token, app string, in WardKeyRequest) (App, error) {
	return call[App](ctx, c, token, "PUT", "apps/"+segment(app)+"/ward-key", nil, in)
}

func (c *Client) RotateWebhookSecret(ctx context.Context, token, app string, in RotateRequest) (WebhookSecret, error) {
	return call[WebhookSecret](ctx, c, token, "POST", "apps/"+segment(app)+"/webhook-secret", nil, in)
}

func (c *Client) CreateKey(ctx context.Context, token, app string, in CreateKeyRequest) (CreatedKey, error) {
	return call[CreatedKey](ctx, c, token, "POST", "apps/"+segment(app)+"/keys", nil, in)
}

func (c *Client) RevokeKey(ctx context.Context, token, app, key string) error {
	_, err := call[struct{}](ctx, c, token, "DELETE", "apps/"+segment(app)+"/keys/"+segment(key), nil, nil)
	return err
}

func (c *Client) SavePlan(ctx context.Context, token, app, id string, in PlanSettings) (App, error) {
	return call[App](ctx, c, token, "PUT", "apps/"+segment(app)+"/plans/"+segment(id), nil, in)
}

func (c *Client) DeletePlan(ctx context.Context, token, app, id string) error {
	_, err := call[struct{}](ctx, c, token, "DELETE", "apps/"+segment(app)+"/plans/"+segment(id), nil, nil)
	return err
}

func (c *Client) SavePack(ctx context.Context, token, app, id string, in PackSettings) (App, error) {
	return call[App](ctx, c, token, "PUT", "apps/"+segment(app)+"/packs/"+segment(id), nil, in)
}

func (c *Client) DeletePack(ctx context.Context, token, app, id string) error {
	_, err := call[struct{}](ctx, c, token, "DELETE", "apps/"+segment(app)+"/packs/"+segment(id), nil, nil)
	return err
}

type PriceList struct {
	Prices []PriceCheck `json:"prices"`
}

func (c *Client) CheckPrices(ctx context.Context, token, app string) (PriceList, error) {
	return call[PriceList](ctx, c, token, "GET", "apps/"+segment(app)+"/prices", nil, nil)
}

// Rules returns what holds for the till as a whole.
func (c *Client) Rules(ctx context.Context, token string) (Rules, error) {
	return call[Rules](ctx, c, token, "GET", "rules", nil, nil)
}

// UpdateRules replaces the rules. A currency that something still sells in cannot
// be left out.
func (c *Client) UpdateRules(ctx context.Context, token string, in UpdateRulesRequest) (Rules, error) {
	return call[Rules](ctx, c, token, "PUT", "rules", nil, in)
}
