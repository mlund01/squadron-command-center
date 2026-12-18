package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"commander/internal/controlplane"
	"commander/internal/mcpauth"
	"github.com/google/uuid"
)

type mcpRefreshStore interface {
	ClaimMCPRefreshLease(context.Context, controlplane.MCPConnectionCredential, string) (bool, error)
	FinishMCPRefresh(context.Context, controlplane.MCPConnectionCredential, string, controlplane.MCPSecretMaterial, *time.Time, []string) (bool, error)
	FailMCPRefresh(context.Context, controlplane.MCPConnectionCredential, string, string, bool) error
}

type mcpCredentialStore interface {
	LoadActiveMCPConnectionCredential(context.Context, string, string, controlplane.MCPIdentity, string) (controlplane.MCPConnectionCredential, controlplane.MCPSecretMaterial, error)
}

// resolveMCPAuthorization returns a credential ready for an immediate call.
// Refresh is single-owner across processes and never falls back to a shared
// worker token when the selected identity has no usable authorization.
func resolveMCPAuthorization(ctx context.Context, store mcpCredentialStore, workspaceID, name string, identity controlplane.MCPIdentity, resourceURI string, client *http.Client) (controlplane.MCPConnectionCredential, controlplane.MCPSecretMaterial, error) {
	deadline := time.Now().Add(4 * time.Second)
	for {
		credential, material, err := store.LoadActiveMCPConnectionCredential(ctx, workspaceID, name, identity, resourceURI)
		if err != nil {
			return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, err
		}
		if credential.Method == "static_header" || (credential.AccessExpiresAt == nil && credential.Method != "client_credentials") || (credential.AccessExpiresAt != nil && credential.AccessExpiresAt.After(time.Now().Add(45*time.Second))) {
			return credential, material, nil
		}
		refreshStore, ok := store.(mcpRefreshStore)
		if !ok {
			return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, controlplane.ErrMCPCredentialNeedsAction
		}
		owner := uuid.NewString()
		claimed, err := refreshStore.ClaimMCPRefreshLease(ctx, credential, owner)
		if err != nil {
			return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, err
		}
		if !claimed {
			if time.Now().After(deadline) {
				return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, controlplane.ErrMCPRefreshInProgress
			}
			select {
			case <-ctx.Done():
				return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, ctx.Err()
			case <-time.After(150 * time.Millisecond):
				continue
			}
		}
		if credential.Method != "client_credentials" && material.RefreshToken == "" {
			_ = refreshStore.FailMCPRefresh(ctx, credential, owner, "reauthorization_required", true)
			return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, controlplane.ErrMCPCredentialNeedsAction
		}
		discovery, err := mcpauth.Discover(ctx, client, resourceURI)
		discovered := err == nil
		if err == nil && (discovery.ResourceURI != credential.ResourceURI || discovery.Server.Issuer != credential.Issuer) {
			err = fmt.Errorf("MCP authorization metadata changed")
		}
		var refreshed mcpauth.RefreshedToken
		if err == nil {
			if credential.Method == "client_credentials" {
				refreshed, err = mcpauth.ClientCredentialsToken(ctx, client, discovery.Server.TokenEndpoint, resourceURI, material.ClientID, material.ClientSecret, credential.Scopes)
			} else {
				refreshed, err = mcpauth.RefreshToken(ctx, client, discovery.Server.TokenEndpoint, resourceURI, material.ClientID, material.ClientSecret, material.RefreshToken)
			}
		}
		if err != nil {
			needsAction := errors.Is(err, mcpauth.ErrRefreshRejected) || errors.Is(err, mcpauth.ErrMissingTokenLifetime) || (discovered && discovery.Server.Issuer != credential.Issuer)
			code := "refresh_unavailable"
			if needsAction {
				code = "reauthorization_required"
			}
			_ = refreshStore.FailMCPRefresh(ctx, credential, owner, code, needsAction)
			if needsAction {
				return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, controlplane.ErrMCPCredentialNeedsAction
			}
			return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, fmt.Errorf("MCP authorization refresh unavailable: %w", err)
		}
		material.AccessToken = refreshed.AccessToken
		if refreshed.RefreshToken != "" {
			material.RefreshToken = refreshed.RefreshToken
		}
		if refreshed.TokenType != "" {
			material.TokenType = refreshed.TokenType
		}
		finished, err := refreshStore.FinishMCPRefresh(ctx, credential, owner, material, refreshed.ExpiresAt, refreshed.Scopes)
		if err != nil {
			return controlplane.MCPConnectionCredential{}, controlplane.MCPSecretMaterial{}, err
		}
		if finished {
			return store.LoadActiveMCPConnectionCredential(ctx, workspaceID, name, identity, resourceURI)
		}
		// A replacement or concurrent refresh won the race. Re-read the
		// active version and apply its own resource/identity check.
	}
}
