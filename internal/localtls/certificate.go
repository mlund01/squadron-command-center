// Package localtls provides a persistent, self-signed server certificate for
// the optional loopback worker endpoint. It is a leaf certificate, not a CA.
package localtls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	certFile = "worker-server.crt"
	keyFile  = "worker-server.key"
)

// LoadOrCreate returns the same certificate across restarts. The PEM is
// supplied with a one-time enrollment invitation so workers can trust only
// this local endpoint without changing the machine's trust store.
func LoadOrCreate(dir string) (tls.Certificate, string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("create local TLS directory: %w", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("secure local TLS directory: %w", err)
	}
	certPath, keyPath := filepath.Join(dir, certFile), filepath.Join(dir, keyFile)
	certPEM, certErr := os.ReadFile(certPath)
	keyPEM, keyErr := os.ReadFile(keyPath)
	if certErr == nil && keyErr == nil {
		keyInfo, err := os.Stat(keyPath)
		if err != nil || keyInfo.Mode().Perm()&0077 != 0 {
			return tls.Certificate{}, "", errors.New("local TLS private key must be accessible only to its owner")
		}
		certificate, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return tls.Certificate{}, "", fmt.Errorf("load local TLS certificate: %w", err)
		}
		leaf, err := x509.ParseCertificate(certificate.Certificate[0])
		if err != nil || time.Now().Before(leaf.NotBefore) || time.Now().After(leaf.NotAfter) || leaf.VerifyHostname("localhost") != nil {
			return tls.Certificate{}, "", errors.New("local TLS certificate is invalid or expired; replace it and re-enroll the local worker")
		}
		certificate.Leaf = leaf
		return certificate, string(certPEM), nil
	}
	if !errors.Is(certErr, os.ErrNotExist) || !errors.Is(keyErr, os.ErrNotExist) {
		return tls.Certificate{}, "", errors.New("local TLS certificate and key must both exist or both be absent")
	}
	certificate, certPEM, keyPEM, err := generate()
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if err := writeNew(keyPath, keyPEM); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := writeNew(certPath, certPEM); err != nil {
		return tls.Certificate{}, "", err
	}
	return certificate, string(certPEM), nil
}

func generate() (tls.Certificate, []byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Squadron local worker endpoint"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.AddDate(2, 0, 0),
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	certificate.Leaf = template
	return certificate, certPEM, keyPEM, nil
}

func writeNew(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create local TLS file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write local TLS file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close local TLS file: %w", err)
	}
	return nil
}
