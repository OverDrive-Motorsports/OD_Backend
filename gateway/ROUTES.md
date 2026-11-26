# Gateway Routes

This file lists routes exposed by the gateway and their upstream service mapping.

## Auth Behavior

Every proxied prefix has an access level (`gateway/internal/config/routes_*.go`). `/health` and
`/health/{service}` stay open for infra probes.

| Access | Prefixes | Expected `Authorization` |
| --- | --- | --- |
| Public | `/v1/auth/login`, `/v1/auth/register`, `/v1/auth/refresh`, `/v1/auth/logout`, `/v1/auth/verify-email/...`, `/v1/auth/oauth/...` (and the same under `/auth`) | none |
| User | the rest of `/v1/auth` (the session routes) and of `/auth`, `/v1/presets` (and `/presets`), `/v1/championship`, `/v1/race-data` | `Bearer <access token>`, the JWT returned by login, OAuth or refresh, verified with auth-service's public key `AUTH_JWT_PUBLIC_KEY`. Any role. The gateway token is **refused**. |
| Admin | `/v1/ingestion` | `Bearer <access token>` whose `role` claim is `admin`, or `Bearer <GATEWAY_AUTH_TOKEN>` for internal and scripted calls |

Rejections carry the code that tells the client what to do, the same codes the services answer
themselves:

| Status | Code | When | Client action |
| --- | --- | --- | --- |
| `401` | `UNAUTHORIZED` | no `Authorization: Bearer ...` header | log in |
| `401` | `TOKEN_EXPIRED` | access token past its `exp` | call `POST /v1/auth/refresh` |
| `401` | `INVALID_TOKEN` | any other invalid token, including the gateway token on a user route | log in again |
| `403` | `FORBIDDEN` | valid access token without the `admin` role on an admin route | none |

The `Authorization` header is forwarded unchanged: `user-data-service` and the auth-service
session routes re-verify the JWT and take the user ID from it. The access token lives 15
minutes and its role is read from the database at each login and refresh, so a promotion or
demotion applies at the next refresh at the latest.

Error body (shared `apierror` envelope):

```json
{
  "error": { "code": "TOKEN_EXPIRED", "status": 401, "message": "token expired" }
}
```

A client-supplied `X-User-Id` header is dropped: upstreams never read an identity from a header.

### Versioning and transition

`/auth` and `/presets` are also exposed as `/v1/auth` and `/v1/presets`, with the same
upstream routes and rules. The unversioned paths stay during the transition announced to the
clients and will then be removed; new clients use `/v1/...` only.

### CORS

The gateway sends no CORS headers and does not answer CORS preflights: the clients are the
native AR and mobile apps. A browser client would need an explicit origin allow-list at the
gateway first (see `docs/security.md`).

## Request Headers

Client headers accepted by gateway:

- `Authorization`: `Bearer <access token>` on user routes, `Bearer <access token with the admin role>` or `Bearer <GATEWAY_AUTH_TOKEN>` on admin routes, none on public routes (see Auth Behavior)
- `Content-Type`: forwarded as received
- `Accept`: forwarded as received

Forwarded/proxy headers added by gateway:

- `X-Forwarded-Host`
- `X-Forwarded-Proto`
- `X-Forwarded-For`
- `X-Client-IP`: the client IP the gateway resolved (TCP peer, or `X-Forwarded-For` from
  `GATEWAY_TRUSTED_PROXIES`); a value sent by the client is replaced. auth-service uses it for
  its brute-force and registration limits.

## Health Routes

| Gateway Route | Method | Auth | Target | Behavior |
| --- | --- | --- | --- | --- |
| `/health` | `GET` | None (open) | Gateway | Returns gateway liveness |
| `/health/auth` | `GET` | None (open) | Auth service | Probes auth `/health` |
| `/health/user-data` | `GET` | None (open) | User-data service | Probes user-data `/health` |
| `/health/championship` | `GET` | None (open) | Championship service | Probes championship `/health` |
| `/health/race-data` | `GET` | None (open) | Race-data service | Probes race-data `/health` |
| `/health/ingestion` | `GET` | None (open) | Ingestion service | Probes ingestion `/health` |

## Proxied Prefixes By Domain

| Domain | Gateway Prefix | Service env target | Path rewrite | Access |
| --- | --- | --- | --- | --- |
| Auth, public | `/v1/auth/{login,register,refresh,logout,verify-email,oauth}`, same under `/auth` | `AUTH_SERVICE_URLS` | prefix stripped (`/v1/auth/login` reaches `/login`) | public |
| Auth, rest (sessions) | `/v1/auth`, `/auth` | `AUTH_SERVICE_URLS` | prefix stripped | user |
| User data | `/v1/presets`, `/presets` | `USER_DATA_SERVICE_URLS` | replaced by `/presets` (the service routes live under `/presets`) | user |
| Championship v1 facade | `/v1/championship` | `CHAMPIONSHIP_SERVICE_URLS` | prefix stripped | user |
| Race data v1 facade | `/v1/race-data` | `RACE_DATA_SERVICE_URLS` | prefix stripped | user |
| Ingestion | `/v1/ingestion` | `INGESTION_SERVICE_URLS` | prefix stripped | admin |

## Championship V1 Public Endpoints

All routes below are exposed by gateway under `/v1/championship/*` and proxied to `championship-service`.

Response bodies are camelCase JSON; list endpoints return bare arrays (`[...]`), never a
`{ "count", "data" }` envelope.

### Catalog

| Gateway | Upstream |
| --- | --- |
| `GET /v1/championship/championships` | `GET /championships` |
| `GET /v1/championship/championships/{code}/events` | `GET /championships/{code}/events` (query: `season`) |
| `GET /v1/championship/championships/{code}/sessions` | `GET /championships/{code}/sessions` (every session with its event context) |
| `GET /v1/championship/events/{eventId}` | `GET /events/{eventId}` |
| `GET /v1/championship/events/{eventId}/sessions` | `GET /events/{eventId}/sessions` (query: `type`) |

### Session

| Gateway | Upstream |
| --- | --- |
| `GET /v1/championship/sessions/{sessionId}` | `GET /sessions/{sessionId}` |
| `GET /v1/championship/sessions/{sessionId}/drivers` | `GET /sessions/{sessionId}/drivers` (query: `teamId`) |
| `GET /v1/championship/sessions/{sessionId}/teams` | `GET /sessions/{sessionId}/teams` |
| `GET /v1/championship/sessions/{sessionId}/standings` | `GET /sessions/{sessionId}/standings` (query: `driverNumber`) |
| `GET /v1/championship/drivers/{driverNumber}/profile` | `GET /drivers/{driverNumber}/profile` (query: `championshipCode`) |

### Datasets

| Gateway | Upstream |
| --- | --- |
| `GET /v1/championship/sessions/{sessionId}/datasets/{dataset}` | `GET /sessions/{sessionId}/datasets/{dataset}` |

Gateway validates `{dataset}` against the following list before proxying:

- `session_result`
- `starting_grid`
- `championship_drivers`
- `championship_teams`

If `{dataset}` is not in this list, the gateway answers `400` with
`{"error":{"code":"VALIDATION_ERROR","status":400,"message":"invalid parameter"}}`.

## Race V1 Public Endpoints

All routes below are exposed by gateway under `/v1/race-data/*` and proxied to `race-data-service`.

The championship catalog is only served under `/v1/championship/*`. The former
race-data read facade (`/championships`, `/events/*`, `/sessions/{sessionId}`,
`/metadata`, `/drivers`, `/teams`, `/datasets/{dataset}`, `/standings/race`,
`/broadcast`, `/weather`, `/facts`, `/drivers/{driverNumber}/{profile|broadcast|dataset}`,
`/drivers/{driverNumber}/laps/{lapNumber}/location`) was removed: those paths reach
race-data-service and answer a plain-text `404 page not found`. The replacement of each one is listed in
`services/race-data-service/doc/endpoint.md` ("Removed legacy routes").

### Replay catalog

| Gateway | Upstream |
| --- | --- |
| `GET /v1/race-data/championships/{code}/replays` | `GET /championships/{code}/replays` (playable replays, newest first, see race-data `doc/endpoint.md`) |

### Live Race (public contract, camelCase, validated)

All routes below are camelCase, bare-array-or-object JSON
(no `{ "count", "data" }` envelope). `POST /race/control` is a long-poll: the request
blocks until a new race control event batch is available (30 s at most, then `[]`),
then closes, the client must re-POST to keep receiving events. It works with several
race-data-service instances. When an instance already holds its maximum number of waiting
clients it answers `503 SERVICE_UNAVAILABLE` with `Retry-After`: retry after that delay.

| Gateway | Upstream |
| --- | --- |
| `GET /v1/race-data/sessions/{sessionId}/race/position` | `GET /sessions/{sessionId}/race/position` (query: `driverNumber`, `lapNumber`) |
| `GET /v1/race-data/sessions/{sessionId}/race/laps` | `GET /sessions/{sessionId}/race/laps` (query: `driverNumber`, `lapNumber`) |
| `GET /v1/race-data/sessions/{sessionId}/race/stints` | `GET /sessions/{sessionId}/race/stints` (query: `driverNumber`) |
| `GET /v1/race-data/sessions/{sessionId}/race/pitstops` | `GET /sessions/{sessionId}/race/pitstops` (query: `driverNumber`) |
| `POST /v1/race-data/sessions/{sessionId}/race/control` | `POST /sessions/{sessionId}/race/control` (long-poll) |
| `GET /v1/race-data/sessions/{sessionId}/race/weather` | `GET /sessions/{sessionId}/race/weather` |
| `GET /v1/race-data/sessions/{sessionId}/race/radio` | `GET /sessions/{sessionId}/race/radio` (query: `driverNumber`) |
| `GET /v1/race-data/sessions/{sessionId}/race/replay` | `GET /sessions/{sessionId}/race/replay` (query: `driverNumber`, `fromUtc`, `toUtc`), see below |

#### `GET /sessions/{sessionId}/race/replay` (plain JSON bulk dump)

A plain JSON bulk dump of every stored sample for a session across eight
datasets, `telemetry`, `position`, `raceControl`, `weather`, `radio`,
`pitStop`, `stint`, `lap`, returned as one response body. Additive, not a
replacement for the routes above. It replays already-ingested historical
data for a finished/stored session; there is no pacing, it's one `GET`
returning the whole history. The body is streamed (same JSON shape as a single
object), so a client should read it incrementally; the gateway lets this route
take up to 10 minutes instead of its 60 s default. `fromUtc`/`toUtc` (RFC 3339,
inclusive) restrict every dataset to a time window. When too many replays are
being built from the database at once, the route answers `503 SERVICE_UNAVAILABLE`
with `Retry-After` (cached replays have a separate, larger cap). Driver-scoped datasets
(`telemetry`, `position`, `radio`, `pitStop`, `stint`, `lap`) are objects
keyed by driver number (string); `weather`/`raceControl` are always
track-wide flat arrays (never filtered by `driverNumber`). `stint` entries
are sorted by an **approximated** timestamp (anchored to the `lapStart`
lap's recorded start time, `RaceStint` has no timestamp column at all) and
`lap` entries are ordered by lap **completion**
(`dateStartUtc + lapDurationSec`), not lap start, see
`services/race-data-service/doc/endpoint.md` for the full per-dataset
breakdown and payload shapes.

#### Flush passthrough (needed by the streamed replay)

Go's `httputil.ReverseProxy` flushes immediately any response with an unknown
`Content-Length` (the streamed replay) or `Content-Type: text/event-stream`,
regardless of `FlushInterval`; no gateway config is needed for that part.
However, `RequestLogger`'s `statusRecorder` (`logging_middleware.go`) wraps the
response writer to capture the status code, and embedding the
`http.ResponseWriter` **interface** only promotes the methods declared on that
interface (`Header`/`Write`/`WriteHeader`): it does **not** promote `Flush()`.
The proxy flushes through `http.NewResponseController`, which reaches the real
writer either through an explicit `Flush()` or through `Unwrap()`;
`statusRecorder` has both. A wrapper with neither would make the replay buffer
in the gateway until the whole dump is written, so **any future ResponseWriter
wrapper added to this package's middleware chain needs `Flush()` or `Unwrap()`**
(and `Hijack`/`Push`/etc. if ever needed).
`gateway/internal/adapters/inbound/http/flush_passthrough_test.go` guards the
whole flush path: it proxies a
paced chunked upstream through the full middleware chain (`RequestLogger`,
`RateLimit`, auth, `ValidateRaceParameters`, then `ReverseProxy`) and asserts the
client sees the same delay between chunks as the upstream introduced.

### Live Telemetry (public contract, camelCase, validated)

`battery` is intentionally absent from `/telemetry/engine` (no data source).

| Gateway | Upstream |
| --- | --- |
| `GET /v1/race-data/sessions/{sessionId}/drivers/{driverNumber}/telemetry/speed` | `GET /sessions/{sessionId}/drivers/{driverNumber}/telemetry/speed` (query: `lapNumber`, `limit`, `offset`) |
| `GET /v1/race-data/sessions/{sessionId}/drivers/{driverNumber}/telemetry/engine` | `GET /sessions/{sessionId}/drivers/{driverNumber}/telemetry/engine` (query: `lapNumber`, `limit`, `offset`) |
| `GET /v1/race-data/sessions/{sessionId}/drivers/{driverNumber}/telemetry/location` | `GET /sessions/{sessionId}/drivers/{driverNumber}/telemetry/location` (query: `lapNumber`, `limit`, `offset`) |
| `GET /v1/race-data/sessions/{sessionId}/drivers/{driverNumber}/telemetry/intervals` | `GET /sessions/{sessionId}/drivers/{driverNumber}/telemetry/intervals` |

### Pagination

The sample lists (`/telemetry/speed`, `/engine`, `/location`) return at most `limit` rows
(`1` to `50000`, default `50000`) from `offset` (default `0`). When more rows exist, the
response has an `X-Next-Offset` header holding the offset of the next page; without it, the page
is the last one. The JSON shape is unchanged. A list of more than 50000 rows requested without
paging is cut at 50000 and only `X-Next-Offset` tells it: clients must follow it.

### Parameter Validation

Gateway returns `400` with `{"error":{"code":"VALIDATION_ERROR","status":400,"message":"invalid parameter"}}` when one of these values is invalid on `/v1/race-data/*`:

- `action` for `/sessions/{sessionId}/race/{action}` (allowed: `position`, `laps`, `stints`, `pitstops`, `control`, `weather`, `radio`, `replay`)
- `action` for `/sessions/{sessionId}/drivers/{driverNumber}/telemetry/{action}` (allowed: `speed`, `engine`, `location`, `intervals`)
- `driverNumber` when present on a driver path or as a `driverNumber` query parameter (must be a positive integer)
- `lapNumber` as a query parameter (must be a positive integer)

Gateway also validates `driverNumber` on `/v1/championship/drivers/{driverNumber}/profile` and
any `driverNumber` query parameter on `/v1/championship/*` as a positive integer.

## Error Handling Notes

- Upstream service responses are passed through as-is (including status code and body).
- Gateway-generated errors include:
  - `401` missing, expired or invalid token on a user or admin route (see Auth Behavior)
  - `403` valid access token without the `admin` role on `/v1/ingestion`
  - `429` rate limit exceeded
  - `400` invalid championship dataset/driverNumber parameter on v1 championship routes
  - `400` invalid race v1 parameter (`action`, `driverNumber`, `lapNumber`)
  - `502` upstream unavailable/proxy failure
- Upstream limits passed through: `413 PAYLOAD_TOO_LARGE` for a body over a route's size limit
  (auth 16 KiB, presets 320 KiB, ingestion trigger 1 MiB), `503 SERVICE_UNAVAILABLE` with
  `Retry-After` when race control waiters or concurrent replays are at their cap.

## Notes

- Gateway target URLs (`*_SERVICE_URLS`) come from the environment (set by `docker-compose.yml`), or from `gateway/.env` when the gateway runs with `go run`; there is no hardcoded default.
- Multiple URLs in one `*_SERVICE_URLS` variable are load-balanced with round-robin.
- Rate limiting is currently in-memory; counters reset when gateway restarts.
- Connection limits: headers within 5 s, request read within 30 s, response written within
  60 s (enough for the 30 s race control long poll), idle keep-alive closed after 120 s,
  headers at most 64 KiB. Two routes get a longer write deadline (`domain.Route.SlowWrite`):
  `/v1/race-data/.../race/replay` (10 minutes) and `/v1/ingestion` (30 minutes).
- On `SIGTERM` the gateway and every service stop accepting connections and let in-flight
  requests finish for up to `SHUTDOWN_TIMEOUT` (default 35 s, above the 30 s long poll the gateway may be proxying); Compose waits 45 s before killing.

## Ingestion (`/v1/ingestion`, admin)

| Gateway route | Upstream route (`ingestion-service`) |
| --- | --- |
| `POST /v1/ingestion/providers/openf1/ingestions` | `POST /providers/openf1/ingestions` |
| `POST /v1/ingestion/providers/openf1/live/{sessionKey}/start` | `POST /providers/openf1/live/{sessionKey}/start` |
| `POST /v1/ingestion/providers/openf1/live/{sessionKey}/stop` | `POST /providers/openf1/live/{sessionKey}/stop` |
| `GET /v1/ingestion/providers/openf1/live/{sessionKey}/status` | `GET /providers/openf1/live/{sessionKey}/status` |

## Auth (`/v1/auth`, public routes are an allow-list)

| Gateway route | Upstream route (`auth-service`) | Access |
| --- | --- | --- |
| `POST /v1/auth/register` | `POST /register` | public |
| `POST /v1/auth/login` | `POST /login` | public |
| `POST /v1/auth/refresh` | `POST /refresh` | public |
| `POST /v1/auth/logout` | `POST /logout` | public (proves the session with its refresh token) |
| `GET /v1/auth/verify-email?token=...` | `GET /verify-email?token=...` | public (the link of the verification email) |
| `POST /v1/auth/verify-email` | `POST /verify-email` | public |
| `POST /v1/auth/verify-email/resend` | `POST /verify-email/resend` | public |
| `GET /v1/auth/oauth/providers` | `GET /oauth/providers` | public |
| `GET /v1/auth/oauth/providers/{providerId}/authorize` | `GET /oauth/providers/{providerId}/authorize` | public |
| `POST /v1/auth/oauth/{providerId}/login` | `POST /oauth/{providerId}/login` | public |
| `POST /v1/auth/oauth/{providerId}/register` | `POST /oauth/{providerId}/register` | public |
| `GET /v1/auth/sessions` | `GET /sessions` | user |
| `GET /v1/auth/sessions/{sessionId}` | `GET /sessions/{sessionId}` | user |
| `DELETE /v1/auth/sessions/{sessionId}` | `DELETE /sessions/{sessionId}` | user |

The same routes answer under `/auth/...` during the transition. The public routes are an
allow-list: any other path under `/v1/auth` (including `/v1/auth/health` or an encoded slash
such as `/v1/auth/sessions%2F...`) needs a user access token. Encoded dot segments under a
public route (`/v1/auth/oauth/%2E%2E/sessions`) are forwarded as-is; auth-service's router
answers them with a redirect and its session routes check the token themselves. Payloads and rules:
`services/auth-service/doc/endpoint.md`.

### OAuth sign-in (client contract)

1. `GET /v1/auth/oauth/providers`: the enabled providers (`[{ "id": "google", "name": "Google" }]`).
2. `GET /v1/auth/oauth/providers/{providerId}/authorize`: `{ url, state, codeVerifier }`. The
   client stores `state` and `codeVerifier` for this flow only and sends the user to `url`.
3. The provider redirects to the configured redirect URL with `?code=...&state=...`. **The
   client compares this `state` with the stored one and stops the flow if they differ**,
   without calling the backend: only the client can tell that the redirect belongs to a flow it
   started.
4. `POST /v1/auth/oauth/{providerId}/login` with `{ code, state, codeVerifier }`; it answers
   the same body as password login (`{ token, sessionId, refreshToken, expiresAt }`). `404 OAUTH_ACCOUNT_NOT_FOUND`: no account is linked yet, restart at step 2
   and call `POST /v1/auth/oauth/{providerId}/register` (optional `username`) with the new
   values: the code and the state are single-use. A `401` (state refused or code rejected)
   also means restart at step 2.

Details and the error table: "OAuth flow" in `services/auth-service/doc/endpoint.md`.

## Ingestion (`/v1/ingestion`, admin)

| Gateway route | Upstream route (`ingestion-service`) |
| --- | --- |
| `POST /v1/ingestion/providers/openf1/ingestions` | `POST /providers/openf1/ingestions` |

Needs an access token with the `admin` role or `GATEWAY_AUTH_TOKEN`. Body limit 1 MiB; the
gateway lets the route take up to 30 minutes. Payload and resources:
`services/ingestion-service/doc/endpoint.md`.

## User presets (`/v1/presets`, user JWT)

| Gateway route | Upstream route (`user-data-service`) |
| --- | --- |
| `GET /v1/presets` | `GET /presets` |
| `POST /v1/presets` | `POST /presets` |
| `GET /v1/presets/{presetId}` | `GET /presets/{presetId}` |
| `PATCH /v1/presets/{presetId}` | `PATCH /presets/{presetId}` |
| `DELETE /v1/presets/{presetId}` | `DELETE /presets/{presetId}` |

The same routes answer under `/presets/...` during the transition. The prefix is forwarded, so
`GET /v1/presets/health` is a preset lookup (`404 PRESET_NOT_FOUND`), never the service health.
Payloads and rules: `services/user-data-service/doc/endpoint.md`.
