package rpc

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/seal/pass"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/domain"
	ward "github.com/luminyra/ward/sdk"
	"google.golang.org/grpc/metadata"
)

const key = KeyPrefix + "0123456789abcdefghijklmnopqrstuv"

func TestAuthenticate(t *testing.T) {
	a := Auth{Keys: map[string][][32]byte{"shop": {HashKey("till_sk_old"), HashKey(key)}}, Apps: []string{"shop"}}
	ctx, err := a.Authenticate(t.Context(), "Bearer "+key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.Caller(ctx)
	if err != nil || c.App != "shop" || !c.Backend {
		t.Fatalf("caller %+v, %v", c, err)
	}
	if _, err := a.Authenticate(t.Context(), "Bearer till_sk_wrong"); !errors.Is(err, errBadKey) {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := a.Authenticate(t.Context(), "Bearer eyJ.token"); !errors.Is(err, errNoVerifier) {
		t.Fatalf("token without a verifier: %v", err)
	}
	if _, err := a.Caller(t.Context()); !errors.Is(err, errNoApp) {
		t.Fatalf("no caller: %v", err)
	}
	v, err := ward.NewVerifier(ward.VerifierConfig{Issuer: "https://ward.test", Apps: []string{"shop"}, JWKSURL: "http://127.0.0.1:1/jwks",
		GatewaySecrets: []string{"BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="}})
	if err != nil {
		t.Fatal(err)
	}
	a.Verifier, a.Gateway = v, true
	if _, err := a.Authenticate(t.Context(), "Bearer eyJ.token"); err == nil {
		t.Fatal("bad token: want an error")
	}
	md := metadata.Pairs("identity-signature", "t=1,v1=00", "identity-subject", "bob", "identity-app", "shop")
	if _, err := a.Authenticate(metadata.NewIncomingContext(t.Context(), md), ""); err == nil {
		t.Fatal("bad gateway signature: want an error")
	}
	carrier := metadataCarrier(metadata.MD{})
	carrier.Set("a", "1")
	if carrier.Get("a") != "1" || len(carrier.Keys()) != 1 {
		t.Fatal("carrier")
	}
	carrier.Del("a")
	if len(Middleware(a, nil)) != 3 {
		t.Fatal("middleware")
	}
}

func TestToPublic(t *testing.T) {
	in := domain.Fail(domain.ErrNotFound, "", "payment x")
	if err := ToPublic(in); err == in || !strings.Contains(err.Error(), "payment x") {
		t.Fatalf("%v", err)
	}
	other := errors.New("db down")
	if ToPublic(other) != other {
		t.Fatal("other errors pass")
	}
}

func TestPageTokens(t *testing.T) {
	at := time.Date(2026, 12, 15, 1, 2, 3, 456789000, time.UTC)
	got, id, err := decodePaymentToken(encodePaymentToken(at, "pay_1"))
	if err != nil || !got.Equal(at) || id != "pay_1" {
		t.Fatalf("%v %s %v", got, id, err)
	}
	for _, bad := range []string{"!!", "eA", "MTIz", "eHx5"} {
		if _, _, err := decodePaymentToken(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	if pageSize(0) != defaultPageSize || pageSize(10_000) != maxPageSize || pageSize(7) != 7 {
		t.Fatal("pageSize")
	}
	if timestamp(time.Time{}) != nil {
		t.Fatal("zero time")
	}
	for _, s := range []domain.Status{domain.Pending, domain.RequiresAction, domain.Processing, "x"} {
		if statusOf(statusProto(s)) != s && s != "x" {
			t.Errorf("status %s", s)
		}
	}
	if statusOf(paymentv1.PaymentStatus_PAYMENT_STATUS_UNSPECIFIED) != "" || purposeOf(0) != "" || flowOf(0) != "" ||
		purposeProto("x") != 0 || flowProto("x") != 0 || refundStatusProto("x") != 0 || spendStatusProto("x") != 0 {
		t.Fatal("unspecified")
	}
	for _, s := range []domain.RefundStatus{domain.RefundPending, domain.RefundFailed, domain.RefundCanceled} {
		if refundStatusProto(s) == 0 {
			t.Errorf("refund %s", s)
		}
	}
	for _, s := range []domain.SpendStatus{domain.SpendPosted, domain.SpendExpired} {
		if spendStatusProto(s) == 0 {
			t.Errorf("spend %s", s)
		}
	}
	_ = context.Background
}

func TestGatewayClientIP(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	v, err := ward.NewVerifier(ward.VerifierConfig{Issuer: "https://ward.test", Apps: []string{"shop"}, JWKSURL: "http://127.0.0.1:1/jwks",
		GatewaySecrets: []string{base64.StdEncoding.EncodeToString(secret)}})
	if err != nil {
		t.Fatal(err)
	}
	a := Auth{Keys: map[string][][32]byte{"shop": {HashKey(key)}}, Apps: []string{"shop"}, Verifier: v, Gateway: true}
	signer, err := pass.NewSigner(pass.SignerConfig{Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	signed := func(id pass.Identity) metadata.MD {
		c := pass.MapCarrier{}
		if err := signer.Write(c, id); err != nil {
			t.Fatal(err)
		}
		md := metadata.MD{}
		for k, v := range c {
			md.Set(k, v)
		}
		return md
	}
	// A user behind the gateway: the client address is the one the
	// gateway signed.
	md := signed(pass.Identity{Subject: "alice", App: "shop", AuthMethod: "jwt", ClientIP: "203.0.113.7"})
	ctx, err := a.Authenticate(metadata.NewIncomingContext(t.Context(), md), "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.Caller(ctx)
	if err != nil || c.User != "alice" || c.Backend || c.ClientIP != "203.0.113.7" {
		t.Fatalf("caller %+v, %v", c, err)
	}
	// The address changed after signing breaks the signature.
	md.Set("identity-client-ip", "198.51.100.1")
	if _, err := a.Authenticate(metadata.NewIncomingContext(t.Context(), md), ""); err == nil {
		t.Fatal("a client address changed after signing: want an error")
	}
	// A backend's call carries no client address, whatever headers it
	// sends: backends name client_ip in the request.
	md = metadata.Pairs("identity-client-ip", "198.51.100.1")
	ctx, err = a.Authenticate(metadata.NewIncomingContext(t.Context(), md), "Bearer "+key)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := a.Caller(ctx); err != nil || !c.Backend || c.ClientIP != "" {
		t.Fatalf("backend %+v, %v", c, err)
	}
	// Signed by the gateway without an address, as for an access token,
	// the caller has none.
	md = signed(pass.Identity{Subject: "alice", App: "shop", AuthMethod: "jwt"})
	ctx, err = a.Authenticate(metadata.NewIncomingContext(t.Context(), md), "")
	if err != nil {
		t.Fatal(err)
	}
	if c, err := a.Caller(ctx); err != nil || c.ClientIP != "" {
		t.Fatalf("no address %+v, %v", c, err)
	}
}
