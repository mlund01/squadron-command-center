package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"commander/internal/controlplane"
	"commander/internal/mcptools"
)

func directTestRequest(path, body string) *http.Request {
	request := oauthTestRequest(http.MethodPost, path, body)
	request.SetPathValue("workspaceId", mcpTestWorkspaceID)
	request.SetPathValue("connectionName", "linear")
	return request
}

func TestMCPDirectConnectVerifiesAndStoresStaticHeaderWithoutEchoingSecret(t *testing.T) {
	store := &oauthTestStore{actor: controlplane.User{ID: mcpTestUserID}, role: "reader"}
	listed := false
	listTools := func(_ context.Context, resource string, headers map[string]string) ([]mcptools.Tool, error) {
		listed = resource == "https://mcp.example/mcp" && headers["X-API-Key"] == "private-key"
		return []mcptools.Tool{{Name: "list"}}, nil
	}
	response := httptest.NewRecorder()
	handleMCPDirectConnect(testMCPRegistry(), store, "http://localhost:8081", nil, listTools, false)(response,
		directTestRequest("/api/me/mcp-connections/"+mcpTestWorkspaceID+"/linear/connect", `{"method":"static_header","headerName":"X-API-Key","headerValue":"private-key"}`))
	if response.Code != http.StatusOK || !listed || store.saved.Method != "static_header" || store.saved.Material.StaticHeaderValue != "private-key" || strings.Contains(response.Body.String(), "private-key") {
		t.Fatalf("static connection not verified or stored safely: status=%d listed=%t method=%q", response.Code, listed, store.saved.Method)
	}
	response = httptest.NewRecorder()
	handleMCPDirectConnect(testMCPRegistry(), store, "http://localhost:8081", nil, listTools, false)(response,
		directTestRequest("/api/me/mcp-connections/"+mcpTestWorkspaceID+"/linear/connect", `{"method":"static_header","headerName":"Host","headerValue":"private-key"}`))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unsafe header status = %d, want 400", response.Code)
	}
}

func TestMCPDirectConnectVerifiesMachineCredentialForServicePrincipal(t *testing.T) {
	store := &oauthTestStore{
		actor:      controlplane.User{ID: mcpTestUserID, Role: controlplane.RoleAdmin},
		grants:     []controlplane.WorkspaceServicePrincipalGrant{{WorkspaceID: mcpTestWorkspaceID, ServicePrincipalID: mcpTestPrincipalID}},
		principals: []controlplane.ServicePrincipal{{ID: mcpTestPrincipalID, Status: "active"}},
	}
	client := &http.Client{Transport: oauthTestTransport(func(request *http.Request) (*http.Response, error) {
		body := ""
		switch request.URL.String() {
		case "https://mcp.example/.well-known/oauth-protected-resource/mcp":
			body = `{"resource":"https://mcp.example/mcp","authorization_servers":["https://auth.example"]}`
		case "https://auth.example/.well-known/oauth-authorization-server":
			body = `{"issuer":"https://auth.example","authorization_endpoint":"https://auth.example/authorize","token_endpoint":"https://auth.example/token"}`
		case "https://auth.example/token":
			if request.Method != http.MethodPost {
				t.Errorf("token request method = %s", request.Method)
			}
			body = `{"access_token":"machine-access","token_type":"Bearer","expires_in":3600}`
		default:
			t.Errorf("unexpected endpoint %s", request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})}
	listed := false
	listTools := func(_ context.Context, resource string, headers map[string]string) ([]mcptools.Tool, error) {
		listed = resource == "https://mcp.example/mcp" && headers["Authorization"] == "Bearer machine-access"
		return nil, nil
	}
	request := directTestRequest("/api/admin/service-principals/"+mcpTestPrincipalID+"/mcp-connections/"+mcpTestWorkspaceID+"/linear/connect", `{"method":"client_credentials","clientId":"machine-client","clientSecret":"machine-secret"}`)
	request.SetPathValue("id", mcpTestPrincipalID)
	response := httptest.NewRecorder()
	handleMCPDirectConnect(testMCPRegistry(), store, "http://localhost:8081", client, listTools, true)(response, request)
	if response.Code != http.StatusOK || !listed || store.saved.Method != "client_credentials" || store.saved.Material.ClientSecret != "machine-secret" || store.saved.AccessExpiresAt == nil || strings.Contains(response.Body.String(), "machine-") {
		t.Fatalf("machine connection not verified or stored safely: status=%d listed=%t method=%q", response.Code, listed, store.saved.Method)
	}
}
