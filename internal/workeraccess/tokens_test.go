package workeraccess

import (
	"strings"
	"testing"
	"time"
)

func TestWorkerTokenBoundToDeploymentAndExpiry(t *testing.T) {
	key := []byte(strings.Repeat("x", 32))
	issuer, err := NewIssuer(key, "https://cc.example")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	raw, err := issuer.Issue("worker-1", "workspace-1", "key-thumbprint", 3, now)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := issuer.Verify(raw, now)
	if err != nil || claims.Subject != "worker-1" || claims.WorkspaceID != "workspace-1" ||
		claims.Epoch != 3 || claims.Confirmation.KeyThumbprint != "key-thumbprint" {
		t.Fatalf("verified claims = %#v, err = %v", claims, err)
	}
	if _, err := issuer.Verify(raw, now.Add(6*time.Minute)); err == nil {
		t.Fatal("accepted expired worker token")
	}
	other, err := NewIssuer(key, "https://other.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Verify(raw, now); err == nil {
		t.Fatal("accepted token for another deployment")
	}
}
