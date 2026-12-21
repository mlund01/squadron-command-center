package workeraccess

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"commander/internal/controlplane"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

type IdentityStore interface {
	WorkerIdentity(context.Context, string) (controlplane.WorkerIdentity, error)
	ReserveWorkerProof(context.Context, string, string, string, time.Time) error
}

type Service struct {
	store     IdentityStore
	issuer    *Issuer
	publicURL string
}

func NewService(store IdentityStore, masterKey []byte, publicURL string, allowInsecureLocal ...bool) (*Service, error) {
	publicURL = strings.TrimRight(publicURL, "/")
	u, parseErr := url.Parse(publicURL)
	local := parseErr == nil && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
	if !strings.HasPrefix(publicURL, "https://") && !(len(allowInsecureLocal) > 0 && allowInsecureLocal[0] && local) {
		return nil, errors.New("worker access requires an HTTPS public URL")
	}
	issuer, err := NewIssuer(masterKey, publicURL)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, issuer: issuer, publicURL: publicURL}, nil
}

func (s *Service) Exchange(ctx context.Context, workerID, assertion, proof string, now time.Time) (string, error) {
	if s == nil {
		return "", errors.New("worker access unavailable")
	}
	identity, err := s.store.WorkerIdentity(ctx, workerID)
	if err != nil {
		return "", errors.New("worker identity unavailable")
	}
	key, err := workeridentity.ParsePublicJWK(identity.PublicJWK)
	if err != nil {
		return "", err
	}
	thumbprint, err := workeridentity.Thumbprint(identity.PublicJWK)
	if err != nil {
		return "", err
	}
	endpoint := s.publicURL + "/internal/worker/token"
	assertionID, err := workeridentity.VerifyClientAssertion(assertion, workerID, endpoint, key, now)
	if err != nil {
		return "", err
	}
	proofID, err := workeridentity.VerifyDPoPProof(proof, http.MethodPost, endpoint, "", thumbprint, now)
	if err != nil {
		return "", err
	}
	if identity.Status == "revoked" {
		return "", controlplane.ErrRevokedWorker
	}
	if err := s.store.ReserveWorkerProof(ctx, workerID, "assertion", assertionID, now.Add(workeridentity.AssertionLifetime)); err != nil {
		return "", err
	}
	if err := s.store.ReserveWorkerProof(ctx, workerID, "dpop", proofID, now.Add(workeridentity.ProofLifetime)); err != nil {
		return "", err
	}
	return s.issuer.Issue(workerID, identity.WorkspaceID, thumbprint, identity.Epoch, now)
}

// Authenticate validates a short-lived token and a fresh, request-specific
// proof against the registered worker key and current revocation epoch.
func (s *Service) Authenticate(r *http.Request) (string, error) {
	workspaceID, _, _, err := s.AuthenticateIdentity(r)
	return workspaceID, err
}

func (s *Service) AuthenticateIdentity(r *http.Request) (string, string, time.Time, error) {
	if s == nil {
		return "", "", time.Time{}, errors.New("worker access unavailable")
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "DPoP ")
	if !ok || token == "" {
		return "", "", time.Time{}, errors.New("worker access token required")
	}
	now := time.Now().UTC()
	claims, err := s.issuer.Verify(token, now)
	if err != nil {
		return "", "", time.Time{}, err
	}
	identity, err := s.store.WorkerIdentity(r.Context(), claims.Subject)
	if err != nil || identity.Status == "revoked" || identity.WorkspaceID != claims.WorkspaceID || identity.Epoch != claims.Epoch {
		return "", "", time.Time{}, errors.New("worker identity unavailable")
	}
	thumbprint, err := workeridentity.Thumbprint(identity.PublicJWK)
	if err != nil || thumbprint != claims.Confirmation.KeyThumbprint {
		return "", "", time.Time{}, errors.New("worker key mismatch")
	}
	uri := s.publicURL + r.URL.EscapedPath()
	id, err := workeridentity.VerifyDPoPProof(r.Header.Get("DPoP"), r.Method, uri, token, thumbprint, now)
	if err != nil {
		return "", "", time.Time{}, err
	}
	if err := s.store.ReserveWorkerProof(r.Context(), identity.ID, "dpop", id, now.Add(workeridentity.ProofLifetime)); err != nil {
		return "", "", time.Time{}, fmt.Errorf("worker proof replay: %w", err)
	}
	return identity.WorkspaceID, identity.ID, claims.Expiry.Time(), nil
}

func (s *Service) Active(ctx context.Context, workerID, workspaceID string) bool {
	identity, err := s.store.WorkerIdentity(ctx, workerID)
	return err == nil && identity.Status != "revoked" && identity.WorkspaceID == workspaceID
}
