package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

const WorkerInvitationLifetime = 10 * time.Minute

var ErrInvalidWorkerInvitation = errors.New("worker enrollment invitation is invalid")
var ErrExpiredWorkerInvitation = errors.New("worker enrollment invitation has expired")
var ErrUsedWorkerInvitation = errors.New("worker enrollment invitation was already used")
var ErrRevokedWorker = errors.New("worker identity is revoked")
var ErrReplayedWorkerProof = errors.New("worker proof was already used")

type WorkerInvitation struct {
	Secret    string    `json:"enrollmentSecret"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type WorkerIdentity struct {
	ID          string
	WorkspaceID string
	PublicJWK   jose.JSONWebKey
	Status      string
	Epoch       int64
}

// RegisterWorkerPairingCode stores only a digest of a code generated on the
// worker. Require 256 bits of entropy so an exposed local HTTP listener does
// not turn the pairing endpoint into an online guessing target.
func (s *Store) RegisterWorkerPairingCode(ctx context.Context, workspaceID, secret string, actorIDs ...string) (WorkerInvitation, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(decoded) != 32 {
		return WorkerInvitation{}, ErrInvalidWorkerInvitation
	}
	digest := sha256.Sum256([]byte(secret))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return WorkerInvitation{}, err
	}
	defer tx.Rollback(ctx)

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT TRUE FROM workspaces WHERE id=$1 FOR UPDATE`, workspaceID).Scan(&exists); errors.Is(err, pgx.ErrNoRows) {
		return WorkerInvitation{}, ErrWorkspaceNotFound
	} else if err != nil {
		return WorkerInvitation{}, err
	}
	var occupied bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM workspace_workers WHERE workspace_id=$1 AND status <> 'revoked'
	)`, workspaceID).Scan(&occupied); err != nil {
		return WorkerInvitation{}, err
	}
	if occupied {
		return WorkerInvitation{}, ErrWorkerAlreadyProvisioned
	}
	if _, err := tx.Exec(ctx, `
		UPDATE worker_enrollment_invitations SET canceled_at=NOW()
		WHERE workspace_id=$1 AND redeemed_at IS NULL AND canceled_at IS NULL
	`, workspaceID); err != nil {
		return WorkerInvitation{}, err
	}
	invitation := WorkerInvitation{Secret: secret, ExpiresAt: time.Now().UTC().Add(WorkerInvitationLifetime)}
	if _, err := tx.Exec(ctx, `
		INSERT INTO worker_enrollment_invitations (id,workspace_id,secret_hash,expires_at)
		VALUES ($1,$2,$3,$4)
	`, uuid.NewString(), workspaceID, digest[:], invitation.ExpiresAt); err != nil {
		return WorkerInvitation{}, err
	}
	if len(actorIDs) > 0 && actorIDs[0] != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO audit_events (id,actor_id,event_type,data) VALUES ($1,$2,'worker.invitation_created',$3)`, uuid.NewString(), actorIDs[0], map[string]any{"workspaceId": workspaceID, "expiresAt": invitation.ExpiresAt}); err != nil {
			return WorkerInvitation{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return WorkerInvitation{}, err
	}
	return invitation, nil
}

// RedeemWorkerInvitation atomically binds a worker-held public key to one
// workspace. An exact retry can recover its non-secret response.
func (s *Store) RedeemWorkerInvitation(ctx context.Context, secret, requestID string, publicJWK jose.JSONWebKey) (WorkerIdentity, error) {
	if _, err := uuid.Parse(requestID); err != nil {
		return WorkerIdentity{}, ErrInvalidWorkerInvitation
	}
	if _, err := workeridentity.ParsePublicJWK(publicJWK); err != nil {
		return WorkerIdentity{}, ErrInvalidWorkerInvitation
	}
	secretBytes, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(secretBytes) != 32 {
		return WorkerIdentity{}, ErrInvalidWorkerInvitation
	}
	digest := sha256.Sum256([]byte(secret))
	thumbprint, err := workeridentity.Thumbprint(publicJWK)
	if err != nil {
		return WorkerIdentity{}, ErrInvalidWorkerInvitation
	}
	publicJSON, err := json.Marshal(publicJWK)
	if err != nil {
		return WorkerIdentity{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return WorkerIdentity{}, err
	}
	defer tx.Rollback(ctx)
	var invitationID, workspaceID string
	if err := tx.QueryRow(ctx, `SELECT workspace_id FROM worker_enrollment_invitations WHERE secret_hash=$1`, digest[:]).Scan(&workspaceID); errors.Is(err, pgx.ErrNoRows) {
		return WorkerIdentity{}, ErrInvalidWorkerInvitation
	} else if err != nil {
		return WorkerIdentity{}, err
	}
	// Lock in the same order as invitation creation: workspace, then invite.
	var lockedWorkspaceID string
	if err := tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE id=$1 FOR UPDATE`, workspaceID).Scan(&lockedWorkspaceID); err != nil {
		return WorkerIdentity{}, err
	}
	var expiresAt time.Time
	var canceledAt, redeemedAt *time.Time
	var previousRequestID, previousWorkerID *string
	var previousJWK []byte
	err = tx.QueryRow(ctx, `
		SELECT id,workspace_id,expires_at,canceled_at,redeemed_at,request_id,public_jwk,worker_id
		FROM worker_enrollment_invitations WHERE secret_hash=$1 FOR UPDATE
	`, digest[:]).Scan(&invitationID, &workspaceID, &expiresAt, &canceledAt, &redeemedAt,
		&previousRequestID, &previousJWK, &previousWorkerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkerIdentity{}, ErrInvalidWorkerInvitation
	}
	if err != nil {
		return WorkerIdentity{}, err
	}
	if redeemedAt != nil {
		var previous jose.JSONWebKey
		if previousRequestID == nil || previousWorkerID == nil || *previousRequestID != requestID ||
			json.Unmarshal(previousJWK, &previous) != nil {
			return WorkerIdentity{}, ErrUsedWorkerInvitation
		}
		previousThumbprint, err := workeridentity.Thumbprint(previous)
		if err != nil || previousThumbprint != thumbprint {
			return WorkerIdentity{}, ErrUsedWorkerInvitation
		}
		return s.workerIdentityInTx(ctx, tx, *previousWorkerID)
	}
	if canceledAt != nil || time.Now().After(expiresAt) {
		return WorkerIdentity{}, ErrExpiredWorkerInvitation
	}
	var existingID, existingStatus string
	err = tx.QueryRow(ctx, `SELECT id,status FROM workspace_workers WHERE workspace_id=$1 FOR UPDATE`, workspaceID).
		Scan(&existingID, &existingStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return WorkerIdentity{}, err
	}
	if err == nil {
		if existingStatus != "revoked" {
			return WorkerIdentity{}, ErrWorkerAlreadyProvisioned
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace_workers WHERE id=$1`, existingID); err != nil {
			return WorkerIdentity{}, err
		}
	}
	worker := WorkerIdentity{ID: uuid.NewString(), WorkspaceID: workspaceID, PublicJWK: publicJWK, Status: "pending"}
	if _, err := tx.Exec(ctx, `
		INSERT INTO workspace_workers (id,workspace_id,public_jwk,status)
		VALUES ($1,$2,$3,'pending')
	`, worker.ID, workspaceID, publicJSON); err != nil {
		return WorkerIdentity{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE worker_enrollment_invitations
		SET redeemed_at=NOW(),request_id=$2,public_jwk=$3,worker_id=$4
		WHERE id=$1
	`, invitationID, requestID, publicJSON, worker.ID); err != nil {
		return WorkerIdentity{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_events (id,event_type,data) VALUES ($1,'worker.enrolled',$2)`, uuid.NewString(), map[string]any{"workspaceId": workspaceID, "workerId": worker.ID}); err != nil {
		return WorkerIdentity{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WorkerIdentity{}, err
	}
	return worker, nil
}

func (s *Store) workerIdentityInTx(ctx context.Context, tx pgx.Tx, workerID string) (WorkerIdentity, error) {
	var identity WorkerIdentity
	var publicJSON []byte
	err := tx.QueryRow(ctx, `
		SELECT id,workspace_id,public_jwk,status,revocation_epoch
		FROM workspace_workers WHERE id=$1
	`, workerID).Scan(&identity.ID, &identity.WorkspaceID, &publicJSON, &identity.Status, &identity.Epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkerIdentity{}, ErrWorkerNotFound
	}
	if err != nil {
		return WorkerIdentity{}, err
	}
	if err := json.Unmarshal(publicJSON, &identity.PublicJWK); err != nil {
		return WorkerIdentity{}, fmt.Errorf("decode worker key: %w", err)
	}
	return identity, nil
}

func (s *Store) WorkerIdentity(ctx context.Context, workerID string) (WorkerIdentity, error) {
	var identity WorkerIdentity
	var publicJSON []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id,workspace_id,public_jwk,status,revocation_epoch
		FROM workspace_workers WHERE id=$1
	`, workerID).Scan(&identity.ID, &identity.WorkspaceID, &publicJSON, &identity.Status, &identity.Epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkerIdentity{}, ErrWorkerNotFound
	}
	if err != nil {
		return WorkerIdentity{}, err
	}
	if err := json.Unmarshal(publicJSON, &identity.PublicJWK); err != nil {
		return WorkerIdentity{}, fmt.Errorf("decode worker key: %w", err)
	}
	return identity, nil
}

func (s *Store) ReserveWorkerProof(ctx context.Context, workerID, kind, proofID string, expiresAt time.Time) error {
	if kind != "assertion" && kind != "dpop" {
		return errors.New("invalid worker proof kind")
	}
	digest := sha256.Sum256([]byte(proofID))
	if _, err := s.pool.Exec(ctx, `DELETE FROM worker_replay_ids WHERE expires_at < NOW()`); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO worker_replay_ids (worker_id,kind,id_hash,expires_at)
		VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING
	`, workerID, kind, digest[:], expiresAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrReplayedWorkerProof
	}
	return nil
}

func (s *Store) RevokeWorkspaceWorker(ctx context.Context, workspaceID string, actorIDs ...string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE workspace_workers
		SET status='revoked',revocation_epoch=revocation_epoch+1,last_seen_at=NOW()
		WHERE workspace_id=$1 AND status<>'revoked'
	`, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrWorkerNotFound
	}
	var actor any
	if len(actorIDs) > 0 && actorIDs[0] != "" {
		actor = actorIDs[0]
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_events (id,actor_id,event_type,data) VALUES ($1,$2,'worker.revoked',$3)`, uuid.NewString(), actor, map[string]any{"workspaceId": workspaceID}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify('worker_revoked', $1)`, workspaceID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListenWorkerRevocations receives revocations committed by any Command
// Center replica. The caller reconnects this listener if the database link
// fails; each WebSocket also has a periodic status check as a fallback.
func (s *Store) ListenWorkerRevocations(ctx context.Context, onRevoked func(string)) error {
	connection, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer connection.Release()
	if _, err := connection.Exec(ctx, `LISTEN worker_revoked`); err != nil {
		return err
	}
	for {
		notification, err := connection.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if notification.Channel == "worker_revoked" && notification.Payload != "" {
			onRevoked(notification.Payload)
		}
	}
}
