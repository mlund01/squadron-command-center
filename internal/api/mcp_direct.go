package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"commander/internal/auth"
	"commander/internal/controlplane"
	"commander/internal/mcpauth"
	"errors"
	"github.com/mark3labs/mcp-go/client/transport"
)

type mcpDirectInput struct {
	Method       string `json:"method"`
	HeaderName   string `json:"headerName"`
	HeaderValue  string `json:"headerValue"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	Scopes       string `json:"scopes"`
}

var mcpStaticHeaderPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,127}$`)

func safeMCPStaticHeader(name string) bool {
	if !mcpStaticHeaderPattern.MatchString(name) {
		return false
	}
	lower := strings.ToLower(name)
	return lower == "authorization" || lower == "api-key" || strings.HasPrefix(lower, "x-")
}

func configuredPublicMCPResource(w http.ResponseWriter, r *http.Request, h mcpOAuthRegistry) (string, bool) {
	instance := h.GetRegistry().GetInstanceByWorkspaceID(r.PathValue("workspaceId"))
	if instance == nil || !instance.ConfigReady {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace connector configuration is unavailable"})
		return "", false
	}
	for _, connector := range instance.Config.Plugins {
		if connector.Kind == "mcp" && connector.Name == r.PathValue("connectionName") && mcpauth.PublicHTTPS(connector.Path) {
			return connector.Path, true
		}
	}
	writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "this connector requires a public HTTPS MCP endpoint"})
	return "", false
}

// handleMCPDirectConnect supports credentials that do not use a browser OAuth
// callback. Both methods are verified against the configured public endpoint
// before encrypted replacement. Credentials never appear in API responses.
func handleMCPDirectConnect(h mcpOAuthRegistry, store mcpOAuthStore, publicURL string, client *http.Client, listTools mcpToolLister, principal bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !sameOrigin(r.Header.Get("Origin"), publicURL) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "authorization must start from Command Center"})
			return
		}
		if session := auth.SessionFromContext(r.Context()); session == nil || session.Kind == "service_principal" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "a user session is required"})
			return
		}
		actor, ok := currentControlPlaneUser(w, r, store)
		if !ok {
			return
		}
		identity, ok := authorizedMCPIdentity(w, r, store, actor, principal)
		if !ok {
			return
		}
		resourceURI, ok := configuredPublicMCPResource(w, r, h)
		if !ok {
			return
		}
		var input mcpDirectInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&input); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid authorization request"})
			return
		}
		value := controlplane.NewMCPConnectionCredential{Method: input.Method, ResourceURI: resourceURI}
		headers := map[string]string{}
		switch input.Method {
		case "static_header":
			input.HeaderName = strings.TrimSpace(input.HeaderName)
			if !safeMCPStaticHeader(input.HeaderName) || input.HeaderValue == "" || len(input.HeaderValue) > 4096 || strings.ContainsAny(input.HeaderValue, "\r\n") {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid API key header"})
				return
			}
			value.Material = controlplane.MCPSecretMaterial{StaticHeaderName: input.HeaderName, StaticHeaderValue: input.HeaderValue}
			headers[input.HeaderName] = input.HeaderValue
		case "client_credentials":
			input.ClientID = strings.TrimSpace(input.ClientID)
			if identity.Kind != "service_principal" || input.ClientID == "" || input.ClientSecret == "" || len(input.ClientID) > 2048 || len(input.ClientSecret) > 4096 || len(input.Scopes) > 4096 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "client credentials require a service principal and registered client"})
				return
			}
			discovery, ok := discoverMCPAuthorization(w, r, h, client)
			if !ok {
				return
			}
			scopes := strings.Fields(input.Scopes)
			token, err := mcpauth.ClientCredentialsToken(r.Context(), client, discovery.Server.TokenEndpoint, discovery.ResourceURI, input.ClientID, input.ClientSecret, scopes)
			if err != nil {
				writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "client credentials were rejected by the provider"})
				return
			}
			value.ResourceURI, value.Issuer, value.Scopes, value.AccessExpiresAt = discovery.ResourceURI, discovery.Server.Issuer, token.Scopes, token.ExpiresAt
			if len(value.Scopes) == 0 {
				value.Scopes = scopes
			}
			value.Material = controlplane.MCPSecretMaterial{AccessToken: token.AccessToken, TokenType: token.TokenType, ClientID: input.ClientID, ClientSecret: input.ClientSecret}
			headers["Authorization"] = "Bearer " + token.AccessToken
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported authorization method"})
			return
		}
		if _, err := listTools(r.Context(), resourceURI, headers); err != nil {
			message := "connection verification failed; check the credential and server"
			if errors.Is(err, transport.ErrUnauthorized) {
				message = "the provider rejected this credential"
			}
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": message})
			return
		}
		if _, err := store.ReplaceMCPConnectionCredential(r.Context(), r.PathValue("workspaceId"), r.PathValue("connectionName"), identity, actor.ID, value); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unable to store connector authorization"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "connected"})
	}
}
