package controlplane

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"

	"github.com/google/uuid"
)

// IssueMCPExecutionGrant creates one unguessable capability for an authorized
// mission launch or managed agent session. Only its hash is kept in Command
// Center. Callers must check Run as permission before issuing it.
func (s *Store) IssueMCPExecutionGrant(ctx context.Context, workspaceID string, identity MCPIdentity, executionKind string, connectionNames []string) (string, error) {
	if _, err := uuid.Parse(workspaceID); err != nil {
		return "", fmt.Errorf("invalid MCP execution workspace")
	}
	if _, err := identity.column(); err != nil {
		return "", err
	}
	if executionKind != "mission" && executionKind != "agent_session" {
		return "", fmt.Errorf("invalid MCP execution kind")
	}
	if connectionNames == nil {
		connectionNames = []string{}
	}
	for _, name := range connectionNames {
		if !mcpConnectionNamePattern.MatchString(name) {
			return "", fmt.Errorf("invalid MCP execution connection name")
		}
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", fmt.Errorf("create MCP execution grant: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	hash := sha256.Sum256([]byte(token))
	_, err := s.pool.Exec(ctx, `INSERT INTO mcp_execution_grants(id,token_hash,workspace_id,identity_kind,identity_id,execution_kind,connection_names)
		VALUES($1,$2,$3,$4,$5,$6,$7)`, uuid.NewString(), hash[:], workspaceID, identity.Kind, identity.ID, executionKind, connectionNames)
	if err != nil {
		return "", fmt.Errorf("store MCP execution grant: %w", err)
	}
	return token, nil
}

// VerifyMCPExecutionGrant prevents a worker identity from selecting an
// arbitrary workspace identity. A grant is usable briefly while the worker
// starts an execution and reports its ID; after that it must be bound to the
// run or managed-agent session. Bound grants remain valid for durable recovery
// and session continuation until explicitly revoked. The caller must also
// authenticate the worker and check that the identity remains active.
func (s *Store) VerifyMCPExecutionGrant(ctx context.Context, workspaceID string, identity MCPIdentity, token, connectionName string) (bool, error) {
	if len(token) != 43 {
		return false, nil
	}
	if _, err := base64.RawURLEncoding.DecodeString(token); err != nil {
		return false, nil
	}
	hash := sha256.Sum256([]byte(token))
	var valid bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mcp_execution_grants
		WHERE token_hash=$1 AND workspace_id=$2 AND identity_kind=$3 AND identity_id=$4
		AND revoked_at IS NULL AND release_requested_at IS NULL AND $5=ANY(connection_names)
		AND (execution_id IS NOT NULL OR created_at > NOW() - INTERVAL '1 minute'))`,
		hash[:], workspaceID, identity.Kind, identity.ID, connectionName).Scan(&valid)
	return valid, err
}

func (s *Store) BindMCPExecutionGrant(ctx context.Context, token, executionID string) error {
	if token == "" || executionID == "" {
		return fmt.Errorf("MCP execution grant and execution ID required")
	}
	hash := sha256.Sum256([]byte(token))
	result, err := s.pool.Exec(ctx, `UPDATE mcp_execution_grants
		SET execution_id=$2, revoked_at=CASE WHEN release_requested_at IS NOT NULL THEN NOW() ELSE NULL END
		WHERE token_hash=$1 AND execution_id IS NULL AND revoked_at IS NULL
		AND created_at > NOW() - INTERVAL '1 minute'`, hash[:], executionID)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("MCP execution grant is no longer pending")
	}
	return nil
}

func (s *Store) RevokeMCPExecutionGrant(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	hash := sha256.Sum256([]byte(token))
	_, err := s.pool.Exec(ctx, `UPDATE mcp_execution_grants SET revoked_at=NOW()
		WHERE token_hash=$1 AND revoked_at IS NULL`, hash[:])
	return err
}

// ReleaseCompletedMissionMCPExecutionGrant retires a mission capability after
// the worker finishes the whole routed chain. It records a release request
// even if a very fast run completes before Command Center binds the run ID;
// BindMCPExecutionGrant then retires it atomically. Stopped and waiting runs
// keep their grant for durable resume. The workspace is authenticated by the
// worker endpoint before this method is called.
func (s *Store) ReleaseCompletedMissionMCPExecutionGrant(ctx context.Context, workspaceID, token string) (bool, error) {
	if len(token) != 43 {
		return false, nil
	}
	if _, err := base64.RawURLEncoding.DecodeString(token); err != nil {
		return false, nil
	}
	hash := sha256.Sum256([]byte(token))
	result, err := s.pool.Exec(ctx, `UPDATE mcp_execution_grants
		SET release_requested_at=COALESCE(release_requested_at,NOW()),
		    revoked_at=CASE WHEN execution_id IS NOT NULL THEN NOW() ELSE NULL END
		WHERE token_hash=$1 AND workspace_id=$2 AND execution_kind='mission'
		AND revoked_at IS NULL`, hash[:], workspaceID)
	if err != nil {
		return false, fmt.Errorf("release completed mission MCP execution grant: %w", err)
	}
	return result.RowsAffected() == 1, nil
}
