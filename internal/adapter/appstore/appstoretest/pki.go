package appstoretest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"time"

	"github.com/luminyra/till/internal/adapter/appstore"
	"golang.org/x/crypto/ocsp"
)

// Root is a root certificate of the fake's own, which till is told to trust
// in the place of Apple's.
type Root struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

// NewKey makes a P-256 key, as App Store Connect does.
func NewKey() *ecdsa.PrivateKey { return must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)) }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func serial() *big.Int { return must(rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 100))) }

// NewRoot makes a root certificate.
func NewRoot() Root {
	key := NewKey()
	now := time.Now()
	t := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "NOT Apple: appstore-fake root"},
		NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(20, 0, 0), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der := must(x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key))
	return Root{Cert: must(x509.ParseCertificate(der)), Key: key}
}

// PEM returns the certificate, for till's appstore.root_cert_file.
func (r Root) PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.Cert.Raw})
}

// Signer signs as the App Store does: ES256, with a chain of three whose
// first two certificates carry Apple's marker extensions.
type Signer struct {
	root, intermediate, leaf *x509.Certificate
	intermediateKey, leafKey *ecdsa.PrivateKey
	rootKey                  *ecdsa.PrivateKey
}

// SignerOptions leave parts of a chain out, to test that it is refused.
type SignerOptions struct {
	// OCSP is the URL of the responder that the certificates name.
	OCSP string
	// NoLeafMarker and NoIntermediateMarker leave out Apple's extensions.
	NoLeafMarker, NoIntermediateMarker bool
	// Expired makes a leaf whose time is over.
	Expired bool
}

// NewSigner makes an intermediate and a leaf certificate under a root.
func NewSigner(root Root, o SignerOptions) *Signer {
	s := &Signer{root: root.Cert, rootKey: root.Key, intermediateKey: NewKey(), leafKey: NewKey()}
	marker := func(leave bool, id ...int) []pkix.Extension {
		if leave {
			return nil
		}
		return []pkix.Extension{{Id: asn1.ObjectIdentifier(append([]int{1, 2, 840, 113635, 100, 6}, id...)), Value: []byte{5, 0}}}
	}
	var responders []string
	if o.OCSP != "" {
		responders = []string{o.OCSP}
	}
	it := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "NOT Apple: appstore-fake intermediate"},
		NotBefore: root.Cert.NotBefore, NotAfter: root.Cert.NotAfter, IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign, OCSPServer: responders, ExtraExtensions: marker(o.NoIntermediateMarker, 2, 1)}
	s.intermediate = must(x509.ParseCertificate(must(x509.CreateCertificate(rand.Reader, it, root.Cert, &s.intermediateKey.PublicKey, root.Key))))
	lt := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "NOT Apple: appstore-fake signing"},
		NotBefore: root.Cert.NotBefore, NotAfter: root.Cert.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, OCSPServer: responders,
		ExtraExtensions: marker(o.NoLeafMarker, 11, 1)}
	if o.Expired {
		lt.NotAfter = lt.NotBefore.Add(time.Hour)
	}
	s.leaf = must(x509.ParseCertificate(must(x509.CreateCertificate(rand.Reader, lt, s.intermediate, &s.leafKey.PublicKey, s.intermediateKey))))
	return s
}

// Sign returns payload as a JWS. header, when set, changes its header.
func (s *Signer) Sign(payload any, header ...func(map[string]any)) string {
	h := map[string]any{"alg": "ES256"}
	var chain []string
	for _, c := range []*x509.Certificate{s.leaf, s.intermediate, s.root} {
		chain = append(chain, base64.StdEncoding.EncodeToString(c.Raw))
	}
	h["x5c"] = chain
	for _, f := range header {
		f(h)
	}
	part := func(v any) string { return base64.RawURLEncoding.EncodeToString(must(json.Marshal(v))) }
	return must(appstore.SignES256(s.leafKey, part(h)+"."+part(payload)))
}

// serveOCSP answers whether one of the signer's certificates is revoked.
func (s *Signer) serveOCSP(w http.ResponseWriter, r *http.Request, now time.Time, revoked bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		http.Error(w, "unreadable", http.StatusBadRequest)
		return
	}
	req, err := ocsp.ParseRequest(body)
	if err != nil {
		http.Error(w, "not an OCSP request", http.StatusBadRequest)
		return
	}
	issuer, key := s.intermediate, s.intermediateKey
	if req.SerialNumber.Cmp(s.intermediate.SerialNumber) == 0 {
		issuer, key = s.root, s.rootKey
	}
	t := ocsp.Response{Status: ocsp.Good, SerialNumber: req.SerialNumber, ThisUpdate: now.Add(-time.Minute).Truncate(time.Second),
		NextUpdate: now.Add(12 * time.Hour).Truncate(time.Second), IssuerHash: crypto.SHA256}
	if revoked {
		t.Status, t.RevokedAt = ocsp.Revoked, now.Add(-time.Hour)
	}
	w.Header().Set("Content-Type", "application/ocsp-response")
	_, _ = w.Write(must(ocsp.CreateResponse(issuer, issuer, t, key)))
}
