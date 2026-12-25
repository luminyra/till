package main

import (
	"bytes"
	"testing"

	"github.com/luminyra/seal/safe"
)

func TestCommands(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"version"}, &out, nil); err != nil || out.String() == "" {
		t.Fatalf("version: %q, %v", out.String(), err)
	}
	out.Reset()
	if err := run(t.Context(), []string{"keygen"}, &out, nil); err != nil {
		t.Fatalf("keygen: %q, %v", out.String(), err)
	}
	if _, err := safe.ParseKey(out.String()); err != nil {
		t.Fatalf("keygen: %q, %v", out.String(), err)
	}
	lookup := func(string) (string, bool) { return "", false }
	for _, args := range [][]string{{"import"}, {"import", "none.toml"}, {"test-data"}, {"test-data", "delete"}, {"customer"}, {"customer", "close", "shop"}, {"customer", "open", "shop", "u"}, {"customer", "close", "shop", "u"}, {"customer", "close", "shop", "-config", "x"}} {
		if err := run(t.Context(), args, &out, lookup); err == nil {
			t.Fatalf("%q: want an error", args)
		}
	}
	if err := run(t.Context(), []string{"check"}, &out, lookup); err == nil {
		t.Fatal("check without a configuration: want an error")
	}
	if err := run(t.Context(), []string{"check", "-h"}, &out, lookup); err == nil {
		t.Fatal("check -h: want flag.ErrHelp")
	}
	if err := run(t.Context(), nil, &out, lookup); err == nil {
		t.Fatal("serve without a configuration: want an error")
	}
}
