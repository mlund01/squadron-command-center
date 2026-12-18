package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"commander/internal/controlplane"
)

type connectorAlertTestStore struct {
	userID      string
	listedFor   string
	dismissedBy string
	alerts      []controlplane.ConnectorAuthorizationAlert
}

func (s *connectorAlertTestStore) UserForSubject(_ context.Context, _ string) (controlplane.User, error) {
	return controlplane.User{ID: s.userID}, nil
}

func (s *connectorAlertTestStore) ListConnectorAuthorizationAlerts(_ context.Context, userID string) ([]controlplane.ConnectorAuthorizationAlert, error) {
	s.listedFor = userID
	return s.alerts, nil
}

func (s *connectorAlertTestStore) DismissConnectorAuthorizationAlert(_ context.Context, userID, _ string) error {
	s.dismissedBy = userID
	return nil
}

func TestConnectorAuthorizationAlertsUseAuthenticatedRecipient(t *testing.T) {
	store := &connectorAlertTestStore{userID: mcpTestUserID, alerts: []controlplane.ConnectorAuthorizationAlert{}}
	request := oauthTestRequest(http.MethodGet, "/api/me/connector-alerts", "")
	response := httptest.NewRecorder()
	handleMyConnectorAuthorizationAlerts(store)(response, request)
	if response.Code != http.StatusOK || store.listedFor != mcpTestUserID {
		t.Fatalf("alert list used recipient %q, status %d", store.listedFor, response.Code)
	}
	request = oauthTestRequest(http.MethodDelete, "/api/me/connector-alerts/13aff5a9-3a6b-4a08-8999-f993ef8cfe1b", "")
	request.SetPathValue("alertId", "13aff5a9-3a6b-4a08-8999-f993ef8cfe1b")
	response = httptest.NewRecorder()
	handleDismissMyConnectorAuthorizationAlert(store)(response, request)
	if response.Code != http.StatusNoContent || store.dismissedBy != mcpTestUserID {
		t.Fatalf("alert dismissal used recipient %q, status %d", store.dismissedBy, response.Code)
	}
}
