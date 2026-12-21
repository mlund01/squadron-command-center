package workeraccess

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"commander/internal/controlplane"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

func TestHTTPSWorkerEnrollmentReconnectAndRevocation(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL for integration tests")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	schema := "test_worker_https_" + strings.ReplaceAll(uuid.NewString(), "-", "_")
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err = pool.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DROP SCHEMA "+identifier+" CASCADE")
	dbURL, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := dbURL.Query()
	query.Set("search_path", schema)
	dbURL.RawQuery = query.Encode()
	store, err := controlplane.Open(ctx, dbURL.String(), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	admin, err := store.ClaimInitialAdmin(ctx, "worker-test@example.test", "Test", []byte("hash"))
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := store.CreateWorkspace(ctx, controlplane.User{ID: admin.ID, Email: admin.Email, Name: admin.Name, Role: controlplane.RoleAdmin}, "https test", "")
	if err != nil {
		t.Fatal(err)
	}
	codeBytes := make([]byte, 32)
	if _, err = rand.Read(codeBytes); err != nil {
		t.Fatal(err)
	}
	code := base64.RawURLEncoding.EncodeToString(codeBytes)
	if _, err = store.RegisterWorkerPairingCode(ctx, workspace.ID, code); err != nil {
		t.Fatal(err)
	}
	key, err := workeridentity.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := workeridentity.PublicJWK(key)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	server := httptest.NewUnstartedServer(mux)
	defer server.Close()
	base := "https://" + server.Listener.Addr().String()
	service, err := NewService(store, bytes.Repeat([]byte{9}, 32), base)
	if err != nil {
		t.Fatal(err)
	}
	service.RegisterRoutes(mux, store)
	server.StartTLS()
	client := server.Client()
	payload, err := json.Marshal(map[string]any{"enrollmentSecret": code, "requestId": uuid.NewString(), "publicJwk": public, "supportedProtocolVersions": []int{1}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Post(base+"/internal/worker/enroll", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	var enrolled struct {
		WorkerID    string `json:"workerId"`
		WorkspaceID string `json:"workspaceId"`
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("enroll %d: %s", resp.StatusCode, body)
	}
	err = json.NewDecoder(resp.Body).Decode(&enrolled)
	resp.Body.Close()
	if err != nil || enrolled.WorkspaceID != workspace.ID {
		t.Fatalf("enrollment response: %v", err)
	}
	exchange := func() int {
		t.Helper()
		endpoint := base + "/internal/worker/token"
		now := time.Now().UTC()
		assertion, err := workeridentity.SignClientAssertion(key, enrolled.WorkerID, endpoint, now)
		if err != nil {
			t.Fatal(err)
		}
		proof, err := workeridentity.SignDPoPProof(key, http.MethodPost, endpoint, "", now)
		if err != nil {
			t.Fatal(err)
		}
		form := url.Values{"grant_type": {"client_credentials"}, "client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_id": {enrolled.WorkerID}, "client_assertion": {assertion}}
		req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("DPoP", proof)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if status := exchange(); status != http.StatusOK {
		t.Fatalf("initial token exchange: %d", status)
	}
	if status := exchange(); status != http.StatusOK {
		t.Fatalf("reconnect token exchange: %d", status)
	}
	if err := store.RevokeWorkspaceWorker(ctx, workspace.ID); err != nil {
		t.Fatal(err)
	}
	if status := exchange(); status != http.StatusForbidden {
		t.Fatalf("revoked token exchange: %d", status)
	}
}
