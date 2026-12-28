package appstore

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/provider"
)

func TestRootsAreApples(t *testing.T) {
	want := []string{
		"b0b1730ecbc7ff4505142c49f1295e6eda6bcaed7e2c68c5be91b5a11001f024",
		"c2b9b042dd57830e7d117dac55ac8ae19407d38e41d88f3215bc3a890444a050",
		"63343abfb89a6a03ebb57e9b3f5fa7be7c4f5c756f3017b3a8c488c3653e9179",
	}
	roots := Roots()
	if len(roots) != len(want) {
		t.Fatalf("%d roots", len(roots))
	}
	for i, r := range roots {
		sum := sha256.Sum256(r.Raw)
		if got := hex.EncodeToString(sum[:]); got != want[i] {
			t.Errorf("%s: %s, want %s", r.Subject.CommonName, got, want[i])
		}
	}
}

// appleChain is a chain that the App Store has signed with, from the tests of
// Apple's App Store Server Library, and a time when it was valid.
func appleChain(t *testing.T) (leaf, intermediate string, valid time.Time) {
	t.Helper()
	data, err := os.ReadFile("testdata/apple_chain.pem")
	if err != nil {
		t.Fatal(err)
	}
	certs, err := provider.ParseCertificates(data)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(c *x509.Certificate) string { return base64.StdEncoding.EncodeToString(c.Raw) }
	return encode(certs[0]), encode(certs[1]), time.UnixMilli(1761962975000)
}

func appleVerifier(now func() time.Time) *verifier {
	pool := x509.NewCertPool()
	for _, r := range Roots() {
		pool.AddCert(r)
	}
	return &verifier{roots: pool, http: &http.Client{Timeout: 20 * time.Second}, now: now}
}

func TestApplesOwnChain(t *testing.T) {
	leaf, intermediate, valid := appleChain(t)
	v := appleVerifier(func() time.Time { return valid })
	if _, _, root, err := v.chain(leaf, intermediate); err != nil || !strings.Contains(root.Subject.CommonName, "G3") {
		t.Fatalf("chain: %v", err)
	}
	v.now = func() time.Time { return valid.AddDate(20, 0, 0) }
	if _, _, _, err := v.chain(leaf, intermediate); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("expired chain: %v", err)
	}
	v.now, v.roots = func() time.Time { return valid }, x509.NewCertPool()
	if _, _, _, err := v.chain(leaf, intermediate); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("other roots: %v", err)
	}
}

// TestLiveOCSP asks Apple's OCSP responder about Apple's own chain, when
// TILL_TEST_APPLE_OCSP is set.
func TestLiveOCSP(t *testing.T) {
	if os.Getenv("TILL_TEST_APPLE_OCSP") == "" {
		t.Skip("set TILL_TEST_APPLE_OCSP to ask Apple")
	}
	leaf64, intermediate64, _ := appleChain(t)
	v := appleVerifier(time.Now)
	leaf, intermediate, root, err := v.chain(leaf64, intermediate64)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.revoked(t.Context(), leaf, intermediate, root); err != nil {
		t.Fatal(err)
	}
}
