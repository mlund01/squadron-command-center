CREATE TABLE mcp_execution_grants (
    id UUID PRIMARY KEY,
    token_hash BYTEA NOT NULL UNIQUE,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    identity_kind TEXT NOT NULL CHECK (identity_kind IN ('user', 'service_principal')),
    identity_id UUID NOT NULL,
    execution_kind TEXT NOT NULL CHECK (execution_kind IN ('mission', 'agent_session')),
    connection_names TEXT[] NOT NULL DEFAULT '{}',
    execution_id TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    release_requested_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ
);

CREATE INDEX mcp_execution_grants_execution_idx
    ON mcp_execution_grants (workspace_id, execution_kind, execution_id)
    WHERE revoked_at IS NULL;

CREATE TABLE connector_authorization_alerts (
    id UUID PRIMARY KEY,
    schedule_id UUID NOT NULL REFERENCES mission_schedules(id) ON DELETE CASCADE,
    recipient_user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    connection_name TEXT NOT NULL,
    identity_kind TEXT NOT NULL CHECK (identity_kind IN ('user', 'service_principal')),
    identity_id UUID NOT NULL,
    message TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (schedule_id, connection_name)
);

CREATE INDEX connector_authorization_alerts_recipient_idx
    ON connector_authorization_alerts (recipient_user_id, updated_at DESC);

-- Worker enrollment uses a one-time invitation and a worker-held public key.
-- The previous recoverable bearer credential is not retained.
DROP INDEX IF EXISTS workspace_workers_credential_hash_idx;
ALTER TABLE workspace_workers
    DROP COLUMN IF EXISTS credential_hash,
    DROP COLUMN IF EXISTS credential_ciphertext,
    ADD COLUMN public_jwk JSONB,
    ADD COLUMN revocation_epoch BIGINT NOT NULL DEFAULT 0;
ALTER TABLE workspace_workers DROP CONSTRAINT IF EXISTS workspace_workers_status_check;
ALTER TABLE workspace_workers
    ADD CONSTRAINT workspace_workers_status_check
    CHECK (status IN ('pending', 'connected', 'disconnected', 'revoked'));
UPDATE workspace_workers SET status = 'revoked' WHERE public_jwk IS NULL;

CREATE TABLE worker_enrollment_invitations (
    id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    secret_hash BYTEA NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    canceled_at TIMESTAMPTZ,
    redeemed_at TIMESTAMPTZ,
    request_id UUID,
    public_jwk JSONB,
    worker_id UUID
);

CREATE INDEX worker_enrollment_invitations_workspace_idx
    ON worker_enrollment_invitations (workspace_id, created_at DESC);

CREATE TABLE worker_replay_ids (
    worker_id UUID NOT NULL REFERENCES workspace_workers(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('assertion', 'dpop')),
    id_hash BYTEA NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (worker_id, kind, id_hash)
);

CREATE INDEX worker_replay_ids_expiry_idx ON worker_replay_ids (expires_at);
