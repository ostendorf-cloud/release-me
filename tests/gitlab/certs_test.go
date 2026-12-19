// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

//go:build gitlab

package gitlab_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeCertificates makes a certificate authority and a certificate for GitLab
// under dir/ssl, and returns the authority's certificate as a pool the host side
// of the test trusts. The files are gitlab.crt (the certificate and the
// authority), gitlab.key and ca.pem. Nothing outlives the test directory.
func writeCertificates(t *testing.T, dir string) *x509.CertPool {
	t.Helper()
	ssl := filepath.Join(dir, "ssl")
	if err := os.MkdirAll(ssl, 0o750); err != nil {
		t.Fatalf("create %s: %v", ssl, err)
	}
	now := time.Now()

	caKey := newKey(t)
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "release-me test authority"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create the authority certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse the authority certificate: %v", err)
	}

	leafKey := newKey(t)
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "gitlab"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"gitlab", "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create the GitLab certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatalf("encode the GitLab key: %v", err)
	}

	caPEM := pemBlock("CERTIFICATE", caDER)
	chain := append(pemBlock("CERTIFICATE", leafDER), caPEM...)
	// World readable on purpose: the files are mounted into containers whose users
	// differ from the one running the test, and they only protect a throwaway instance.
	writeFile(t, filepath.Join(ssl, "gitlab.crt"), chain, 0o644)
	writeFile(t, filepath.Join(ssl, "gitlab.key"), pemBlock("PRIVATE KEY", keyDER), 0o644)
	writeFile(t, filepath.Join(ssl, "ca.pem"), caPEM, 0o644)

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return pool
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	return key
}

func pemBlock(kind string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
}

func writeFile(t *testing.T, path string, content []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
