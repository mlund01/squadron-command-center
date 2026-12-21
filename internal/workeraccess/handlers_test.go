package workeraccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"commander/internal/controlplane"
	"github.com/go-jose/go-jose/v4"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

type enrollmentErrorStore struct{ err error }

func (s enrollmentErrorStore) RedeemWorkerInvitation(context.Context, string, string, jose.JSONWebKey) (controlplane.WorkerIdentity, error) {
	return controlplane.WorkerIdentity{}, s.err
}

func TestEnrollmentErrorsHaveStableCodes(t *testing.T) {
	key, err := workeridentity.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := workeridentity.PublicJWK(key)
	if err != nil {
		t.Fatal(err)
	}
	requestBody, err := json.Marshal(map[string]any{"enrollmentSecret": "secret", "requestId": "request", "publicJwk": public, "supportedProtocolVersions": []int{1}})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"expired", controlplane.ErrExpiredWorkerInvitation, http.StatusGone, "enrollment_expired"},
		{"used", controlplane.ErrUsedWorkerInvitation, http.StatusConflict, "enrollment_used"},
		{"occupied", controlplane.ErrWorkerAlreadyProvisioned, http.StatusConflict, "worker_slot_occupied"},
		{"invalid", controlplane.ErrInvalidWorkerInvitation, http.StatusUnauthorized, "invalid_enrollment_invitation"},
		{"unexpected", errors.New("database down"), http.StatusServiceUnavailable, "enrollment_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mux := http.NewServeMux()
			var service *Service
			service.RegisterRoutes(mux, enrollmentErrorStore{err: test.err})
			request := httptest.NewRequest(http.MethodPost, "/internal/worker/enroll", bytes.NewReader(requestBody))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status %d, want %d", response.Code, test.status)
			}
			var payload struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Error != test.code {
				t.Fatalf("response %q, error %v", response.Body.String(), err)
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("missing no-store header")
			}
		})
	}
}
