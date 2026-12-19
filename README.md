# Squadron Command Center

Web-based command center for [Squadron](https://github.com/mlund01/squadron) instances. Provides a dashboard for managing missions, agents, skills, tools, config, and costs across one or more connected Squadron instances.

## Deployment model

Command Center is a deployable server, not a second end-user CLI. Run the
official container image on your preferred platform and configure it through
environment variables and that platform's secret manager. Squadron remains the
worker/runtime CLI that connects to the server.

Command Center validates its deployment contract at boot:

| Variable | Required in control-plane mode | Purpose |
|---|---:|---|
| `COMMAND_CENTER_MODE=control-plane` | Yes for the binary; default in the container image | Runs Command Center with its control-plane deployment contract. |
| `COMMAND_CENTER_PUBLIC_URL` | Yes | Canonical public HTTPS origin, such as `https://command.example.com`. HTTP is accepted only for loopback development. |
| `COMMAND_CENTER_DATABASE_URL` | Yes | PostgreSQL connection URL for control-plane state. |
| `COMMAND_CENTER_MASTER_KEY` | Yes | Hex or base64 encoded key of at least 32 bytes; supplied by your secret manager. |
| OIDC variables | No | Uses your external identity provider instead of local passwords. |
| `COMMAND_CENTER_SETUP_TOKEN` | No | Requires this one-time token when claiming the instance through local setup. |
| `COMMAND_CENTER_ALLOW_INSECURE_LOCAL_WORKER` | Local development only | Set to `true` to allow worker HTTP/WebSocket traffic when the public URL is loopback. Defaults to false. |
| `COMMAND_CENTER_LOCAL_WORKER_TLS_DIR` | Optional local TLS | Enables a persistent loopback worker certificate if you manage its trust on the worker. |
| `COMMAND_CENTER_LOCAL_WORKER_TLS_URL` | Local development only | Worker HTTPS origin; defaults to `https://localhost:8443`. |
| `COMMAND_CENTER_LOCAL_WORKER_TLS_ADDR` | Local development only | Worker TLS listen address; defaults to `127.0.0.1:8443` for a host process. Compose sets `:8443` inside its container and publishes the port only on loopback. |

Git and object storage are not required to boot Command Center. They can be
configured independently as those integrations are enabled; no unused
deployment variables are required for a basic installation.

`/healthz` and `/readyz` are unauthenticated probe endpoints. PostgreSQL is
the persistent store for Command Center workspace state; startup runs the
database migrations and readiness checks the live connection.

### First-run setup

With no OIDC provider configured, a fresh Command Center opens a browser setup
screen at `/setup`. The first person to complete it chooses the local
administrator's email and password. Until that atomic claim completes, the
server cannot manage workers, secrets, Git integrations, workspaces, or
missions.

Set `COMMAND_CENTER_SETUP_TOKEN` when you want to require a one-time claim
secret. If it is omitted, the first setup user claims the otherwise inert
instance. When OIDC is configured, the first successful OIDC sign-in claims
the instance instead; local password management is not used.

### Workspaces

After setup, Command Center's home screen is the workspace list. An
administrator can create a workspace with an optional repository URL and a
default `main` branch. A new workspace is available immediately without a
runner. Its creator receives workspace Admin access, and creation is recorded
in the audit log. A workspace can have at most one Squadron worker, and each
worker belongs to exactly one workspace. An administrator can connect the
runner later by entering a worker-generated pairing code. The worker keeps its signing key locally.

### Agent conversations

Select an agent to open its authoring conversation, with the runner's current
configuration alongside it. The authoring assistant drafts proposed changes;
it does not execute the selected agent or save changes to live configuration.
Applying proposals through a branch/review workflow is not implemented yet.

**Start session** opens a separate page for interacting with the configured
agent. Choose **Interactive** for back-and-forth collaboration (including
one-shot requests), or **Task** for autonomous work toward a clear result.
For a new operational session, choose **Run as** beneath the mode cards. It
defaults to your identity; service principals available to you in the
workspace also appear. The chosen identity stays with the session and scopes
its connector authorizations.

Conversations require a connected runner. They are persisted on the runner,
scoped to the signed-in user, agent, mission scope, purpose, and mode. The
conversation URL restores its transcript after a refresh or runner restart.

### Local Docker Compose

Copy `.env.example` to `.env`, set `COMMAND_CENTER_MASTER_KEY` to a stable
random key (`openssl rand -hex 32`), then run `docker compose up --build`.
Open `http://localhost:8080/setup` to claim the first administrator account.
The Compose file starts a local PostgreSQL instance with development-only
credentials; replace those before exposing it beyond your machine.
The local UI and worker endpoint are both at `http://localhost:8080` when
`COMMAND_CENTER_ALLOW_INSECURE_LOCAL_WORKER=true`. Compose publishes that port
on `127.0.0.1` only. Create a workspace and open its **Settings** page. Run
`squadron engage` in your project, enter the displayed worker URL, and copy the
worker-generated pairing code into Command Center. Return to the terminal and
press Enter. Command Center stores only a digest of the code and binds the
worker's public signing key to the workspace. The code expires after 10 minutes.

Use the workspace **Connections** page to inspect plugin and MCP tools. For a
local plugin, open its connection and select **View local source** to browse its
files and expand the source viewer to full screen.

This HTTP override is for a worker and Command Center on the same machine.
When running the server directly, the default listener binds to loopback. If
you set `-addr` explicitly, use a loopback address such as `127.0.0.1:8080`.
For Docker, publish the port only on loopback as shown in the Compose file and
restrict access to the container network. The override checks the configured
URL, but it does not prevent other hosts from connecting to an exposed listener.
Deployments use HTTPS/WSS by default. A private CA can be supplied with
`SQUADRON_COMMAND_CENTER_CA_FILE` on the worker.

### Production container

Version tags publish `ghcr.io/mlund01/squadron-command-center:<version>` for
Linux AMD64 and ARM64. Pin a version, supply the required environment variables
above through your deployment platform, and connect to a durable PostgreSQL
database. The image listens on port 8080 and defaults to control-plane mode;
it exits with a configuration error if a required variable is absent. Keep
`COMMAND_CENTER_MASTER_KEY` stable across restarts and back it up securely:
changing or losing it makes encrypted values unreadable. Terminate HTTPS at
your ingress and set `COMMAND_CENTER_PUBLIC_URL` to the external HTTPS origin.
Do not serve a production instance over plain HTTP. Protect the ingress-to-app
hop as well: use an encrypted transport, or keep that hop inside the same
machine's trusted network boundary. The sample `fly.toml` configures the
public HTTPS edge; verify the backend hop for your deployment.

`GET /healthz` reports process health. `GET /readyz` reports database readiness
and should be used for traffic routing. Both are unauthenticated. The
`fly.toml` supplies a sample ingress configuration; provision PostgreSQL and
the required secrets before deploying it.

### Authentication

Without an external provider, first-run setup creates a built-in administrator
in PostgreSQL; users then join through invitations. To use OIDC, configure
`OAUTH_ISSUER_URL`, `OAUTH_CLIENT_ID`, `OAUTH_CLIENT_SECRET`,
`OAUTH_REDIRECT_URL` (`<public URL>/auth/callback`), and a separate
`OAUTH_COOKIE_SECRET` of at least 32 random bytes (hex or base64 encoded).
The first successful OIDC login claims an unclaimed instance. OIDC users still
need Command Center accounts and workspace grants. `BASIC_AUTH_*` is not
supported in control-plane mode.

Service principals have their own rotatable credentials and workspace and
mission grants. The Squadron worker connection uses a separate signing key and short-lived access tokens.

## Development

### Backend

```bash
go build ./...
go test ./...
go vet ./...
```

### Frontend

```bash
cd web
npm install
npm run dev    # dev server with hot reload
npm run build  # production build to web/dist
```

The production build is embedded into the Go binary via `//go:embed`.
