package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"commander/internal/controlplane"
	"commander/internal/hub"
	"github.com/mlund01/squadron-wire/v2/protocol"
)

type workerMCPTestStore struct {
	identity         controlplane.MCPIdentity
	resource         string
	loadErr          error
	denied           bool
	grant            string
	connection       string
	credential       controlplane.MCPConnectionCredential
	material         controlplane.MCPSecretMaterial
	releaseWorkspace string
	releaseGrant     string
}

func (s *workerMCPTestStore) ReleaseCompletedMissionMCPExecutionGrant(_ context.Context, workspaceID, token string) (bool, error) {
	s.releaseWorkspace, s.releaseGrant = workspaceID, token
	return workspaceID == mcpTestWorkspaceID && token == s.grant, nil
}

func (s *workerMCPTestStore) VerifyMCPExecutionGrant(_ context.Context, _ string, _ controlplane.MCPIdentity, token, connection string) (bool, error) {
	return token != "" && token == s.grant && (s.connection == "" || connection == s.connection), nil
}

func (s *workerMCPTestStore) CanUseMCPExecutionIdentity(_ context.Context, _ string, _ controlplane.MCPIdentity) (bool, error) {
	return !s.denied, nil
}

func (s *workerMCPTestStore) LoadActiveMCPConnectionCredential(_ context.Context, _, _ string, identity controlplane.MCPIdentity, resource string) (controlplane.MCPConnectionCredential, controlplane.MCPSecretMaterial, error) {
	s.identity, s.resource = identity, resource
	return s.credential, s.material, s.loadErr
}

func TestWorkerMCPRejectsUnauthorizedIdentityBeforeCredentialLookup(t *testing.T) {
	store := &workerMCPTestStore{grant: "authorized-grant"}
	h := hub.New(false)
	h.GetRegistry().Register(protocol.RegisterPayload{InstanceName: "worker", Config: protocol.InstanceConfig{
		Plugins: []protocol.PluginInfo{{Kind: "mcp", Name: "linear", Path: "https://mcp.example/mcp"}},
	}}, mcpTestWorkspaceID)
	request := httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/token", strings.NewReader(`{"connectionName":"linear","runAs":"user:other"}`))
	request.Header.Set("Authorization", "Bearer worker-token")
	response := httptest.NewRecorder()
	handleWorkerMCPAuthorized(response, request, h, store, "token", mcpTestWorkspaceID)
	if response.Code != http.StatusBadRequest || store.resource != "" {
		t.Fatalf("invalid identity: status=%d lookup=%q", response.Code, store.resource)
	}
	request = httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/token", strings.NewReader(`{"connectionName":"linear","runAs":"user:`+mcpTestUserID+`"}`))
	response = httptest.NewRecorder()
	handleWorkerMCP(response, request, h, store, "token", nil)
	if response.Code != http.StatusServiceUnavailable || store.resource != "" {
		t.Fatalf("missing worker verifier: status=%d lookup=%q", response.Code, store.resource)
	}
}

func TestWorkerMCPUsesConfiguredURLAndSelectedIdentity(t *testing.T) {
	store := &workerMCPTestStore{loadErr: controlplane.ErrMCPCredentialNeedsAction, grant: "authorized-grant"}
	h := hub.New(false)
	h.GetRegistry().Register(protocol.RegisterPayload{InstanceName: "worker", Config: protocol.InstanceConfig{
		Plugins: []protocol.PluginInfo{{Kind: "mcp", Name: "linear", Path: "https://mcp.example/mcp"}},
	}}, mcpTestWorkspaceID)
	request := httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/token", strings.NewReader(`{"connectionName":"linear","runAs":"service_principal:`+mcpTestPrincipalID+`","executionGrant":"authorized-grant"}`))
	request.Header.Set("Authorization", "Bearer worker-token")
	response := httptest.NewRecorder()
	handleWorkerMCPAuthorized(response, request, h, store, "token", mcpTestWorkspaceID)
	var result map[string]any
	_ = json.Unmarshal(response.Body.Bytes(), &result)
	if response.Code != http.StatusPreconditionRequired || store.identity != (controlplane.MCPIdentity{Kind: "service_principal", ID: mcpTestPrincipalID}) || store.resource != "https://mcp.example/mcp" || result["accessToken"] != nil {
		t.Fatalf("scoped credential lookup: status=%d identity=%#v resource=%q response=%#v", response.Code, store.identity, store.resource, result)
	}
}

func TestWorkerMCPRejectsDisabledIdentityBeforeCredentialLookup(t *testing.T) {
	store := &workerMCPTestStore{denied: true, grant: "authorized-grant"}
	h := hub.New(false)
	request := httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/token", strings.NewReader(`{"connectionName":"linear","runAs":"service_principal:`+mcpTestPrincipalID+`","executionGrant":"authorized-grant"}`))
	request.Header.Set("Authorization", "Bearer worker-token")
	response := httptest.NewRecorder()
	handleWorkerMCPAuthorized(response, request, h, store, "token", mcpTestWorkspaceID)
	if response.Code != http.StatusForbidden || store.resource != "" {
		t.Fatalf("disabled identity: status=%d lookup=%q", response.Code, store.resource)
	}
}

func TestWorkerMCPRequiresExecutionGrant(t *testing.T) {
	store := &workerMCPTestStore{grant: "authorized-grant"}
	h := hub.New(false)
	request := httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/token", strings.NewReader(`{"connectionName":"linear","runAs":"user:`+mcpTestUserID+`"}`))
	request.Header.Set("Authorization", "Bearer worker-token")
	response := httptest.NewRecorder()
	handleWorkerMCPAuthorized(response, request, h, store, "token", mcpTestWorkspaceID)
	if response.Code != http.StatusForbidden || store.resource != "" {
		t.Fatalf("missing execution grant: status=%d lookup=%q", response.Code, store.resource)
	}
}

func TestWorkerMCPRejectsConnectionOutsideExecutionGrant(t *testing.T) {
	store := &workerMCPTestStore{grant: "authorized-grant", connection: "linear"}
	h := hub.New(false)
	h.GetRegistry().Register(protocol.RegisterPayload{InstanceName: "worker", Config: protocol.InstanceConfig{
		Plugins: []protocol.PluginInfo{{Kind: "mcp", Name: "github", Path: "https://mcp.example/mcp"}},
	}}, mcpTestWorkspaceID)
	request := httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/token", strings.NewReader(`{"connectionName":"github","runAs":"user:`+mcpTestUserID+`","executionGrant":"authorized-grant"}`))
	request.Header.Set("Authorization", "Bearer worker-token")
	response := httptest.NewRecorder()
	handleWorkerMCPAuthorized(response, request, h, store, "token", mcpTestWorkspaceID)
	if response.Code != http.StatusForbidden || store.resource != "" {
		t.Fatalf("ungranted connection: status=%d lookup=%q", response.Code, store.resource)
	}
}

func TestWorkerMCPReturnsOnlyOAuthAccessTokenAndNeverStaticKey(t *testing.T) {
	h := hub.New(false)
	h.GetRegistry().Register(protocol.RegisterPayload{InstanceName: "worker", Config: protocol.InstanceConfig{
		Plugins: []protocol.PluginInfo{{Kind: "mcp", Name: "linear", Path: "https://mcp.example/mcp"}},
	}}, mcpTestWorkspaceID)
	for _, test := range []struct {
		name      string
		method    string
		material  controlplane.MCPSecretMaterial
		wantToken string
		forbidden []string
	}{
		{name: "oauth", method: "authorization_code", material: controlplane.MCPSecretMaterial{AccessToken: "access-only", RefreshToken: "refresh-secret", ClientSecret: "client-secret"}, wantToken: "access-only", forbidden: []string{"refresh-secret", "client-secret"}},
		{name: "static header", method: "static_header", material: controlplane.MCPSecretMaterial{StaticHeaderName: "X-API-Key", StaticHeaderValue: "static-secret"}, forbidden: []string{"static-secret", "X-API-Key"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &workerMCPTestStore{grant: "authorized-grant", connection: "linear", credential: controlplane.MCPConnectionCredential{Method: test.method}, material: test.material}
			request := httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/token", strings.NewReader(`{"connectionName":"linear","runAs":"user:`+mcpTestUserID+`","executionGrant":"authorized-grant"}`))
			request.Header.Set("Authorization", "Bearer worker-token")
			response := httptest.NewRecorder()
			handleWorkerMCPAuthorized(response, request, h, store, "token", mcpTestWorkspaceID)
			if response.Code != http.StatusOK {
				t.Fatalf("token status = %d: %s", response.Code, response.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body["method"] != test.method || body["accessToken"] != test.wantToken {
				t.Fatalf("unexpected authorization response: %v, %v", body, err)
			}
			for _, secret := range test.forbidden {
				if strings.Contains(response.Body.String(), secret) {
					t.Fatal("response exposed private credential material")
				}
			}
		})
	}
}

func TestWorkerMCPReleaseScopesCompletedGrantToAuthenticatedWorkspace(t *testing.T) {
	store := &workerMCPTestStore{grant: "authorized-grant"}
	h := hub.New(false)
	request := httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/release", strings.NewReader(`{"executionGrant":"authorized-grant"}`))
	request.Header.Set("Authorization", "Bearer worker-token")
	response := httptest.NewRecorder()
	handleWorkerMCPAuthorized(response, request, h, store, "release", mcpTestWorkspaceID)
	if response.Code != http.StatusOK || store.releaseWorkspace != mcpTestWorkspaceID || store.releaseGrant != "authorized-grant" || !strings.Contains(response.Body.String(), `"released":true`) {
		t.Fatalf("release: status=%d workspace=%q grant=%q response=%s", response.Code, store.releaseWorkspace, store.releaseGrant, response.Body.String())
	}

	store.releaseWorkspace, store.releaseGrant = "", ""
	request = httptest.NewRequest(http.MethodPost, "/internal/worker/mcp/release", strings.NewReader(`{"executionGrant":"authorized-grant"}`))
	response = httptest.NewRecorder()
	handleWorkerMCP(response, request, h, store, "release", nil)
	if response.Code != http.StatusServiceUnavailable || store.releaseWorkspace != "" {
		t.Fatalf("unauthenticated worker released a grant: status=%d workspace=%q", response.Code, store.releaseWorkspace)
	}
}
