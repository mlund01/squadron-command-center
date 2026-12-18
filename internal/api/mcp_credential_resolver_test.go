package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"commander/internal/controlplane"
)

type refreshTestStore struct {
	credential  controlplane.MCPConnectionCredential
	material    controlplane.MCPSecretMaterial
	claims      int
	finishes    int
	failCode    string
	needsAction bool
}

func (s *refreshTestStore) LoadActiveMCPConnectionCredential(_ context.Context, _, _ string, _ controlplane.MCPIdentity, _ string) (controlplane.MCPConnectionCredential, controlplane.MCPSecretMaterial, error) {
	if s.needsAction {
		return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, controlplane.ErrMCPCredentialNeedsAction
	}
	return s.credential, s.material, nil
}

func (s *refreshTestStore) ClaimMCPRefreshLease(context.Context, controlplane.MCPConnectionCredential, string) (bool, error) {
	s.claims++
	return true, nil
}

func (s *refreshTestStore) FinishMCPRefresh(_ context.Context, _ controlplane.MCPConnectionCredential, _ string, material controlplane.MCPSecretMaterial, expiresAt *time.Time, scopes []string) (bool, error) {
	s.finishes++
	s.material = material
	s.credential.AccessExpiresAt = expiresAt
	s.credential.Scopes = scopes
	return true, nil
}

func (s *refreshTestStore) FailMCPRefresh(_ context.Context, _ controlplane.MCPConnectionCredential, _, code string, needsAction bool) error {
	s.failCode = code
	s.needsAction = needsAction
	return nil
}

type refreshTestTransport func(*http.Request) (*http.Response, error)

func (f refreshTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func refreshTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func newRefreshTestClient(t *testing.T, tokenStatus int, tokenBody string) *http.Client {
	t.Helper()
	return &http.Client{Transport: refreshTestTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case "https://mcp.example/.well-known/oauth-protected-resource/mcp":
			return refreshTestResponse(http.StatusOK, `{"resource":"https://mcp.example/mcp","authorization_servers":["https://auth.example"]}`), nil
		case "https://auth.example/.well-known/oauth-authorization-server":
			return refreshTestResponse(http.StatusOK, `{"issuer":"https://auth.example","authorization_endpoint":"https://auth.example/authorize","token_endpoint":"https://auth.example/token"}`), nil
		case "https://auth.example/token":
			if request.Method != http.MethodPost {
				t.Fatalf("token request method = %s", request.Method)
			}
			body, err := io.ReadAll(request.Body)
			if err != nil || !strings.Contains(string(body), "refresh_token=old-refresh") || !strings.Contains(string(body), "resource=https%3A%2F%2Fmcp.example%2Fmcp") {
				t.Fatalf("unbound refresh request: %s, %v", body, err)
			}
			return refreshTestResponse(tokenStatus, tokenBody), nil
		default:
			t.Fatalf("unexpected MCP request %s", request.URL)
			return nil, nil
		}
	})}
}

func newRefreshTestStore() *refreshTestStore {
	expires := time.Now().Add(-time.Minute)
	return &refreshTestStore{
		credential: controlplane.MCPConnectionCredential{ID: "credential", Method: "authorization_code", ResourceURI: "https://mcp.example/mcp", Issuer: "https://auth.example", AccessExpiresAt: &expires},
		material:   controlplane.MCPSecretMaterial{AccessToken: "old-access", RefreshToken: "old-refresh", ClientID: "client-id"},
	}
}

func TestResolveMCPAuthorizationRotatesBothTokensBeforeUse(t *testing.T) {
	store := newRefreshTestStore()
	client := newRefreshTestClient(t, http.StatusOK, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":3600,"scope":"read"}`)
	_, material, err := resolveMCPAuthorization(context.Background(), store, "workspace", "linear", controlplane.MCPIdentity{Kind: "user", ID: "user"}, "https://mcp.example/mcp", client)
	if err != nil || store.claims != 1 || store.finishes != 1 || store.failCode != "" || material.AccessToken != "new-access" || material.RefreshToken != "new-refresh" || store.credential.AccessExpiresAt == nil || !store.credential.AccessExpiresAt.After(time.Now().Add(45*time.Second)) {
		t.Fatalf("refresh: calls=%d/%d, code=%q, material=%v, expiry=%v, err=%v", store.claims, store.finishes, store.failCode, material, store.credential.AccessExpiresAt, err)
	}
}

func TestResolveMCPAuthorizationRequiresReconnectAfterRevokedRefresh(t *testing.T) {
	store := newRefreshTestStore()
	client := newRefreshTestClient(t, http.StatusBadRequest, `{"error":"invalid_grant","error_description":"private provider detail"}`)
	_, material, err := resolveMCPAuthorization(context.Background(), store, "workspace", "linear", controlplane.MCPIdentity{Kind: "user", ID: "user"}, "https://mcp.example/mcp", client)
	if !errors.Is(err, controlplane.ErrMCPCredentialNeedsAction) || store.failCode != "reauthorization_required" || !store.needsAction || store.finishes != 0 || material.AccessToken != "" || strings.Contains(err.Error(), "private provider detail") {
		t.Fatalf("revoked refresh: code=%q, needsAction=%t, finishes=%d, material=%v, err=%v", store.failCode, store.needsAction, store.finishes, material, err)
	}
}

func TestResolveMCPAuthorizationRejectsMachineTokenWithoutLifetime(t *testing.T) {
	store := newRefreshTestStore()
	store.credential.Method = "client_credentials"
	store.credential.AccessExpiresAt = nil
	store.material.ClientSecret = "client-secret"
	client := &http.Client{Transport: refreshTestTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case "https://mcp.example/.well-known/oauth-protected-resource/mcp":
			return refreshTestResponse(http.StatusOK, `{"resource":"https://mcp.example/mcp","authorization_servers":["https://auth.example"]}`), nil
		case "https://auth.example/.well-known/oauth-authorization-server":
			return refreshTestResponse(http.StatusOK, `{"issuer":"https://auth.example","authorization_endpoint":"https://auth.example/authorize","token_endpoint":"https://auth.example/token"}`), nil
		case "https://auth.example/token":
			return refreshTestResponse(http.StatusOK, `{"access_token":"new-machine-token","token_type":"Bearer"}`), nil
		default:
			t.Fatalf("unexpected request %s", request.URL)
			return nil, nil
		}
	})}
	_, material, err := resolveMCPAuthorization(context.Background(), store, "workspace", "linear", controlplane.MCPIdentity{Kind: "service_principal", ID: "principal"}, "https://mcp.example/mcp", client)
	if !errors.Is(err, controlplane.ErrMCPCredentialNeedsAction) || store.failCode != "reauthorization_required" || store.finishes != 0 || material.AccessToken != "" {
		t.Fatalf("missing machine lifetime: code=%q, finishes=%d, material=%#v, err=%v", store.failCode, store.finishes, material, err)
	}
}

type concurrentRefreshStore struct {
	mu         sync.Mutex
	credential controlplane.MCPConnectionCredential
	material   controlplane.MCPSecretMaterial
	leased     bool
	claims     chan struct{}
	finishes   int
}

func (s *concurrentRefreshStore) LoadActiveMCPConnectionCredential(_ context.Context, _, _ string, _ controlplane.MCPIdentity, _ string) (controlplane.MCPConnectionCredential, controlplane.MCPSecretMaterial, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.credential, s.material, nil
}

func (s *concurrentRefreshStore) ClaimMCPRefreshLease(_ context.Context, credential controlplane.MCPConnectionCredential, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.claims <- struct{}{}:
	default:
	}
	if s.leased || credential.RefreshRevision != s.credential.RefreshRevision {
		return false, nil
	}
	s.leased = true
	return true, nil
}

func (s *concurrentRefreshStore) FinishMCPRefresh(_ context.Context, credential controlplane.MCPConnectionCredential, _ string, material controlplane.MCPSecretMaterial, expiresAt *time.Time, scopes []string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.leased || credential.RefreshRevision != s.credential.RefreshRevision {
		return false, nil
	}
	s.material = material
	s.credential.AccessExpiresAt = expiresAt
	s.credential.Scopes = scopes
	s.credential.RefreshRevision++
	s.finishes++
	s.leased = false
	return true, nil
}

func (s *concurrentRefreshStore) FailMCPRefresh(context.Context, controlplane.MCPConnectionCredential, string, string, bool) error {
	return nil
}

func TestResolveMCPAuthorizationConcurrentCallsShareRotatedCredential(t *testing.T) {
	base := newRefreshTestStore()
	store := &concurrentRefreshStore{credential: base.credential, material: base.material, claims: make(chan struct{}, 4)}
	client := newRefreshTestClient(t, http.StatusOK, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":3600}`)
	original := client.Transport
	tokenStarted := make(chan struct{})
	releaseToken := make(chan struct{})
	client.Transport = refreshTestTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == "https://auth.example/token" {
			close(tokenStarted)
			<-releaseToken
		}
		return original.RoundTrip(request)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	type result struct {
		material controlplane.MCPSecretMaterial
		err      error
	}
	results := make(chan result, 2)
	resolve := func() {
		_, material, err := resolveMCPAuthorization(ctx, store, "workspace", "linear", controlplane.MCPIdentity{Kind: "user", ID: "user"}, "https://mcp.example/mcp", client)
		results <- result{material, err}
	}
	go resolve()
	select {
	case <-tokenStarted:
	case <-ctx.Done():
		t.Fatal("first refresh did not reach token endpoint")
	}
	go resolve()
	select {
	case <-store.claims:
	case <-ctx.Done():
		t.Fatal("first refresh did not claim lease")
	}
	select {
	case <-store.claims:
	case <-ctx.Done():
		t.Fatal("second refresh did not contend for lease")
	}
	close(releaseToken)
	for i := 0; i < 2; i++ {
		select {
		case got := <-results:
			if got.err != nil || got.material.AccessToken != "new-access" || got.material.RefreshToken != "new-refresh" {
				t.Fatalf("concurrent authorization %d: material=%#v err=%v", i, got.material, got.err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent authorization timed out")
		}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.finishes != 1 || store.credential.RefreshRevision != 1 {
		t.Fatalf("refreshes=%d revision=%d", store.finishes, store.credential.RefreshRevision)
	}
}
