package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"commander/internal/controlplane"
	"commander/internal/hub"
	"commander/internal/mcpauth"
	"commander/internal/mcptools"
	"commander/internal/workeraccess"
	"github.com/google/uuid"
)

type workerMCPStore interface {
	mcpCredentialStore
	CanUseMCPExecutionIdentity(context.Context, string, controlplane.MCPIdentity) (bool, error)
	VerifyMCPExecutionGrant(context.Context, string, controlplane.MCPIdentity, string, string) (bool, error)
	ReleaseCompletedMissionMCPExecutionGrant(context.Context, string, string) (bool, error)
}

type workerMCPRequest struct {
	ConnectionName string         `json:"connectionName"`
	RunAs          string         `json:"runAs"`
	ExecutionGrant string         `json:"executionGrant"`
	ToolName       string         `json:"toolName,omitempty"`
	Arguments      map[string]any `json:"arguments,omitempty"`
	ToolUseID      string         `json:"toolUseId,omitempty"`
	IdempotencyKey string         `json:"idempotencyKey,omitempty"`
}

func RegisterWorkerMCPRoutes(mux *http.ServeMux, h *hub.Hub, store workerMCPStore, access *workeraccess.Service) {
	if store == nil || access == nil {
		return
	}
	for _, operation := range []string{"tools", "token", "call", "release"} {
		operation := operation
		mux.HandleFunc("POST /internal/worker/mcp/"+operation, func(w http.ResponseWriter, r *http.Request) {
			handleWorkerMCP(w, r, h, store, operation, access)
		})
	}
}

func handleWorkerMCP(w http.ResponseWriter, r *http.Request, h *hub.Hub, store workerMCPStore, operation string, access *workeraccess.Service) {
	w.Header().Set("Cache-Control", "no-store")
	if access == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "secure worker access unavailable"})
		return
	}
	workspaceID, err := access.Authenticate(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid worker proof"})
		return
	}
	handleWorkerMCPAuthorized(w, r, h, store, operation, workspaceID)
}

func handleWorkerMCPAuthorized(w http.ResponseWriter, r *http.Request, h *hub.Hub, store workerMCPStore, operation, workspaceID string) {
	var input workerMCPRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid MCP request"})
		return
	}
	if operation == "release" {
		released, err := store.ReleaseCompletedMissionMCPExecutionGrant(r.Context(), workspaceID, input.ExecutionGrant)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "execution grant release unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"released": released})
		return
	}
	identity, ok := workerMCPIdentity(input.RunAs)
	if !ok || !mcpOAuthConnectionNamePattern.MatchString(input.ConnectionName) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid MCP execution identity or connection"})
		return
	}
	grantValid, err := store.VerifyMCPExecutionGrant(r.Context(), workspaceID, identity, input.ExecutionGrant, input.ConnectionName)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "execution authorization unavailable"})
		return
	}
	if !grantValid {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "execution authorization unavailable"})
		return
	}
	allowed, err := store.CanUseMCPExecutionIdentity(r.Context(), workspaceID, identity)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "execution identity unavailable"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "execution identity unavailable"})
		return
	}
	instance := h.GetRegistry().GetInstanceByWorkspaceID(workspaceID)
	if instance == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace runner configuration unavailable"})
		return
	}
	connectionURL := ""
	for _, connection := range instance.Config.Plugins {
		if connection.Kind == "mcp" && connection.Name == input.ConnectionName {
			connectionURL = connection.Path
			break
		}
	}
	if !mcpauth.PublicHTTPS(connectionURL) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "connection is not a remote HTTPS MCP server"})
		return
	}
	credential, material, err := resolveMCPAuthorization(r.Context(), store, workspaceID, input.ConnectionName, identity, connectionURL, mcpauth.PublicHTTPClient())
	if errors.Is(err, controlplane.ErrMCPCredentialNotFound) && operation != "call" {
		tools, listErr := mcptools.List(r.Context(), connectionURL, nil)
		if listErr == nil {
			if operation == "tools" {
				writeJSON(w, http.StatusOK, map[string]any{"method": "anonymous", "tools": tools})
			} else {
				writeJSON(w, http.StatusOK, map[string]string{"method": "anonymous", "url": connectionURL})
			}
			return
		}
	}
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, controlplane.ErrMCPCredentialNotFound) || errors.Is(err, controlplane.ErrMCPCredentialNeedsAction) || errors.Is(err, controlplane.ErrMCPConnectionChanged) {
			status = http.StatusPreconditionRequired
		}
		writeJSON(w, status, map[string]string{"error": "connector authorization unavailable"})
		return
	}
	headers := map[string]string{}
	method := credential.Method
	switch method {
	case "authorization_code", "client_credentials":
		if material.AccessToken == "" || (material.TokenType != "" && !strings.EqualFold(material.TokenType, "Bearer")) {
			writeJSON(w, http.StatusPreconditionRequired, map[string]string{"error": "connector authorization unavailable"})
			return
		}
		headers["Authorization"] = "Bearer " + material.AccessToken
	case "static_header":
		if material.StaticHeaderName == "" || material.StaticHeaderValue == "" {
			writeJSON(w, http.StatusPreconditionRequired, map[string]string{"error": "connector authorization unavailable"})
			return
		}
		headers[material.StaticHeaderName] = material.StaticHeaderValue
	default:
		writeJSON(w, http.StatusPreconditionRequired, map[string]string{"error": "connector authorization unavailable"})
		return
	}
	switch operation {
	case "tools":
		tools, err := mcptools.List(r.Context(), connectionURL, headers)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "MCP tool discovery unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"method": method, "tools": tools})
	case "token":
		if method == "static_header" {
			writeJSON(w, http.StatusOK, map[string]string{"method": method})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"method": method, "url": connectionURL, "accessToken": material.AccessToken})
	case "call":
		if method != "static_header" || input.ToolName == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "MCP call proxy requires a static-header connection"})
			return
		}
		metadata := map[string]any{}
		if input.IdempotencyKey != "" {
			metadata["squadron.io/idempotency-key"] = input.IdempotencyKey
			metadata["squadron.io/tool-use-id"] = input.ToolUseID
		}
		result, err := mcptools.Call(r.Context(), connectionURL, headers, input.ToolName, input.Arguments, metadata)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "MCP tool call unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func workerMCPIdentity(runAs string) (controlplane.MCPIdentity, bool) {
	for _, kind := range []string{"user", "service_principal"} {
		if id, ok := strings.CutPrefix(runAs, kind+":"); ok {
			if _, err := uuid.Parse(id); err == nil {
				return controlplane.MCPIdentity{Kind: kind, ID: id}, true
			}
		}
	}
	return controlplane.MCPIdentity{}, false
}
