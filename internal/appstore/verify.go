package appstore

import (
	"bytes"
	"cmp"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"golang.org/x/crypto/ocsp"
)

// ErrUntrusted is signed data that Apple did not sign, or that is not for
// this app or environment.
var ErrUntrusted = errors.New("appstore: signed data is not to be trusted")

// Apple's marker extensions of the certificates that sign App Store data.
// The leaf's is of Mac App Store receipt signing, section 4.11.10 of Apple's
// Certification Practice Statement for Worldwide Developer Relations; the
// intermediate's is named in
// https://developer.apple.com/documentation/appstoreserverapi/jwsdecodedheader.
var (
	leafMarker         = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 11, 1}
	intermediateMarker = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 2, 1}
	appleExtensions    = asn1.ObjectIdentifier{1, 2, 840, 113635, 100}
)

const (
	// maxSignedBytes bounds a JWS: its three certificates take about 4 KB,
	// and the data of a notification holds two more JWS.
	maxSignedBytes = 256 << 10
	// ocspFresh is how long an answer of Apple's OCSP responder is used
	// before it is asked again: 15 minutes, as in Apple's library.
	ocspFresh = 15 * time.Minute
	// ocspSkew is the clock difference Apple's library allows.
	ocspSkew = time.Minute
	// maxChains bounds the chains kept; Apple signs with a few at a time.
	maxChains = 32
)

// verifier checks the JWS that the App Store signs, in the compact form of
// RFC 7515 with alg ES256 and its certificate chain in x5c. It does what
// Apple's App Store Server Library does with its online checks on: the
// chain of three goes to one of Apple's roots, which are till's own copies
// and never the one in the header; both certificates carry Apple's marker
// extensions; they are valid now; and Apple's OCSP responder says that
// neither is revoked. It is safe for concurrent use.
type verifier struct {
	roots *x509.CertPool
	// skipOCSP leaves out the question whether a certificate is revoked.
	skipOCSP bool
	http     *http.Client
	now      func() time.Time

	mu     sync.Mutex
	chains map[[sha256.Size]byte]revocation
}

// revocation is what the OCSP responder last said of a chain: good.
type revocation struct{ checked, until time.Time }

// untrusted returns an error matching ErrUntrusted.
func untrusted(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUntrusted}, args...)...)
}

// open verifies a JWS and decodes its payload into out. Fields that till
// does not know are ignored, as Apple asks. An error that does not match
// ErrUntrusted is temporary: Apple's OCSP responder did not answer.
func (v *verifier) open(ctx context.Context, signed string, out any) error {
	if len(signed) > maxSignedBytes {
		return untrusted("%d bytes", len(signed))
	}
	parts := strings.Split(signed, ".")
	if len(parts) != 3 {
		return untrusted("not a compact JWS")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return untrusted("header is not base64url")
	}
	var header struct {
		Algorithm string          `json:"alg"`
		Chain     []string        `json:"x5c"`
		Critical  json.RawMessage `json:"crit"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return untrusted("header is not JSON")
	}
	switch {
	case header.Algorithm != "ES256":
		return untrusted("alg is %.20q, not ES256", header.Algorithm)
	case header.Critical != nil:
		return untrusted("critical header parameters")
	case len(header.Chain) != 3:
		return untrusted("x5c has %d certificates, not 3", len(header.Chain))
	}
	leaf, intermediate, root, err := v.chain(header.Chain[0], header.Chain[1])
	if err != nil {
		return err
	}
	// The signature is checked before anything is asked over the network.
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return untrusted("the signing key is not of P-256")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return untrusted("the signature is not of ES256")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return untrusted("the signature does not match")
	}
	if err := v.revoked(ctx, leaf, intermediate, root); err != nil {
		return err
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return untrusted("payload is not base64url")
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return untrusted("payload: %v", err)
	}
	return nil
}

// chain verifies the leaf and the intermediate of an x5c header against the
// roots, and returns them with their root.
func (v *verifier) chain(leaf64, intermediate64 string) (leaf, intermediate, root *x509.Certificate, err error) {
	certs := make([]*x509.Certificate, 2)
	for i, s := range []string{leaf64, intermediate64} {
		// x5c is base64, not base64url: RFC 7515, section 4.1.6.
		der, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, nil, nil, untrusted("x5c is not base64")
		}
		if certs[i], err = x509.ParseCertificate(der); err != nil {
			return nil, nil, nil, untrusted("x5c: %v", err)
		}
		// Apple's own extensions are checked below, where they matter.
		certs[i].UnhandledCriticalExtensions = slices.DeleteFunc(certs[i].UnhandledCriticalExtensions, func(id asn1.ObjectIdentifier) bool {
			return len(id) > len(appleExtensions) && id[:len(appleExtensions)].Equal(appleExtensions)
		})
	}
	leaf, intermediate = certs[0], certs[1]
	if !has(leaf, leafMarker) || !has(intermediate, intermediateMarker) {
		return nil, nil, nil, untrusted("a certificate has no App Store extension")
	}
	pool := x509.NewCertPool()
	pool.AddCert(intermediate)
	chains, err := leaf.Verify(x509.VerifyOptions{Roots: v.roots, Intermediates: pool, CurrentTime: v.now(),
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	if err != nil {
		return nil, nil, nil, untrusted("certificate chain: %v", err)
	}
	for _, c := range chains {
		if len(c) == 3 && c[1].Equal(intermediate) {
			return leaf, intermediate, c[2], nil
		}
	}
	return nil, nil, nil, untrusted("the chain does not go through its intermediate")
}

func has(c *x509.Certificate, id asn1.ObjectIdentifier) bool {
	for _, e := range c.Extensions {
		if e.Id.Equal(id) {
			return true
		}
	}
	return false
}

// revoked fails unless Apple's OCSP responder says that the leaf and the
// intermediate are good. An answer is used for ocspFresh and, when the
// responder cannot be reached after that, until the time it named itself.
func (v *verifier) revoked(ctx context.Context, leaf, intermediate, root *x509.Certificate) error {
	if v.skipOCSP {
		return nil
	}
	id := sha256.Sum256(slices.Concat(leaf.Raw, intermediate.Raw))
	now := v.now()
	v.mu.Lock()
	last, known := v.chains[id]
	v.mu.Unlock()
	if known && now.Before(last.checked.Add(ocspFresh)) && now.Before(last.until) {
		return nil
	}
	until := time.Time{}
	for _, pair := range [][2]*x509.Certificate{{leaf, intermediate}, {intermediate, root}} {
		next, err := v.ask(ctx, pair[0], pair[1])
		if err != nil {
			if known && !errors.Is(err, ErrUntrusted) && now.Before(last.until) {
				return nil
			}
			return err
		}
		if until.IsZero() || next.Before(until) {
			until = next
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.chains == nil || len(v.chains) >= maxChains {
		v.chains = map[[sha256.Size]byte]revocation{}
	}
	v.chains[id] = revocation{checked: now, until: until}
	return nil
}

// ask asks the OCSP responder that a certificate names whether its issuer
// revoked it, and returns when the answer is to be asked for again.
func (v *verifier) ask(ctx context.Context, cert, issuer *x509.Certificate) (time.Time, error) {
	if len(cert.OCSPServer) == 0 {
		return time.Time{}, untrusted("%s names no OCSP responder", cert.Subject.CommonName)
	}
	request, err := ocsp.CreateRequest(cert, issuer, &ocsp.RequestOptions{Hash: crypto.SHA256})
	if err != nil {
		return time.Time{}, untrusted("OCSP request: %v", err)
	}
	unavailable := func(err error) error {
		return &provider.Error{Provider: domain.AppStore, Code: "OCSP_UNAVAILABLE", Message: err.Error(), Temporary: true}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cert.OCSPServer[0], bytes.NewReader(request))
	if err != nil {
		return time.Time{}, untrusted("OCSP responder: %v", err)
	}
	req.Header.Set("Content-Type", "application/ocsp-request")
	req.Header.Set("Accept", "application/ocsp-response")
	resp, err := v.http.Do(req)
	if err != nil {
		return time.Time{}, unavailable(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return time.Time{}, unavailable(cmp.Or(err, fmt.Errorf("OCSP responder answered %d", resp.StatusCode)))
	}
	answer, err := ocsp.ParseResponseForCert(body, cert, issuer)
	if refusal, ok := errors.AsType[ocsp.ResponseError](err); ok {
		// tryLater, internalError and the like: not an answer.
		return time.Time{}, unavailable(refusal)
	}
	if err != nil {
		return time.Time{}, untrusted("OCSP answer: %v", err)
	}
	now := v.now()
	// ParseResponseForCert checked that the issuer signed the answer, or the
	// certificate of the responder that did.
	if r := answer.Certificate; r != nil && !r.Equal(issuer) &&
		(!slices.Contains(r.ExtKeyUsage, x509.ExtKeyUsageOCSPSigning) || now.Before(r.NotBefore.Add(-ocspSkew)) || now.After(r.NotAfter.Add(ocspSkew))) {
		return time.Time{}, untrusted("OCSP answer signed by a certificate that may not")
	}
	switch {
	case answer.Status != ocsp.Good:
		return time.Time{}, untrusted("%s is revoked or unknown to its issuer", cert.Subject.CommonName)
	case now.Before(answer.ThisUpdate.Add(-ocspSkew)) || answer.NextUpdate.IsZero() || now.After(answer.NextUpdate.Add(ocspSkew)):
		return time.Time{}, untrusted("OCSP answer is not of now")
	}
	return answer.NextUpdate, nil
}
