package workeraccess

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"commander/internal/controlplane"
	"github.com/go-jose/go-jose/v4"
)

type EnrollmentStore interface {
	RedeemWorkerInvitation(context.Context, string, string, jose.JSONWebKey) (controlplane.WorkerIdentity, error)
}

// RegisterRoutes exposes the two machine-only endpoints. Enrollment is gated
// by the short-lived invitation; token exchange requires a registered key.
func (s *Service) RegisterRoutes(mux *http.ServeMux, store EnrollmentStore) {
	mux.HandleFunc("POST /internal/worker/enroll", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var input struct {
			Secret                    string          `json:"enrollmentSecret"`
			RequestID                 string          `json:"requestId"`
			PublicJWK                 jose.JSONWebKey `json:"publicJwk"`
			SupportedProtocolVersions []int           `json:"supportedProtocolVersions"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&input) != nil {
			writeWorkerError(w, http.StatusBadRequest, "invalid_enrollment_request")
			return
		}
		versionSupported := false
		for _, version := range input.SupportedProtocolVersions {
			if version == 1 {
				versionSupported = true
				break
			}
		}
		if !versionSupported {
			writeWorkerError(w, http.StatusUnprocessableEntity, "unsupported_protocol_version")
			return
		}
		identity, err := store.RedeemWorkerInvitation(r.Context(), input.Secret, input.RequestID, input.PublicJWK)
		if err != nil {
			switch {
			case errors.Is(err, controlplane.ErrExpiredWorkerInvitation):
				writeWorkerError(w, http.StatusGone, "enrollment_expired")
			case errors.Is(err, controlplane.ErrUsedWorkerInvitation):
				writeWorkerError(w, http.StatusConflict, "enrollment_used")
			case errors.Is(err, controlplane.ErrWorkerAlreadyProvisioned):
				writeWorkerError(w, http.StatusConflict, "worker_slot_occupied")
			case errors.Is(err, controlplane.ErrInvalidWorkerInvitation):
				writeWorkerError(w, http.StatusUnauthorized, "invalid_enrollment_invitation")
			default:
				writeWorkerError(w, http.StatusServiceUnavailable, "enrollment_unavailable")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"workerId": identity.ID, "workspaceId": identity.WorkspaceID, "selectedProtocolVersion": 1})
	})
	mux.HandleFunc("POST /internal/worker/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		if r.ParseForm() != nil || r.PostForm.Get("grant_type") != "client_credentials" ||
			r.PostForm.Get("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" ||
			r.PostForm.Get("client_id") == "" || r.PostForm.Get("client_assertion") == "" {
			writeWorkerError(w, http.StatusBadRequest, "invalid_token_request")
			return
		}
		token, err := s.Exchange(r.Context(), r.PostForm.Get("client_id"), r.PostForm.Get("client_assertion"), r.Header.Get("DPoP"), time.Now().UTC())
		if err != nil {
			switch {
			case errors.Is(err, controlplane.ErrRevokedWorker):
				writeWorkerError(w, http.StatusForbidden, "worker_revoked")
			case errors.Is(err, controlplane.ErrReplayedWorkerProof):
				writeWorkerError(w, http.StatusUnauthorized, "replayed_worker_proof")
			default:
				writeWorkerError(w, http.StatusUnauthorized, "invalid_worker_proof")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"access_token": token, "token_type": "DPoP", "expires_in": int(TokenLifetime.Seconds())})
	})
}

func writeWorkerError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
