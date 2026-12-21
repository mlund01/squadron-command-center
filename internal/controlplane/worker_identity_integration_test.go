package controlplane

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

func TestWorkerEnrollmentPersistsAndRevokes(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run Postgres integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminPool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer adminPool.Close()
	schema := "test_worker_" + strings.ReplaceAll(uuid.NewString(), "-", "_")
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	defer adminPool.Exec(context.Background(), "DROP SCHEMA "+identifier+" CASCADE")
	scoped, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := scoped.Query()
	query.Set("search_path", schema)
	scoped.RawQuery = query.Encode()
	store, err := Open(ctx, scoped.String(), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	admin, err := store.ClaimInitialAdmin(ctx, "owner@example.test", "Owner", []byte("test-password-hash"))
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := store.CreateWorkspace(ctx, User{ID: admin.ID, Email: admin.Email, Name: admin.Name, Role: RoleAdmin}, "worker-enrollment", "")
	if err != nil {
		t.Fatal(err)
	}
	actor := User{ID: admin.ID, Email: admin.Email, Name: admin.Name, Role: RoleAdmin}
	if err := store.SetWorkspaceVariable(ctx, actor, workspace.ID, "test_secret", "private value", true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetWorkspaceVariable(ctx, actor, workspace.ID, "test_region", "west", false); err != nil {
		t.Fatal(err)
	}
	values, err := store.WorkspaceVariablesForRunner(ctx, workspace.ID)
	if err != nil {
		t.Fatal(err)
	}
	if values["test_secret"] != (RunnerVariable{Value: "private value", Secret: true}) || values["test_region"] != (RunnerVariable{Value: "west", Secret: false}) {
		t.Fatal("runner snapshot did not preserve variable values and sensitivity")
	}
	invitation, err := registerTestPairingCode(ctx, store, workspace.ID)
	if err != nil {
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
	requestID := uuid.NewString()
	worker, err := store.RedeemWorkerInvitation(ctx, invitation.Secret, requestID, public)
	if err != nil {
		t.Fatal(err)
	}
	if worker.WorkspaceID != workspace.ID {
		t.Fatalf("worker workspace %q", worker.WorkspaceID)
	}
	retry, err := store.RedeemWorkerInvitation(ctx, invitation.Secret, requestID, public)
	if err != nil || retry.ID != worker.ID {
		t.Fatalf("idempotent redemption: %#v %v", retry, err)
	}
	if _, err := store.RedeemWorkerInvitation(ctx, invitation.Secret, uuid.NewString(), public); !errors.Is(err, ErrUsedWorkerInvitation) {
		t.Fatalf("second redemption: %v", err)
	}
	if _, err := registerTestPairingCode(ctx, store, workspace.ID); !errors.Is(err, ErrWorkerAlreadyProvisioned) {
		t.Fatalf("second worker invitation: %v", err)
	}
	listener, err := adminPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Release()
	if _, err := listener.Exec(ctx, `LISTEN worker_revoked`); err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeWorkspaceWorker(ctx, workspace.ID); err != nil {
		t.Fatal(err)
	}
	notification, err := listener.Conn().WaitForNotification(ctx)
	if err != nil || notification.Channel != "worker_revoked" || notification.Payload != workspace.ID {
		t.Fatalf("revocation notification: %#v %v", notification, err)
	}
	revoked, err := store.WorkerIdentity(ctx, worker.ID)
	if err != nil || revoked.Status != "revoked" || revoked.Epoch != 1 {
		t.Fatalf("revocation: %#v %v", revoked, err)
	}
	if err := store.TouchWorkspaceWorker(ctx, workspace.ID); !errors.Is(err, ErrWorkerNotFound) {
		t.Fatalf("revoked worker heartbeat: %v", err)
	}
	replacement, err := registerTestPairingCode(ctx, store, workspace.ID)
	if err != nil || replacement.Secret == invitation.Secret {
		t.Fatalf("replacement invitation: %#v %v", replacement, err)
	}
	concurrentWorkspace, err := store.CreateWorkspace(ctx, User{ID: admin.ID, Email: admin.Email, Name: admin.Name, Role: RoleAdmin}, "concurrent-enrollment", "")
	if err != nil {
		t.Fatal(err)
	}
	concurrentInvitation, err := registerTestPairingCode(ctx, store, concurrentWorkspace.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for n := 0; n < 2; n++ {
		go func() {
			key, keyErr := workeridentity.GenerateKey()
			if keyErr != nil {
				results <- keyErr
				return
			}
			public, keyErr := workeridentity.PublicJWK(key)
			if keyErr != nil {
				results <- keyErr
				return
			}
			<-start
			_, redeemErr := store.RedeemWorkerInvitation(ctx, concurrentInvitation.Secret, uuid.NewString(), public)
			results <- redeemErr
		}()
	}
	close(start)
	firstResult, secondResult := <-results, <-results
	if (firstResult == nil) == (secondResult == nil) {
		t.Fatalf("concurrent redemption results: %v, %v", firstResult, secondResult)
	}
	if firstResult != nil && !errors.Is(firstResult, ErrUsedWorkerInvitation) {
		t.Fatalf("unexpected loser error: %v", firstResult)
	}
	if secondResult != nil && !errors.Is(secondResult, ErrUsedWorkerInvitation) {
		t.Fatalf("unexpected loser error: %v", secondResult)
	}
}

func registerTestPairingCode(ctx context.Context, store *Store, workspaceID string) (WorkerInvitation, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return WorkerInvitation{}, err
	}
	return store.RegisterWorkerPairingCode(ctx, workspaceID, base64.RawURLEncoding.EncodeToString(secret))
}
