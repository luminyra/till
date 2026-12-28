package stripe

import (
	"cmp"
	"context"
	"errors"
	"net/http"
)

// Account reads whose key the client has, and whether it is of live mode. It
// changes nothing at Stripe. A restricted key needs the permission to read the
// account and the balance.
func (c *Client) Account(ctx context.Context) (Account, error) {
	var a struct {
		ID              string `json:"id"`
		BusinessProfile struct {
			Name string `json:"name"`
		} `json:"business_profile"`
		Settings struct {
			Dashboard struct {
				DisplayName string `json:"display_name"`
			} `json:"dashboard"`
		} `json:"settings"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/account", Params{}, "", &a); err != nil {
		return Account{}, err
	}
	// The account does not say of which mode the key is, but the balance does.
	var balance struct {
		Livemode *bool `json:"livemode"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/balance", Params{}, "", &balance); err != nil {
		return Account{}, err
	}
	if a.ID == "" || balance.Livemode == nil {
		return Account{}, errors.New("stripe: the answer names no account or no mode")
	}
	return Account{ID: a.ID, Name: cmp.Or(a.Settings.Dashboard.DisplayName, a.BusinessProfile.Name), Livemode: *balance.Livemode}, nil
}
