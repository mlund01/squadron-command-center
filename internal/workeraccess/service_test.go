package workeraccess

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"commander/internal/controlplane"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

type identityStore struct {
	mu       sync.Mutex
	identity controlplane.WorkerIdentity
	seen     map[string]bool
}

func (s *identityStore) WorkerIdentity(_ context.Context, id string) (controlplane.WorkerIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != s.identity.ID {
		return controlplane.WorkerIdentity{}, controlplane.ErrWorkerNotFound
	}
	return s.identity, nil
}
func (s *identityStore) ReserveWorkerProof(_ context.Context, workerID, kind, id string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := workerID + "/" + kind + "/" + id
	if s.seen[key] {
		return controlplane.ErrReplayedWorkerProof
	}
	s.seen[key] = true
	return nil
}

func TestWorkerProofFlowAndRevocation(t *testing.T) {
	now := time.Now().UTC()
	key, err := workeridentity.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := workeridentity.PublicJWK(key)
	if err != nil {
		t.Fatal(err)
	}
	thumbprint, err := workeridentity.Thumbprint(public)
	if err != nil {
		t.Fatal(err)
	}
	store := &identityStore{identity: controlplane.WorkerIdentity{ID: "worker-1", WorkspaceID: "workspace-1", PublicJWK: public, Status: "pending"}, seen: map[string]bool{}}
	service, err := NewService(store, []byte("01234567890123456789012345678901"), "https://command.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewService(store, []byte("01234567890123456789012345678901"), "http://command.example.com"); err == nil {
		t.Fatal("plaintext worker service accepted")
	}
	if _, err := NewService(store, []byte("01234567890123456789012345678901"), "http://command.example.com", true); err == nil {
		t.Fatal("remote plaintext worker service accepted with local override")
	}
	if _, err := NewService(store, []byte("01234567890123456789012345678901"), "http://localhost:8080", true); err != nil {
		t.Fatalf("explicit local worker override rejected: %v", err)
	}
	endpoint := "https://command.example.com/internal/worker/token"
	assertion, err := workeridentity.SignClientAssertion(key, "worker-1", endpoint, now)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := workeridentity.SignDPoPProof(key, http.MethodPost, endpoint, "", now)
	if err != nil {
		t.Fatal(err)
	}
	token, err := service.Exchange(context.Background(), "worker-1", assertion, proof, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Exchange(context.Background(), "worker-1", assertion, proof, now); !errors.Is(err, controlplane.ErrReplayedWorkerProof) {
		t.Fatalf("replayed exchange: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "https://command.example.com/ws", nil)
	request.Header.Set("Authorization", "DPoP "+token)
	resourceProof, err := workeridentity.SignDPoPProof(key, http.MethodGet, "https://command.example.com/ws", token, now)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("DPoP", resourceProof)
	workspace, err := service.Authenticate(request)
	if err != nil || workspace != "workspace-1" {
		t.Fatalf("authenticate: workspace=%q error=%v", workspace, err)
	}
	if _, err := service.Authenticate(request); !errors.Is(err, controlplane.ErrReplayedWorkerProof) {
		t.Fatalf("replayed resource proof: %v", err)
	}
	if _, err := service.issuer.Verify(token, now.Add(6*time.Minute)); err == nil {
		t.Fatal("expired access token accepted")
	}
	wrongWorkspaceToken, err := service.issuer.Issue("worker-1", "workspace-2", thumbprint, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	wrongWorkspaceProof, err := workeridentity.SignDPoPProof(key, http.MethodGet, "https://command.example.com/ws", wrongWorkspaceToken, now)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "DPoP "+wrongWorkspaceToken)
	request.Header.Set("DPoP", wrongWorkspaceProof)
	if _, err := service.Authenticate(request); err == nil {
		t.Fatal("token for a different workspace accepted")
	}
	request.Header.Set("Authorization", "DPoP "+token)
	store.mu.Lock()
	store.identity.Status = "revoked"
	store.identity.Epoch++
	store.mu.Unlock()
	newProof, _ := workeridentity.SignDPoPProof(key, http.MethodGet, "https://command.example.com/ws", token, now)
	request.Header.Set("DPoP", newProof)
	if _, err := service.Authenticate(request); err == nil {
		t.Fatal("revoked worker accepted")
	}
}
