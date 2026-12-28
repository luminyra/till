package domain

// ProviderAccount is the merchant's account at a provider that settings are of.
type ProviderAccount struct {
	// ID tells it from the provider's others: Stripe's acct_, the ID of
	// Alipay's application, WeChat Pay's mchid, or the issuer ID of App Store
	// Connect.
	ID string
	// Name is what the provider calls the merchant, when it says.
	Name string
	// Live says that real money moves. A sandbox, a test key and a fake are not.
	Live bool
	// Simulated says that the address is not the provider's own, as a fake's.
	Simulated bool
}
