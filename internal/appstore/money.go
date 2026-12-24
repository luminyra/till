package appstore

import (
	"fmt"
	"slices"
)

// The currencies whose smallest unit is not a hundredth, as Stripe counts
// them (https://docs.stripe.com/currencies#zero-decimal), so that an amount
// of a currency means the same in till whoever took it.
var (
	zeroDecimal  = []string{"BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG", "RWF", "VND", "VUV", "XAF", "XOF", "XPF"}
	threeDecimal = []string{"BHD", "JOD", "KWD", "OMR", "TND"}
)

// maxMilliunits bounds a price: ten billion of a currency's units.
const maxMilliunits = 10_000_000_000_000

// Minor turns an amount in milliunits, thousandths of a currency's unit, as
// Apple gives prices, into the currency's smallest unit: 1990 of USD is 199,
// 300000 of JPY is 300
// (https://developer.apple.com/documentation/appstoreserverapi/price). What
// is less than the smallest unit is rounded to the nearest, half up.
func Minor(milliunits int64, currency string) (int64, error) {
	if milliunits < 0 || milliunits > maxMilliunits {
		return 0, fmt.Errorf("appstore: price of %d milliunits", milliunits)
	}
	per := int64(10)
	switch {
	case slices.Contains(zeroDecimal, currency):
		per = 1000
	case slices.Contains(threeDecimal, currency):
		per = 1
	}
	return (milliunits + per/2) / per, nil
}
