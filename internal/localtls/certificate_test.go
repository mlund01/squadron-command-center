package localtls

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestCertificatePersistsAndIsTrustedOnlyAsLocalLeaf(t *testing.T) {
	dir := t.TempDir()
	first, firstPEM, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, secondPEM, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Certificate[0], second.Certificate[0]) || firstPEM != secondPEM {
		t.Fatal("local certificate changed across restart")
	}
	block, _ := pem.Decode([]byte(firstPEM))
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil || leaf.IsCA {
		t.Fatalf("local TLS identity must be a leaf certificate: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "localhost"}); err != nil {
		t.Fatalf("pinned leaf did not verify: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "remote.example"}); err == nil {
		t.Fatal("pinned leaf was valid for a different host")
	}
	info, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private key permissions: %v %v", info, err)
	}
	if err := os.Chmod(filepath.Join(dir, keyFile), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreate(dir); err == nil {
		t.Fatal("accepted a world-readable local TLS private key")
	}
}
