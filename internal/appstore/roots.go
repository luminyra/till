package appstore

import (
	"crypto/x509"
	_ "embed"
)

// Apple's root certificates, as published under "Apple Root Certificates" at
// https://www.apple.com/certificateauthority/, which Apple's App Store Server
// Library asks to be given (https://github.com/apple/app-store-server-library-node,
// "Obtaining Apple Root Certificates"). They were downloaded on 2026-12-24,
// and are the ones in macOS's own trust store. Their SHA-256 fingerprints,
// which a test checks, are
//
//	Apple Root CA       B0B1730ECBC7FF4505142C49F1295E6EDA6BCAED7E2C68C5BE91B5A11001F024
//	Apple Root CA - G2  C2B9B042DD57830E7D117DAC55AC8AE19407D38E41D88F3215BC3A890444A050
//	Apple Root CA - G3  63343ABFB89A6A03EBB57E9B3F5FA7BE7C4F5C756F3017B3A8C488C3653E9179
//
// The App Store signs under G3 today. The others are trusted as Apple's
// library trusts them, and only for a chain with Apple's marker extensions.
var (
	//go:embed roots/AppleIncRootCertificate.cer
	rootCA []byte
	//go:embed roots/AppleRootCA-G2.cer
	rootG2 []byte
	//go:embed roots/AppleRootCA-G3.cer
	rootG3 []byte
)

// Roots returns Apple's root certificates.
func Roots() []*x509.Certificate {
	var out []*x509.Certificate
	for _, der := range [][]byte{rootCA, rootG2, rootG3} {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			panic(err) // Embedded.
		}
		out = append(out, c)
	}
	return out
}
