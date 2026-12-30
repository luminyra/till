package usage_test

import (
	"context"
	"database/sql"
	"errors"
	"log"

	till "github.com/luminyra/till/sdk/go"
	"github.com/luminyra/till/sdk/go/usage"
)

// gateway stands for what your calls go through and what knows their cost.
var gateway struct {
	Cost func(ctx context.Context, ref string) (cents int64, settled bool, err error)
	Call func(ctx context.Context, ref string) error
}

func Example() {
	var db *sql.DB // your database, with usage.Schema applied
	client, err := till.Dial(till.ClientConfig{Address: "till.internal:9090", Key: "till_sk_..."})
	if err != nil {
		log.Print(err)
		return
	}
	meter := usage.MeterFunc(func(ctx context.Context, c usage.Charge) (usage.Reading, error) {
		cents, settled, err := gateway.Cost(ctx, c.Ref)
		if err != nil || !settled {
			return usage.Reading{Status: usage.Pending}, err
		}
		return usage.Reading{Status: usage.Final, Cost: cents}, nil
	})
	charges, err := usage.New(client.Credits, meter, usage.NewPostgres(db), usage.Config{})
	if err != nil {
		log.Print(err)
		return
	}
	ctx := context.Background()
	go charges.Run(ctx) // for as long as the app runs

	c, err := charges.Hold(ctx, usage.Request{ID: "user-42:req-7", Customer: "user-42", Currency: "USD", Max: 50, Ref: "trace-7"})
	switch {
	case errors.Is(err, usage.ErrNoCredit):
		log.Print("top up first")
		return
	case err != nil:
		log.Print(err)
		return
	}
	defer charges.Done(ctx, c)
	calling, cancel := context.WithDeadline(ctx, c.EndsAt)
	defer cancel()
	if err := gateway.Call(calling, c.Ref); err != nil {
		log.Print(err)
	}
}
