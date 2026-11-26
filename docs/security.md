# OverDrive Security Notes

This document describes the current backend security posture for the active local stack:

- `gateway`
- `auth-service`
- `user-data-service`
- `championship-service`
- `race-data-service`
- `ingestion-service`
- PostgreSQL through Docker Compose

The five services and the gateway run under Docker Compose; clients reach them only through the
gateway. Access tokens are signed with
an Ed25519 key pair: `auth-service` requires the private key (`AUTH_JWT_PRIVATE_KEY`), the
gateway and `user-data-service` the public key (`AUTH_JWT_PUBLIC_KEY`), all from the root
`.env`, and each refuses to start without a valid key of the right kind. The private key
reaches auth-service only, so a compromised gateway or user-data-service can't mint tokens.

## User authentication (access tokens)

Access tokens are EdDSA (Ed25519) JWTs issued by `auth-service`: header `typ` `at+jwt` and `kid`,
claims `iss` `overdrive-auth`, `aud` `overdrive-api`, `sub` = user ID, `role` = `user` or
`admin`, 15 min expiry. They carry no personal data (no email or name): a JWT is signed, not
encrypted. They are verified by a single shared implementation, `shared/authjwt` (EdDSA pinned,
`none`, HS256 and every other algorithm rejected; key picked by `kid`; `typ`, `iss`, `aud` and
expiry required; non-empty `sub`; `role` required and limited to the two values), used by
`auth-service`, the gateway and `user-data-service`. Only auth-service holds the private key
(`shared/authjwt.Signer`); the others build a `Verifier` from the public key and have nothing to
sign with.

The OAuth `state` is a separate token: HS256 with a key derived from the private key for that
purpose only (HKDF), with its own `typ`. An access token is refused as a state and a state as an
access token. The state is bound to the flow's PKCE verifier and single-use (recorded in the
`UsedOAuthState` table when presented); the client must still compare the returned `state` with
the one it stored (see "OAuth flow" in `services/auth-service/doc/endpoint.md`).

### OAuth sign-in

The client runs the authorization code flow with PKCE through auth-service's public routes
(`/v1/auth/oauth/...`): authorize returns the provider `url`, a signed `state` (10 minutes) and
the PKCE `codeVerifier`; the client sends the user to the provider, then posts
`{code, state, codeVerifier}` to the login or register route. auth-service then:

- refuses a `state` that is expired, issued for another provider, paired with another flow's
  verifier or already used (`401`), before contacting the provider;
- exchanges the code with the provider's client secret (`GOOGLE_OAUTH_CLIENT_SECRET`, held by
  auth-service only) and the verifier, and reads the provider's identity;
- refuses an identity whose email the provider does not report as verified (`403`);
- finds the account by the provider's subject (`OAuthAccount`, unique per provider and
  subject), never by email: login never signs in to an account the identity is not linked to,
  and register refuses an email that belongs to another account (`409`) instead of linking it.

The one check the backend cannot make is that the redirect belongs to a flow the user started:
the client must compare the redirect's `state` with the one it stored and stop the flow
otherwise. Without that check, an attacker's link carrying the attacker's own `code` and
`state` would sign the user into the attacker's account. An OAuth account has no password
(`User.passwordHash` is null), so `POST /login` never succeeds for it.

Access model at the gateway (`gateway/ROUTES.md`):

- **Public**: `/v1/auth` login, register, refresh, logout, email verification and OAuth routes need no
  credential (logout proves the session with its refresh token instead). They are
  an allow-list (any other path under `/v1/auth` needs a user token, so a new route or an
  encoded slash fails closed; encoded dot segments under a public route are left to
  auth-service, whose router redirects them and whose session routes check the token) and are covered by the gateway rate limit.
- **User**: `/v1/championship`, `/v1/race-data`, `/v1/presets` and the rest of `/v1/auth` (the
  session routes) require a
  valid access token of any role. The gateway token is refused there.
- **Admin**: `/v1/ingestion` requires an access token with the `admin` role (`403` for a
  `user` token), or the gateway token.
- `user-data-service` and the auth-service session routes re-verify the token and take the
  user ID **only** from `sub`; no route accepts a user ID from the client. Another user's preset
  or session answers `404` (not `403`) so IDs cannot be probed. Session responses never carry
  the refresh token or its hash.
- The gateway drops any client-supplied `X-User-Id` header. No service trusts such a header: the
  identity always comes from the forwarded token.

### Roles

Every account is created with the `user` role (`User.role`, default `user`). There is no API
to change a role: an operator promotes an account by hand, on the auth database:

```sql
UPDATE "User" SET "role" = 'admin' WHERE "email" = 'operator@example.com';
```

Demotion sets `'user'` back. The role is copied into the access token at login and refresh, so
the change applies at the next refresh, at most 15 minutes later (the lifetime of an access
token already issued).

### Gateway token

`GATEWAY_AUTH_TOKEN` is only for internal or scripted calls (for example an ingestion
trigger run by an operator script or a scheduler). It identifies no user and opens only the
admin routes. It must **never be shipped in a client application**: anything embedded in an
app is public. Clients authenticate with the user's own access token. The gateway refuses to
start with a token shorter than 32 bytes.

**Rotate it when the access model is deployed.** Earlier app builds embedded this token to
call every route, so its current value must be treated as public: generate a new one
(`openssl rand -hex 32`), set it in the deployment's `.env`, restart the gateway, and give it
only to the scripts that trigger ingestion. Until then, anyone holding an old app build can
trigger ingestion.

### CORS

No CORS headers are sent and preflight requests are not answered: the clients are native (AR
platform, mobile app), which do not enforce CORS. This is a decision, not an omission. If a
browser client (web dashboard, WebXR) is ever planned, add CORS handling at the gateway with an
explicit origin allow-list (never `*` with credentials) and `OPTIONS` handled before the method
checks.

## HTTP Surface

Only the gateway (`3000`) is published on every network interface. The services
(`3001`-`3005`) and Postgres (`5432`) are bound to the host's loopback (`127.0.0.1`) in
`docker-compose.yml`: they stay reachable from the developer's own machine for debugging, but
not from another machine on the network. Services reach each other over the Docker network.

Service ports, reachable from the host only:

| Service | Port | Public local endpoints | Internal endpoints |
| --- | ---: | --- | --- |
| `auth-service` | `3001` | `/login`, `/register`, `/refresh`, `/logout`, `/verify-email`, `/oauth/...`, `/sessions` (user JWT required), health | none |
| `user-data-service` | `3002` | `/presets` (user JWT required), health | none |
| `championship-service` | `3003` | catalog and health endpoints | `POST /internal/ingestion/batches` |
| `race-data-service` | `3004` | race data, telemetry, replay and health endpoints | `POST /internal/ingestion/batches` |
| `ingestion-service` | `3005` | `POST /providers/openf1/ingestions`, live jobs (`/providers/openf1/live/{sessionKey}/...`), health | none |

The `/internal/ingestion/batches` endpoints are service-to-service endpoints. They require the
shared secret `INTERNAL_INGESTION_TOKEN` in the `X-Internal-Token` header, compared in constant
time; a missing or wrong token answers `401` before the body is read. `ingestion-service` sends
it on every dispatch, and the three services refuse to start without a token of at least 32
bytes. Production deployments should additionally keep these services on a private network.

## Baseline Headers

The gateway and every service add these response headers through HTTP middleware. The gateway
sets them first, so its own responses (`401`, `429`, `/health`, proxy errors) carry them too,
and drops the upstream copies of proxied responses to avoid duplicated values:

- `X-Content-Type-Options: nosniff`
- `X-Frame-Options: DENY`
- `Referrer-Policy: no-referrer`
- `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'; base-uri 'none'`

These headers are intentionally conservative because the services return JSON APIs, not browser-rendered pages.

## Request Size Limits

Request body size is limited before JSON decoding:

| Endpoint class | Limit |
| --- | ---: |
| Public auth routes (login, register, refresh, logout, email verification, OAuth) | `16 KiB` |
| Preset create and update | `320 KiB` |
| Manual OpenF1 ingestion request | `1 MiB` |
| Internal ingestion batch dispatch | `256 MiB` |

A body over the limit answers `413 PAYLOAD_TOO_LARGE` with the limit in the message
(`apierror.RequestBody` recognises the `http.MaxBytesError`). The internal batch limit is high
because OpenF1 resources such as `car_data`, `location`, and `intervals` can produce large
normalized payloads; heavy resources are sent one driver per batch to stay well under it.

Responses read from other services are bounded too (`bootstrap.LimitResponse`, an explicit
error instead of a truncated decode): OpenF1 `OPENF1_MAX_RESPONSE_BYTES` (default 128 MiB),
dispatch acknowledgements 1 MiB, championship-service responses read by race-data 32 MiB.

Response sizes are bounded as well: the sample lists are paged (at most 50000 rows per
response), `GET /race/replay` is streamed one driver at a time and at most
`REPLAY_MAX_CONCURRENT` (4) replays are built from the sample tables at once (cached replays, served chunk by chunk, have their own cap
`REPLAY_CACHE_MAX_CONCURRENT`, 32), and the race control long poll holds at
most `RACE_CONTROL_MAX_WAITERS` (2000) waiters, `RACE_CONTROL_MAX_WAITERS_PER_SESSION` (500) per
session; beyond a cap the route answers `503` with `Retry-After`.

## Timeouts

Every HTTP server (gateway and services, `bootstrap.NewServer`) bounds each connection, so a
slow or idle client cannot hold one indefinitely:

| Limit | Value |
| --- | --- |
| `ReadHeaderTimeout` | `5s` |
| `ReadTimeout` (whole request) | `30s` |
| `WriteTimeout` (response) | `60s`, above the 30 s race control long poll |
| `IdleTimeout` (keep-alive) | `120s` |
| `MaxHeaderBytes` | `64 KiB` |

Routes that legitimately take longer extend their own deadline only (`bootstrap.ExtendDeadlines`,
gateway `domain.Route.SlowWrite`): the replay dump 10 minutes, the ingestion trigger 30 minutes,
the internal batch route 5 minutes to read and 15 to answer (only after the internal token check).

On `SIGINT`/`SIGTERM` each binary stops accepting connections, releases the long-poll waiters,
lets in-flight requests finish for up to `SHUTDOWN_TIMEOUT` (default `35s`, above the 30 s long
poll the gateway may be proxying), then disconnects
from its database. Compose runs the binary as PID 1 (not `go run`, which does not forward
the signal) and waits 45 s before killing it.

## Container images

Each binary has a multi-stage `Dockerfile` next to its `go.mod`: a `golang:1.27` stage builds
it (and generates the Prisma client of the services that have one), and the image only holds
the binary on a distroless base: `static-debian12` for the gateway and ingestion-service,
`cc-debian12` for the Prisma services, whose query engine (unpacked into `/tmp` at start) needs
glibc and libssl. Images run as the distroless `nonroot` user (65532), contain no shell, no Go
source and no `.env` file (`.dockerignore` keeps `.env`, `.git` and the generated Prisma clients
out of the build context); configuration comes from the environment only. The container health
check runs the binary's own `healthcheck` command. CI builds every image and fails when it runs
as another user or contains `.go`, `go.mod` or `.env` files. Base images are pinned by tag and
updated by hand. The `*-dbsync` jobs (`db push`) and `docker-compose.dev.yml` are the
development exceptions: they run the mounted sources in `golang:1.27`, for local use only.

`ingestion-service` also has outbound timeouts:

| Variable | Purpose | Default |
| --- | --- | --- |
| `OPENF1_TIMEOUT` | OpenF1 provider request timeout | `10s` (`30s` in Compose) |
| `OPENF1_RETRY_COUNT` | OpenF1 retry count (5xx, 408, network errors) | `2` |
| `OPENF1_RETRY_DELAY` | Delay between OpenF1 retries | `800ms` |
| `OPENF1_MIN_REQUEST_INTERVAL` | Minimum time between two OpenF1 requests | `350ms` |
| `OPENF1_MAX_RESPONSE_BYTES` | Maximum size of one OpenF1 response | `134217728` (128 MiB) |
| `DISPATCH_TIMEOUT` | Downstream batch dispatch timeout | `10m` |

Live jobs are bounded too: `OPENF1_LIVE_MAX_JOBS` (default `1`) jobs at once, 2 minutes per poll
or catalog ingestion (retries and dispatch included), an end at the session end plus
`OPENF1_LIVE_GRACE` (at most 2 hours more while the cars still send data), after
`OPENF1_LIVE_MAX_FAILURES` failed rounds in a row once the session and its grace period are over
or when OpenF1 refuses the credentials (an outage during the session is waited out), and a stop
with the service. A resource that
keeps failing does not hold the job past the session.

`DISPATCH_TIMEOUT` is intentionally longer because downstream Prisma writes can take minutes for large OpenF1 datasets.

## Secrets And Local Config

Local `.env` files are ignored by git. Templates (`.env.template` at the root, and the
per-service `.env.template` used to run a single service outside Docker) contain no secret
value: every secret is empty and must be generated, e.g. `openssl rand -hex 32`. Host-side
Prisma tools (`tools/prisma.sh`) build their database URL from `POSTGRES_USER` /
`POSTGRES_PASSWORD` in the root `.env`, which they parse without executing it; no credential is
hard-coded.

| Secret | Used by | Rule |
| --- | --- | --- |
| `POSTGRES_PASSWORD` | Postgres, every database URL | required (the Postgres image refuses an empty password) |
| `GATEWAY_AUTH_TOKEN` | gateway | at least 32 bytes, compared in constant time; opens the admin routes only, never shipped in a client; rotated when the access model is deployed |
| `AUTH_JWT_PRIVATE_KEY` | auth-service only | Ed25519 private key (PKCS #8, base64 or PEM), from `go run ./services/auth-service generate-jwt-key` |
| `AUTH_JWT_PUBLIC_KEY` | gateway, user-data-service | the matching public key; several comma-separated during a rotation |
| `INTERNAL_INGESTION_TOKEN` | ingestion-service, championship-service, race-data-service | at least 32 bytes |
| `GOOGLE_OAUTH_CLIENT_SECRET` | auth-service only | from the Google OAuth client; optional (Google sign-in disabled when empty) |
| `AUTH_SMTP_PASSWORD` | auth-service only | credential of the outgoing mail server; empty in development (emails written to the log) |
| `OPENF1_USERNAME` / `OPENF1_PASSWORD` | ingestion-service | optional, both or neither; only sent to `OPENF1_TOKEN_URL` (https required, as for `OPENF1_BASE_URL` with an account; redirects refused), exchanged for a one hour token; never logged |

`docker-compose.yml` reads Postgres and gateway credentials (`POSTGRES_USER`,
`POSTGRES_PASSWORD`, `POSTGRES_DB`, `GATEWAY_AUTH_TOKEN`, ...) from a root `.env`
file via variable interpolation, with no hardcoded value nor default for any secret in
the compose file itself (only non-secret settings such as ports, image tag, trusted proxies
and the verification URL have a default), see `.env.template` for the expected keys. This keeps
actual values out of version control, even for local development ones.

These are development-grade values only. Production should source database and
gateway credentials from the deployment secret manager, not from a checked-in
`.env.template`-style file.

## Toolchain And Dependencies

- Go 1.27 everywhere (Compose images, CI, `go.work` and every `go.mod`): only the two latest Go
  releases receive security fixes, so the toolchain must follow them.
- The CI `lint` job runs `govulncheck` (reachable known vulnerabilities, standard library
  included), `staticcheck` and `gosec` on every module and fails on any finding. An accepted
  finding is annotated inline with its reason (`//lint:ignore`, `// #nosec <rule> -- <reason>`).
- Dependencies, GitHub Actions and Compose images are updated by hand (no update bot); every
  action is pinned by commit SHA. The Postgres image is pinned to a minor version; a major
  upgrade needs a dump/restore.
- `go.mongodb.org/mongo-driver/v2` is only pulled by prisma-client-go for its BSON decoder; it is
  kept on its latest version until the Prisma client is replaced.

## Known Gaps

- The gateway rate limit is in memory, per gateway instance, and keys IPv6 clients per address (not per prefix), so a client holding a range of IPv6 addresses gets one bucket per address.
- The gateway proxies `/v1/championship/internal/...` and `/v1/race-data/internal/...` like any other path under those prefixes: a user access token reaches `POST /internal/ingestion/batches`, where the `X-Internal-Token` check refuses it (`401`). The internal token is the only barrier on that route.
- Login, refresh and logout are protected against brute force inside auth-service (see "Brute-force protection" in `services/auth-service/doc/endpoint.md`), and account creation has its own per-IP limit plus email verification of password accounts (see "Email verification"). The attempt counters are in memory, per process: several auth-service replicas each keep their own, and a restart resets them.
- Email verification does not stop pre-registration of someone else's address: the address stays blocked while the link is valid (24 hours), and if its owner follows a link they did not ask for, they confirm an account whose password the registrant knows. The email tells them to ignore it if they did not register. An OAuth sign-up on an address held by an unconfirmed password account is refused (`409`) rather than taking it over.
- `GET /verify-email` confirms on a GET (the link of the email), so a mail scanner opening links confirms the address too. That only proves the mailbox received the link, which is what is being checked.
- The per-account delay can be triggered by anyone knowing an email, delaying that account's own logins for up to 15 minutes at a time (the price of slowing down guessing on it).
- Individual services behind the gateway (`championship-service`, `race-data-service`, etc.) have no authentication of their own on their public routes: they rely on the gateway, and on their ports being bound to loopback. The internal ingestion endpoints are protected by `INTERNAL_INGESTION_TOKEN`.
- Apart from auth-service's brute-force limits, no rate limiting is implemented inside the individual Go services themselves (only at the gateway edge). The gateway keys its limiter on the TCP peer address; `X-Forwarded-For` is only read when the peer is listed in `GATEWAY_TRUSTED_PROXIES`, from the right, so a client cannot pick a new identity per request. Idle buckets are purged.
- The gateway reverse proxy still uses the `httputil.ReverseProxy.Director` hook, deprecated since Go 1.26 (accepted in staticcheck). Moving to `Rewrite` changes the `X-Forwarded-*` headers sent upstream and is tracked separately.

These gaps should be addressed before exposing the services beyond a local or private development network.
