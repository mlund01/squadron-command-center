package api

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"strings"

	"commander/internal/controlplane"
	"commander/internal/executionauth"
	"commander/internal/hub"
	"github.com/mlund01/squadron-wire/v2/protocol"
)

// A dedicated protocol message prevents older runners from silently treating
// authoring as an operational chat. Owner is supplied by the server, never UI.
type agentConversationRequest struct {
	Operation      string `json:"operation"`
	Owner          string `json:"owner"`
	AgentName      string `json:"agentName"`
	Mission        string `json:"mission,omitempty"`
	Purpose        string `json:"purpose"`
	Mode           string `json:"mode"`
	SessionID      string `json:"sessionId,omitempty"`
	Content        string `json:"content,omitempty"`
	RunAs          string `json:"runAs,omitempty"`
	ExecutionGrant string `json:"executionGrant,omitempty"`
}

type agentRunAsStore interface {
	ListWorkspaceConnectionIdentities(context.Context, controlplane.User, string) ([]controlplane.MissionRunIdentity, error)
}

func handleAgentConversation(h *hub.Hub, store WorkspaceStore, operation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentControlPlaneUser(w, r, store)
		if !ok {
			return
		}
		instance := h.GetRegistry().GetInstanceByWorkspaceID(r.PathValue("id"))
		if instance == nil || !instance.Connected {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Connect the workspace runner to continue."})
			return
		}
		var body agentConversationRequest
		if r.Method == http.MethodPost {
			mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mediaType != "application/json" {
				writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "A JSON request is required."})
				return
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid conversation request."})
				return
			}
		} else {
			body.Mission, body.Purpose, body.Mode = r.URL.Query().Get("mission"), r.URL.Query().Get("purpose"), r.URL.Query().Get("mode")
		}
		body.Operation, body.Owner, body.AgentName = operation, user.ID, r.PathValue("name")
		// Execution grants are issued by Command Center, never supplied by a browser.
		body.ExecutionGrant = ""
		if operation == "send" && body.SessionID == "" && body.Purpose == "session" {
			if body.RunAs == "" {
				body.RunAs = "user:" + user.ID
			} else {
				identity, valid := workerMCPIdentity(body.RunAs)
				if !valid {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid Run as identity."})
					return
				}
				if identity.Kind == "user" && identity.ID != user.ID {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": "Run as identity is unavailable."})
					return
				}
				if identity.Kind == "service_principal" {
					identityStore, ok := store.(agentRunAsStore)
					if !ok {
						writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Run as identities are unavailable."})
						return
					}
					allowed, err := identityStore.ListWorkspaceConnectionIdentities(r.Context(), user, r.PathValue("id"))
					if err != nil {
						writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Run as identities are unavailable."})
						return
					}
					if !containsConnectionIdentity(allowed, identity) {
						writeJSON(w, http.StatusForbidden, map[string]string{"error": "Run as identity is unavailable."})
						return
					}
				}
			}
		} else {
			// Continuation uses the run-as identity saved when the session was
			// created. A browser cannot switch an existing session's identity.
			body.RunAs = ""
			body.ExecutionGrant = ""
		}
		if body.Mission != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Managed agents are not scoped to missions."})
			return
		}
		if operation != "send" && operation != "list" {
			body.SessionID = r.PathValue("sessionId")
		}
		messageType := protocol.MessageType("agent_conversation")
		expectedType := protocol.MessageType("agent_conversation_result")
		if operation == "definition" {
			messageType, expectedType = "get_agent_definition", "agent_definition_result"
		} else if (body.Purpose != "authoring" && body.Purpose != "session") || (body.Mode != "interactive" && body.Mode != "task") || (body.Purpose == "authoring" && body.Mode != "interactive") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid conversation purpose or mode."})
			return
		}
		if operation == "send" && (strings.TrimSpace(body.Content) == "" || len(body.Content) > 64<<10) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Message must be between 1 and 65536 bytes."})
			return
		}
		var grantStore mcpExecutionGrantIssuer
		grantStarted := false
		if operation == "send" && body.SessionID == "" && body.Purpose == "session" {
			grantStore, _ = store.(mcpExecutionGrantIssuer)
			if grantStore != nil {
				identity, valid := workerMCPIdentity(body.RunAs)
				if !valid {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid Run as identity."})
					return
				}
				connections := executionauth.AgentMCPConnections(instance.Config, body.AgentName)
				grant, err := grantStore.IssueMCPExecutionGrant(r.Context(), r.PathValue("id"), identity, "agent_session", connections)
				if err != nil {
					writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Execution authorization unavailable."})
					return
				}
				body.ExecutionGrant = grant
				defer func() {
					if !grantStarted {
						_ = grantStore.RevokeMCPExecutionGrant(r.Context(), grant)
					}
				}()
			}
		}
		req, err := protocol.NewRequest(messageType, body)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Unable to create request."})
			return
		}
		resp, err := h.SendRequest(instance.ID, req, proxyTimeout)
		if err != nil {
			writeJSON(w, http.StatusGatewayTimeout, map[string]string{"error": "The runner did not respond. Check its connection and version."})
			return
		}
		if resp.Type == protocol.TypeError {
			var failure protocol.ErrorPayload
			if protocol.DecodePayload(resp, &failure) != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Invalid runner response."})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": failure.Message})
			return
		}
		if resp.Type != expectedType {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Update Squadron to use agent conversations."})
			return
		}
		var result map[string]any
		if protocol.DecodePayload(resp, &result) != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Invalid runner response."})
			return
		}
		if grantStore != nil {
			if sessionID, ok := result["sessionId"].(string); ok && sessionID != "" {
				grantStarted = true
				_ = grantStore.BindMCPExecutionGrant(r.Context(), body.ExecutionGrant, sessionID)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, result)
	}
}
