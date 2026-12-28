package provider_test

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/till/internal/adapter/provider"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The vectors were signed with openssl dgst -sha256 -sign, apart from the
// code under test.
const (
	message   = "a=1&b=2"
	signature = "r93DMY1DZ43LKSre55DZTjuSkLgeBbtzVbsWESk9cO/QIYqqDkj4dJM/lZKYacorFBKYbJPDxQuNUVx1/EP8esZRSd0dEeXZTdVBT5q475mtkpE6b/ZPTjtM8GDB2UOQIfYBT6eVsk4qBB0/mUlwgZ71VQU3TuLmXbI+6QfeRsdalW7MmfjYeuLQxF71rtInPuN1bHhBvHZ1WMVJc+N39lEvLA/JZ1hamvN4epvm6q1WUPTFub7fY7rbkopzCjVLuFELohSUNGeMHUokeImq4dRYZ1W9digQe3cZtWOMD14y3F3yygHb3Fz1lY+i2i91mz0gBbXBkiHSVcxQSkQnug=="
)

// bare returns the base64 lines of a PEM file, without its armor.
func bare(t *testing.T, name string) []byte {
	lines := strings.Split(strings.TrimSpace(string(read(t, name))), "\n")
	return []byte(strings.Join(lines[1:len(lines)-1], "\n"))
}

func TestSignAndVerify(t *testing.T) {
	for _, name := range []string{"app_private.pem", "app_private_pkcs1.pem"} {
		key, err := provider.ParsePrivateKey(read(t, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sig, err := provider.Sign(key, []byte(message))
		if err != nil || sig != signature {
			t.Fatalf("%s: Sign = %q, %v; want openssl's", name, sig, err)
		}
	}
	public, err := provider.ParsePublicKey(read(t, "app_public.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if !provider.Verify(public, []byte(message), signature) {
		t.Fatal("openssl's signature does not verify")
	}
	for _, tamper := range []struct{ msg, sig string }{
		{message + "&c=3", signature}, {message, "x" + signature[1:]}, {message, "not base64!"}, {message, ""},
	} {
		if provider.Verify(public, []byte(tamper.msg), tamper.sig) {
			t.Errorf("Verify(%q, %.10q) = true", tamper.msg, tamper.sig)
		}
	}
	if provider.Verify(nil, []byte(message), signature) {
		t.Error("Verify with no key")
	}
	peer, err := provider.ParsePublicKey(read(t, "peer_public.pem"))
	if err != nil || provider.Verify(peer, []byte(message), signature) {
		t.Fatalf("another key verifies: %v", err)
	}
}

func TestParseKeys(t *testing.T) {
	// Alipay's console shows keys as bare base64.
	if _, err := provider.ParsePublicKey(bare(t, "app_public.pem")); err != nil {
		t.Fatalf("bare public key: %v", err)
	}
	if _, err := provider.ParsePrivateKey(bare(t, "app_private.pem")); err != nil {
		t.Fatalf("bare private key: %v", err)
	}
	if _, err := provider.ParsePrivateKey(bare(t, "app_private_pkcs1.pem")); err != nil {
		t.Fatalf("bare PKCS #1 private key: %v", err)
	}
	cert, err := provider.ParsePublicKey(read(t, "peer_cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	peer, _ := provider.ParsePublicKey(read(t, "peer_public.pem"))
	if !cert.Equal(peer) {
		t.Fatal("the certificate's key is not the peer's")
	}
	pub, _ := provider.ParsePublicKey(read(t, "app_public.pem"))
	pkcs1Pub := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(pub)})
	if _, err := provider.ParsePublicKey(pkcs1Pub); err != nil {
		t.Fatalf("PKCS #1 public key: %v", err)
	}
	for name, data := range map[string]string{
		"garbage":    "nope",
		"empty":      "",
		"wrong type": string(read(t, "app_public.pem")),
	} {
		if _, err := provider.ParsePrivateKey([]byte(data)); err == nil {
			t.Errorf("private %s: want an error", name)
		}
	}
	if _, err := provider.ParsePublicKey(read(t, "app_private.pem")); err == nil {
		t.Error("a private key parsed as public")
	}
	certs, err := provider.ParseCertificates(read(t, "peer_cert.pem"))
	if err != nil || len(certs) != 1 || certs[0].SerialNumber.Text(16) != "7dc9" {
		t.Fatalf("ParseCertificates: %v", err)
	}
	if _, err := provider.ParseCertificates(read(t, "peer_public.pem")); err == nil {
		t.Error("certificates from a key")
	}
}

func TestYuanAndFen(t *testing.T) {
	for fen, yuan := range map[int64]string{1: "0.01", 10: "0.10", 100: "1.00", 8888: "88.88", 99_999_999: "999999.99"} {
		if got := provider.Yuan(fen); got != yuan {
			t.Errorf("Yuan(%d) = %q", fen, got)
		}
		if got, err := provider.Fen(yuan); err != nil || got != fen {
			t.Errorf("Fen(%q) = %d, %v", yuan, got, err)
		}
	}
	for yuan, fen := range map[string]int64{"1": 100, "1.5": 150, "0.0": 0} {
		if got, err := provider.Fen(yuan); err != nil || got != fen {
			t.Errorf("Fen(%q) = %d, %v", yuan, got, err)
		}
	}
	for _, bad := range []string{"", ".5", "1.", "1.234", "-1", "1e2", "١", "99999999999999999999"} {
		if _, err := provider.Fen(bad); err == nil {
			t.Errorf("Fen(%q): want an error", bad)
		}
	}
}
