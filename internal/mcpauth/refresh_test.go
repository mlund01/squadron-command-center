package mcpauth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type tokenRoundTrip func(*http.Request) (*http.Response, error)

func (f tokenRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func tokenResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestRefreshTokenBindsResourceAndRotates(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: tokenRoundTrip(func(request *http.Request) (*http.Response, error) {
		calls++
		body, _ := io.ReadAll(request.Body)
		form, _ := url.ParseQuery(string(body))
		if request.Method != http.MethodPost || request.URL.String() != "https://auth.example/token" ||
			form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "old-refresh" ||
			form.Get("resource") != "https://mcp.example/mcp" || form.Get("client_id") != "client-id" {
			t.Fatalf("refresh request did not bind the selected MCP resource: %v", form)
		}
		return tokenResponse(http.StatusOK, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":3600,"scope":"read write"}`), nil
	})}
	token, err := RefreshToken(context.Background(), client, "https://auth.example/token", "https://mcp.example/mcp", "client-id", "", "old-refresh")
	if err != nil || calls != 1 || token.AccessToken != "new-access" || token.RefreshToken != "new-refresh" || token.ExpiresAt == nil || strings.Join(token.Scopes, " ") != "read write" {
		t.Fatalf("refresh = %#v, calls %d, err %v", token, calls, err)
	}
}

func TestRefreshTokenRejectsRevokedGrantWithoutLeakingResponse(t *testing.T) {
	client := &http.Client{Transport: tokenRoundTrip(func(*http.Request) (*http.Response, error) {
		return tokenResponse(http.StatusBadRequest, `{"error":"invalid_grant","error_description":"secret from provider"}`), nil
	})}
	_, err := RefreshToken(context.Background(), client, "https://auth.example/token", "https://mcp.example/mcp", "client-id", "", "old-refresh")
	if !errors.Is(err, ErrRefreshRejected) || strings.Contains(err.Error(), "secret from provider") {
		t.Fatalf("refresh error = %v", err)
	}
}

func TestClientCredentialsTokenUsesMachineGrant(t *testing.T) {
	client := &http.Client{Transport: tokenRoundTrip(func(request *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(request.Body)
		form, _ := url.ParseQuery(string(body))
		if form.Get("grant_type") != "client_credentials" || form.Get("scope") != "read write" || form.Get("resource") != "https://mcp.example/mcp" {
			t.Fatalf("client credentials request = %v", form)
		}
		return tokenResponse(http.StatusOK, `{"access_token":"machine-access","token_type":"Bearer","expires_in":600}`), nil
	})}
	token, err := ClientCredentialsToken(context.Background(), client, "https://auth.example/token", "https://mcp.example/mcp", "client-id", "client-secret", []string{"read", "write"})
	if err != nil || token.AccessToken != "machine-access" {
		t.Fatalf("machine token = %#v, %v", token, err)
	}
}

func TestClientCredentialsTokenRejectsMissingLifetime(t *testing.T) {
	client := &http.Client{Transport: tokenRoundTrip(func(*http.Request) (*http.Response, error) {
		return tokenResponse(http.StatusOK, `{"access_token":"machine-access","token_type":"Bearer"}`), nil
	})}
	token, err := ClientCredentialsToken(context.Background(), client, "https://auth.example/token", "https://mcp.example/mcp", "client-id", "client-secret", nil)
	if err == nil || token.AccessToken != "" || strings.Contains(err.Error(), "machine-access") {
		t.Fatalf("missing lifetime: token=%#v, err=%v", token, err)
	}
}
