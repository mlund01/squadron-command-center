package mcpauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrRefreshRejected = errors.New("MCP authorization must be renewed")
var ErrMissingTokenLifetime = errors.New("MCP client credentials response omitted token lifetime")

type RefreshedToken struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	ExpiresAt    *time.Time
	Scopes       []string
}

// RefreshToken uses the discovered token endpoint and binds the new access
// token to the configured MCP resource. The caller supplies PublicHTTPClient
// in production, so DNS rebinding and redirects cannot reach private hosts.
func RefreshToken(ctx context.Context, client *http.Client, tokenURL, resourceURI, clientID, clientSecret, refreshToken string) (RefreshedToken, error) {
	if refreshToken == "" {
		return RefreshedToken{}, fmt.Errorf("invalid MCP refresh request")
	}
	return exchangeToken(ctx, client, tokenURL, resourceURI, clientID, clientSecret, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refreshToken},
	})
}

// ClientCredentialsToken issues a new machine token for a service principal
// whose MCP authorization server supports the client credentials grant.
func ClientCredentialsToken(ctx context.Context, client *http.Client, tokenURL, resourceURI, clientID, clientSecret string, scopes []string) (RefreshedToken, error) {
	if clientSecret == "" {
		return RefreshedToken{}, fmt.Errorf("MCP client credentials require a client secret")
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if len(scopes) > 0 {
		form.Set("scope", strings.Join(scopes, " "))
	}
	token, err := exchangeToken(ctx, client, tokenURL, resourceURI, clientID, clientSecret, form)
	if err != nil {
		return RefreshedToken{}, err
	}
	// Machine tokens have no refresh token. Without an expiry we cannot know
	// when to request the next one and could keep using an expired token.
	if token.ExpiresAt == nil {
		return RefreshedToken{}, ErrMissingTokenLifetime
	}
	return token, nil
}

func exchangeToken(ctx context.Context, client *http.Client, tokenURL, resourceURI, clientID, clientSecret string, form url.Values) (RefreshedToken, error) {
	if !PublicHTTPS(tokenURL) || !PublicHTTPS(resourceURI) || clientID == "" {
		return RefreshedToken{}, fmt.Errorf("invalid MCP token request")
	}
	parsed, err := url.Parse(tokenURL)
	if err != nil || parsed.RawQuery != "" {
		return RefreshedToken{}, fmt.Errorf("invalid MCP token endpoint")
	}
	form.Set("client_id", clientID)
	form.Set("resource", resourceURI)
	for attempt := 0; attempt < 2; attempt++ {
		requestForm := url.Values{}
		for key, values := range form {
			requestForm[key] = append([]string(nil), values...)
		}
		if attempt == 1 && clientSecret != "" {
			requestForm.Set("client_secret", clientSecret)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(requestForm.Encode()))
		if err != nil {
			return RefreshedToken{}, fmt.Errorf("create MCP refresh request: %w", err)
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Accept", "application/json")
		if clientSecret != "" && attempt == 0 {
			request.SetBasicAuth(clientID, clientSecret)
		}
		response, err := client.Do(request)
		if err != nil {
			return RefreshedToken{}, fmt.Errorf("MCP token endpoint unavailable: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, maxMetadataSize+1))
		response.Body.Close()
		if readErr != nil || len(body) > maxMetadataSize {
			return RefreshedToken{}, fmt.Errorf("MCP token response exceeds size limit")
		}
		if response.StatusCode != http.StatusOK {
			var failure struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(body, &failure)
			if failure.Error == "invalid_client" && clientSecret != "" && attempt == 0 {
				continue
			}
			if failure.Error == "invalid_grant" || failure.Error == "invalid_client" || response.StatusCode == http.StatusUnauthorized {
				return RefreshedToken{}, ErrRefreshRejected
			}
			return RefreshedToken{}, fmt.Errorf("MCP token endpoint returned HTTP %d", response.StatusCode)
		}
		var token struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			TokenType    string `json:"token_type"`
			ExpiresIn    int64  `json:"expires_in"`
			Scope        string `json:"scope"`
		}
		if err := json.Unmarshal(body, &token); err != nil || token.AccessToken == "" || (token.TokenType != "" && !strings.EqualFold(token.TokenType, "Bearer")) {
			return RefreshedToken{}, fmt.Errorf("invalid MCP token response")
		}
		result := RefreshedToken{AccessToken: token.AccessToken, RefreshToken: token.RefreshToken, TokenType: token.TokenType}
		if token.ExpiresIn > 0 {
			expires := time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)
			result.ExpiresAt = &expires
		}
		if token.Scope != "" {
			result.Scopes = strings.Fields(token.Scope)
		}
		return result, nil
	}
	return RefreshedToken{}, ErrRefreshRejected
}
