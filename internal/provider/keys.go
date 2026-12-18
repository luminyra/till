package provider

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// MinRSABits is the least size of the RSA keys that sign and verify.
const MinRSABits = 2048

// ParsePrivateKey reads an RSA private key from PEM, PKCS #1 or PKCS #8, or
// from the bare base64 of its DER, as Alipay's tools print it.
func ParsePrivateKey(data []byte) (*rsa.PrivateKey, error) {
	der, kind := decodePEM(data)
	var key *rsa.PrivateKey
	switch kind {
	case "RSA PRIVATE KEY":
		key, _ = x509.ParsePKCS1PrivateKey(der)
	case "PRIVATE KEY", "":
		if parsed, err := x509.ParsePKCS8PrivateKey(der); err == nil {
			key, _ = parsed.(*rsa.PrivateKey)
		} else if kind == "" {
			key, _ = x509.ParsePKCS1PrivateKey(der)
		}
	}
	if key == nil {
		return nil, errors.New("not an RSA private key in PEM")
	}
	if key.N.BitLen() < MinRSABits {
		return nil, fmt.Errorf("RSA key of %d bits; at least %d are needed", key.N.BitLen(), MinRSABits)
	}
	return key, nil
}

// ParsePublicKey reads an RSA public key from PEM, PKIX or PKCS #1, from
// the bare base64 of its PKIX DER, as Alipay's console shows it, or from a
// certificate.
func ParsePublicKey(data []byte) (*rsa.PublicKey, error) {
	der, kind := decodePEM(data)
	var key *rsa.PublicKey
	switch kind {
	case "RSA PUBLIC KEY":
		key, _ = x509.ParsePKCS1PublicKey(der)
	case "PUBLIC KEY", "":
		if parsed, err := x509.ParsePKIXPublicKey(der); err == nil {
			key, _ = parsed.(*rsa.PublicKey)
		}
	case "CERTIFICATE":
		if cert, err := x509.ParseCertificate(der); err == nil {
			key, _ = cert.PublicKey.(*rsa.PublicKey)
		}
	}
	if key == nil {
		return nil, errors.New("not an RSA public key or certificate in PEM")
	}
	if key.N.BitLen() < MinRSABits {
		return nil, fmt.Errorf("RSA key of %d bits; at least %d are needed", key.N.BitLen(), MinRSABits)
	}
	return key, nil
}

// ParseCertificates reads every certificate of a PEM file.
func ParseCertificates(data []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("certificate: %w", err)
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificate in PEM")
	}
	return certs, nil
}

func decodePEM(data []byte) ([]byte, string) {
	if block, _ := pem.Decode(data); block != nil {
		return block.Bytes, block.Type
	}
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(data)), ""))
	if err != nil {
		return nil, "-"
	}
	return der, ""
}

// Sign signs message with SHA256withRSA, PKCS #1 v1.5, and returns the
// signature in base64: Alipay's RSA2 and WeChat Pay's
// WECHATPAY2-SHA256-RSA2048.
func Sign(key *rsa.PrivateKey, message []byte) (string, error) {
	digest := sha256.Sum256(message)
	sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// Verify checks a base64 SHA256withRSA signature of message.
func Verify(key *rsa.PublicKey, message []byte, signature string) bool {
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || key == nil {
		return false
	}
	digest := sha256.Sum256(message)
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) == nil
}

// Yuan formats fen as yuan with two decimals, as Alipay's amounts are.
func Yuan(fen int64) string {
	return strconv.FormatInt(fen/100, 10) + "." + fmt.Sprintf("%02d", fen%100)
}

// Fen parses an amount in yuan, with at most two decimals, into fen.
func Fen(yuan string) (int64, error) {
	whole, part, dot := strings.Cut(yuan, ".")
	digits := func(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }
	if !digits(whole) || dot && (!digits(part) || len(part) > 2) {
		return 0, fmt.Errorf("amount %q is not yuan", yuan)
	}
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || n > (math.MaxInt64-99)/100 {
		return 0, fmt.Errorf("amount %q is out of range", yuan)
	}
	fen := n * 100
	if dot {
		f, _ := strconv.ParseInt((part + "0")[:2], 10, 64)
		fen += f
	}
	return fen, nil
}
