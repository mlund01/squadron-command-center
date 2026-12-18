# Worker enrollment and connection protocol

Status: implemented protocol. These deployment requirements apply to worker endpoints.

## Trust boundary

One Squadron worker belongs to one Command Center workspace. Command Center
is authoritative for the workspace binding, worker status, allowed protocol
revision, and operations. Worker-provided names and capability claims are
descriptive and never grant access. The worker is an untrusted remote peer:
it receives only the workspace data and short-lived credentials needed for
its authorized operations.

All network traffic between the worker and Command Center, from enrollment
through renewal and steady-state WebSocket and HTTP requests, uses authenticated
TLS. Workers connect to the configured HTTPS/WSS origin and verify its server
certificate using the platform trust store, an explicitly configured trust
anchor, or a pinned self-signed leaf certificate supplied with a loopback-only
enrollment bundle. The pinned certificate is checked with normal TLS chain,
hostname, and expiry verification. There is no `http://`, `ws://`, or
insecure-skip-verify worker mode.
Local integration tests use a trusted TLS test server. If an ingress terminates
TLS, the ingress-to-application hop must also have encrypted transport or
remain within the same machine's trusted network boundary. A deployment with
an unprotected remote backend hop does not meet this requirement. The browser's local HTTP development
setting does not permit a plaintext worker channel.
For local development, Command Center can create a worker-only TLS endpoint
and persist its self-signed server certificate in a local volume. Its browser
UI remains on loopback HTTP. The one-time setup bundle carries the server
certificate and enrollment secret to the worker; the certificate is pinned in
the owner-only local worker profile. No OS trust-store or private CA setup is
required. The certificate volume must persist across restarts.

The worker uses a key-bound application credential rather than an mTLS client
certificate. mTLS is a valid alternative, but it would require every ingress
to verify client certificates and preserve that identity through to Command
Center. DPoP keeps worker proof of possession at the HTTP layer while TLS
still encrypts transport; it must not be treated as a substitute for TLS.
See [RFC 8705](https://www.rfc-editor.org/rfc/rfc8705) for the mTLS model.

## Identities and lifetimes

| Item | Stored by Command Center | Stored by worker | Lifetime |
| --- | --- | --- | --- |
| Enrollment secret | SHA-256 digest, workspace ID, expiry, redemption record | Only until redemption | 10 minutes, one identity |
| Worker identity | Worker ID, workspace ID, P-256 public JWK, status, revocation epoch | Worker ID and P-256 private key in owner-only local profile | Until revoked or replaced |
| Client assertion and DPoP proof IDs | Replay digests with short expiry | Generated for each exchange/request | 60 seconds or the proof validity window |
| Session token | Signing key and revocation state; no recoverable token copy | Memory only | 5 minutes |

Enrollment secrets contain at least 256 bits from a cryptographic random
source. The private key is generated on the worker and is never sent to
Command Center. The worker profile is written atomically with owner-only
permissions; the enrollment secret is removed after confirmation. Backups of
the profile are treated as machine credentials.

Command Center uses a dedicated signing key derived from its master key to
issue DPoP-bound access tokens. Each token is scoped to one worker ID and
workspace ID, has an audience of `<public origin>/internal/worker`, and carries issued-at, expiry,
revocation epoch, and a `cnf.jkt` thumbprint of the registered worker key.
The server checks worker status and epoch on every privileged HTTP request.
Active WebSockets are checked periodically and closed on revocation or a failed
status check. They also close before token expiry. A lost or compromised
private key requires revocation and fresh enrollment.

## Enrollment

1. A Command Center administrator creates an enrollment invitation for an
   empty workspace worker slot through the authenticated, CSRF-protected
   control-plane API. The API returns the secret once, with
   `Cache-Control: no-store`; only its digest is persisted. Creation is audited.
2. The worker receives the Command Center HTTPS origin and secret outside HCL.
   It generates a P-256 key pair and a random redemption request ID, then
   atomically saves the private key and request ID before sending anything.
3. The worker sends `POST /internal/worker/enroll` over TLS with
   `{enrollmentSecret, requestId, publicJwk, supportedProtocolVersions[]}`.
   The server validates the secret, expiry, vacant workspace slot, protocol
   versions, and public-key encoding in one transaction. It consumes the
   invitation and creates the worker identity bound to that workspace.
4. The response contains `workerId`, `workspaceId`, and the selected protocol
   version. It contains no ongoing bearer
   credential. A retry with the same request ID and public key can retrieve
   the same non-secret response;
   a different request or key cannot redeem the consumed invitation.
5. The worker persists the returned IDs and deletes the enrollment secret.
   Its connection status remains pending until an authenticated session and
   registration succeed.

Expired and consumed-by-another-request invitations return distinct
operator-facing error codes. An invalid invitation does not reveal whether
an arbitrary worker ID exists. Creating a new invitation cancels any prior
unredeemed invitation for that workspace. Creation and redemption are audited.

## Session and versioned registration

Use [RFC 7523](https://www.rfc-editor.org/rfc/rfc7523) client assertion
authentication and [RFC 9449](https://www.rfc-editor.org/rfc/rfc9449) DPoP
proofs. This avoids inventing a worker-specific signing format. The endpoint
is internal to Command Center; it does not create a general OAuth provider.

1. The worker posts to `POST /internal/worker/token` over TLS with
   `grant_type=client_credentials`, `client_id=<workerId>`,
   `client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer`,
   a signed `client_assertion`, and a DPoP proof. The ES256 assertion has
   `iss=sub=workerId`, `aud=<public origin>/internal/worker/token`, a unique
   `jti`, and an `exp` no more than 60 seconds after `iat`. The server
   verifies the registered public key, token audience, expiry, one-time
   assertion ID, worker status, and workspace binding. The DPoP proof at
   this endpoint must be signed by the same registered key.
2. The server returns a five-minute DPoP-bound access token, with
   `token_type=DPoP` and `expires_in=300`. Its key thumbprint matches the
   enrolled P-256 public key. A fresh assertion can obtain another token;
   the enrollment secret is never used again. No long-lived bearer refresh
   token exists.
3. The worker opens `wss://<origin>/ws` with
   `Authorization: DPoP <access-token>` and a DPoP header on the HTTP
   upgrade request. Worker HTTP requests use the same two headers over
   HTTPS, with a fresh DPoP proof for each request. The server verifies the
   proof's method, public HTTPS URI, issued-at window, unique `jti`, access
   token hash (`ath`), and key binding. Ingress must preserve both headers
   and the public request URI. For the WebSocket upgrade, `htu` is the
   HTTPS URL ending in `/ws`, not a `wss:` URL. A WebSocket is authenticated
   for its lifetime by the upgrade proof and closes shortly before token expiry;
   the worker reconnects with a new token.
   Tokens are never placed in URLs, persisted, logged, or included in telemetry.
4. The first WebSocket message is `register` with `supportedProtocolVersions[]`,
   `workerVersion`, `capabilities[]`, `configReady`, and a sanitized
   configuration manifest. The server responds with `register_ack` containing
   `accepted`, `selectedProtocolVersion`, `enabledCapabilities[]`,
   `workspaceId`, or a stable rejection code. No mission, configuration, or
   secret-bearing messages are exchanged before acceptance.
5. The server currently selects protocol revision 1 and requires the
   `worker-dpop` capability. A capability claim never authorizes a new action.
   Unsupported revisions fail closed,
   with no compatibility path to the current unversioned registration.

Registration may carry only sanitized configuration metadata. Command Center
applies byte limits, validates field shapes, and treats all worker-supplied
content as untrusted data. Workspace variables or model credentials are
delivered only after authenticated registration, under server-side policy.

## Renewal, replacement, and revocation

The worker obtains a new access token before expiry with a new client assertion
and DPoP proof. Reconnects and process restarts use the persisted key and
worker ID. A failed or ambiguous token exchange is retried with new proof IDs;
replayed assertions or DPoP proofs are rejected.
The DPoP `jti` is a transport replay identifier, separate from any mission
or tool idempotency key. Retrying an operation uses a fresh proof but retains
the operation's idempotency key.

Key replacement uses revocation followed by a fresh one-time invitation and
worker enrollment. Revocation increments the epoch and prevents new sessions.
The local active connection closes immediately. Revocation also publishes a
PostgreSQL notification so other replicas close their sockets; each replica
continues checking shared worker status periodically if a notification is
missed. Replacing a worker
requires a new invitation, not the old enrollment secret. Lifecycle changes
are audited.

Command Center's database credentials, master key, user OAuth tokens, Git
credentials, and other control-plane secrets never appear in enrollment,
session, or registration payloads. Existing worker APIs must require the
scoped DPoP-bound token and proof, and check the worker's workspace binding
on every request.

## Error contract

Machine-readable rejection codes include `enrollment_expired`,
`enrollment_used`, `worker_slot_occupied`, `worker_revoked`,
`invalid_worker_proof`, `replayed_worker_proof`, and
`unsupported_protocol_version`. TLS failures occur
before any application response. Logs may include a request ID, worker ID,
and workspace ID, but never secrets, signatures, session tokens, or full
Authorization headers.

## Integration test plan

Use a real Command Center HTTP server, isolated PostgreSQL schema, and a
worker client against a trusted TLS test server. Tests should cover:

1. Admin creates an invitation, worker redeems it, registers, reconnects
   after a process restart, and makes an authorized worker API call.
2. Expired, canceled, replayed, and concurrently redeemed invitations create
   at most one worker identity. An identical lost-response retry is idempotent.
3. A token or key for one workspace cannot connect or call APIs as another
   workspace. Client-provided instance names cannot change that binding.
4. Invalid client assertion, replayed assertion or DPoP proof IDs, wrong
   method/URI/token hash/key binding, expired access token, malformed
   registration, unsupported protocol revision, and missing required
   capability are rejected before any privileged data is sent.
5. Enrollment retry survives a lost response and a worker restart. Revocation and
   replacement invalidate old sessions, close or block active channels, and
   reject old keys across Command Center replicas.
6. Plaintext HTTP/WS, invalid or untrusted server certificates, and
   insecure-skip-verify configuration cannot establish a worker channel.
7. Logs, audit events, API responses, and WebSocket payloads contain no
   bootstrap secret after redemption, worker private key, token, or
   control-plane credential.

The transport and database integration tests exercise worker identity,
proof, revocation, invitation replay, and certificate checks. Browser and
deployment smoke tests should use the same HTTPS origin that workers use.

## Security review

The trust boundary is the public HTTPS/WSS origin and its protected backend
hop. The worker keeps the P-256 private key; Command Center stores only its
public key and a digest of the one-time invitation. Token exchange requires a
signed client assertion and request proof. Every privileged HTTP call and
WebSocket upgrade checks a short-lived, key-bound token against the current
workspace assignment and revocation epoch. A reused proof is rejected through
the shared database replay table. Revocation closes the local socket and
notifies other replicas; the periodic status check fails closed if the
notification channel is interrupted.

The remaining deployment responsibility is to protect traffic after TLS
termination at the ingress and to keep the worker's private key file out of
images, logs, and source control. The local browser HTTP setup intentionally
cannot enroll a worker. Key replacement requires an administrator to revoke
and re-enroll the worker; there is no seamless key rollover.
