package stripe

// Account is the Stripe account that a key belongs to.
type Account struct {
	// ID is the account's, acct_.
	ID string
	// Name is what the account calls itself, empty when it does not say.
	Name string
	// Livemode says that the key moves real money.
	Livemode bool
}
