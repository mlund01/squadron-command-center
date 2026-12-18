package controlplane

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run with TEST_DATABASE_URL set to a disposable Postgres database. The test
// creates its own schema and removes it, leaving other Command Center data
// untouched. Reopening the pool exercises the same persisted rows a restarted
// server would read.
func TestWorkspaceStateSurvivesStoreRestart(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run the Postgres persistence test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminPool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer adminPool.Close()
	schema := "test_workspace_" + strings.ReplaceAll(uuid.NewString(), "-", "_")
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminPool.Exec(cleanupCtx, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("remove test schema: %v", err)
		}
	}()
	scopedURL, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := scopedURL.Query()
	query.Set("search_path", schema)
	scopedURL.RawQuery = query.Encode()
	open := func() *Store {
		t.Helper()
		store, err := Open(ctx, scopedURL.String(), bytes.Repeat([]byte{7}, 32))
		if err != nil {
			t.Fatal(err)
		}
		return store
	}

	first := open()
	admin, err := first.ClaimInitialAdmin(ctx, "owner@example.test", "Workspace Owner", []byte("test-password-hash"))
	if err != nil {
		first.Close()
		t.Fatal(err)
	}
	owner := User{ID: admin.ID, Email: admin.Email, Name: admin.Name, Role: RoleAdmin}
	created, err := first.CreateWorkspace(ctx, owner, "restart-check", "https://example.test/repository")
	if err != nil {
		first.Close()
		t.Fatal(err)
	}
	if created.Worker != nil || created.DefaultBranch != "main" {
		first.Close()
		t.Fatalf("new workspace was not empty on main: %#v", created)
	}
	first.Close()

	second := open()
	defer second.Close()
	resolved, err := second.UserForSubject(ctx, admin.ID)
	if err != nil || resolved.ID != admin.ID {
		t.Fatalf("stored identity after restart: %#v, %v", resolved, err)
	}
	workspaces, err := second.ListWorkspacesForUser(ctx, resolved)
	if err != nil || len(workspaces) != 1 || workspaces[0].ID != created.ID || workspaces[0].RepositoryURL != created.RepositoryURL || workspaces[0].DefaultBranch != "main" || workspaces[0].Worker != nil {
		t.Fatalf("stored workspace after restart: %#v, %v", workspaces, err)
	}
	grants, err := second.ListWorkspaceUserGrants(ctx)
	if err != nil || len(grants) != 1 || grants[0].WorkspaceID != created.ID || grants[0].UserID != admin.ID || grants[0].Role != "admin" {
		t.Fatalf("creator access after restart: %#v, %v", grants, err)
	}
	events, err := second.ListAuditEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.EventType == "workspace.created" && event.Data["workspaceId"] == created.ID && event.ActorID != nil && *event.ActorID == admin.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("workspace creation audit event missing after restart: %#v", events)
	}
}
