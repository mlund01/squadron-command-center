package api

import (
	"context"
	"net/http"

	"commander/internal/controlplane"
	"github.com/google/uuid"
)

type connectorAlertAPIStore interface {
	controlPlaneUserStore
	ListConnectorAuthorizationAlerts(context.Context, string) ([]controlplane.ConnectorAuthorizationAlert, error)
	DismissConnectorAuthorizationAlert(context.Context, string, string) error
}

func handleMyConnectorAuthorizationAlerts(store connectorAlertAPIStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentControlPlaneUser(w, r, store)
		if !ok {
			return
		}
		alerts, err := store.ListConnectorAuthorizationAlerts(r.Context(), user.ID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector alerts are unavailable"})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"alerts": alerts})
	}
}

func handleDismissMyConnectorAuthorizationAlert(store connectorAlertAPIStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentControlPlaneUser(w, r, store)
		if !ok {
			return
		}
		if _, err := uuid.Parse(r.PathValue("alertId")); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid alert"})
			return
		}
		if err := store.DismissConnectorAuthorizationAlert(r.Context(), user.ID, r.PathValue("alertId")); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unable to dismiss connector alert"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
