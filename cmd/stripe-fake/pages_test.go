package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestMoney(t *testing.T) {
	for _, c := range []struct {
		amount   int64
		currency string
		want     string
	}{
		{1999, "usd", "19.99 USD"}, {5, "eur", "0.05 EUR"}, {0, "usd", "0.00 USD"},
		{500, "jpy", "500 JPY"}, {5, "mga", "5 MGA"}, {0, "krw", "0 KRW"},
		{1500, "kwd", "1.500 KWD"}, {7, "bhd", "0.007 BHD"},
		{500, "ugx", "5.00 UGX"}, {500, "isk", "5.00 ISK"},
	} {
		if got := money(c.amount, c.currency); got != c.want {
			t.Errorf("money(%d, %s) = %q; want %q", c.amount, c.currency, got, c.want)
		}
	}
}

// In a workspace, compare the fake's lists with the ones Deck uses.
func TestDecimalsAreTheConsoles(t *testing.T) {
	if _, err := os.Stat("../../../deck"); os.IsNotExist(err) {
		t.Skip("Deck is not checked out next to Till")
	}
	source, err := os.ReadFile("../../../deck/modules/till/src/lib/money.ts")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{"none": zeroDecimal, "three": threeDecimal} {
		list := regexp.MustCompile(`const ` + name + ` = new Set\(\[([^\]]*)\]\)`).FindSubmatch(source)
		if list == nil {
			t.Fatalf("money.ts has no list %s", name)
		}
		if got := strings.Split(strings.ReplaceAll(string(list[1]), `"`, ""), ", "); !slices.Equal(got, want) {
			t.Errorf("%s: the console has %v, the fake %v", name, got, want)
		}
	}
}
