# auth-service endpoints

Through the gateway these routes are under `/v1/auth` (and `/auth` during the transition):
`POST /v1/auth/login` reaches `POST /login`, `GET /v1/auth/sessions` reaches `GET /sessions`.
Login, register, refresh, logout, email verification and the OAuth routes need no access token
at auth-service or at the gateway (see `gateway/ROUTES.md`); the session routes need one at both.

Every route reading a JSON body (login, register, refresh, logout, OAuth login and register) accepts at
most 16 KiB: a larger body answers `413 PAYLOAD_TOO_LARGE`
(`{"error":{"code":"PAYLOAD_TOO_LARGE","status":413,"message":"request body exceeds the 16384 bytes limit"}}`).
These bodies are decoded strictly: a field the route does not declare answers
`400 VALIDATION_ERROR` naming it (`unknown field "displayName"`), and so does anything after the
JSON object.

## Access token

The `token` returned by login, OAuth and refresh is a JWT valid 15 minutes, signed with EdDSA
(Ed25519). Only auth-service holds the private key (`AUTH_JWT_PRIVATE_KEY`); the gateway and
user-data-service verify tokens with the public key (`AUTH_JWT_PUBLIC_KEY`) and cannot sign one.

| Field | Where | Value |
| --- | --- | --- |
| `typ` | Header | `at+jwt` (an access token, RFC 9068). |
| `kid` | Header | ID of the signing key, so verifiers holding several keys (during a rotation) pick the right one. |
| `iss` | Claim | `overdrive-auth`. |
| `aud` | Claim | `overdrive-api`. |
| `sub` | Claim | User ID. The only source of the caller's identity in every service. |
| `role` | Claim | `user` or `admin`, copied from `User.role` at each login and refresh. |
| `iat`, `exp` | Claims | Issue and expiry times. |

Every consumer (auth-service's session routes, the gateway, user-data-service) checks the
signature, `typ`, `iss`, `aud`, `exp`, `sub` and `role`, through the shared `shared/authjwt`
package; a token failing any check is a `401`. The token carries no personal data (no email, no
name): it is signed, not encrypted, so anyone holding it can read it.

**Key rotation.** `go run ./services/auth-service generate-jwt-key` prints a new pair. Give the
verifiers both public keys (`AUTH_JWT_PUBLIC_KEY=<new>,<old>`, comma-separated), then switch
auth-service to the new private key; after 15 minutes (the last old token expired) drop the old
public key. auth-service's own session routes only accept its current key, so a client holding
an old token there gets a `401` and refreshes.

### Roles

Accounts are created as `user`. `admin` opens the administration routes of the gateway
(`/v1/ingestion`); there is no API to change a role. Promote or demote by hand on the auth
database:

```sql
UPDATE "User" SET "role" = 'admin' WHERE "email" = 'operator@example.com';
UPDATE "User" SET "role" = 'user'  WHERE "email" = 'operator@example.com';
```

The change applies at the account's next login or refresh (at most 15 minutes for a token
already issued).

## Endpoint

`GET /health`

## Description

Returns the runtime status of the service.

## Parameters

| Parameter | Location | Mandatory | Description |
| --- | --- | --- | --- |
| None | - | No | This endpoint does not accept path parameters, query parameters, headers, or request body fields. |

## Returned Message

Status: `200 OK`

```json
{
  "status": "ok",
  "service": "auth-service"
}
```

## Error Messages

No endpoint-specific error response is currently implemented for this handler.

## OAuth flow

Providers are pluggable (see `src/adapters/oauth/registry.go`); a provider is enabled only when
its environment variables are set (e.g. `GOOGLE_OAUTH_CLIENT_ID`, `GOOGLE_OAUTH_CLIENT_SECRET`,
`GOOGLE_OAUTH_REDIRECT_URL`).

auth-service logs, at startup, each provider enabled (`oauth provider enabled: google`) or
disabled, with the reason: none of its variables set, or the name of each one missing
(`oauth provider disabled: google is missing GOOGLE_OAUTH_REDIRECT_URL`). Under Docker Compose
the three Google variables come from the root `.env`.

1. `GET /oauth/providers` lists the enabled providers.
2. `GET /oauth/providers/{providerId}/authorize` returns `url`, `state` and `codeVerifier`. The
   client stores `state` + `codeVerifier` (e.g. `sessionStorage`, never shared between flows)
   and redirects the user to `url`.
3. The provider redirects to the configured redirect URL with `?code=...&state=...`.
   **The client must check that this `state` is exactly the one it stored in step 2, and
   otherwise stop the flow without calling auth-service** (and discard what it stored). This
   check can only happen on the client: it is what stops a redirect the user did not start (an
   attacker's link carrying the attacker's own `code` and `state`) from signing the user into the
   attacker's account. Then call login or register with `{ code, state, codeVerifier }` - the
   stored verifier.
4. If login returns `404` (no linked account), restart at step 2 and call register: the
   authorization code and the `state` are both single-use.

auth-service checks the `state` too, before contacting the provider:

- it was issued by this deployment for this provider, less than 10 minutes ago. The `state` is
  signed with a key of its own (derived from, but distinct from, the access-token key): an access
  token is never accepted as a `state`, nor a `state` as an access token;
- it was issued together with the `codeVerifier` sent alongside it: a `state` paired with another
  flow's verifier is refused (and stays usable by its own flow);
- it was never used: the first callback presenting it, login or register, uses it up, even if
  the provider then refuses the code. A replay, or a second concurrent request, is refused.

Each of these refusals is `401 UNAUTHORIZED` with `invalid, expired or already used oauth state`:
restart at step 2.

## Endpoint

`GET /oauth/providers`

## Returned Message

Status: `200 OK`

```json
[{ "id": "google", "name": "Google" }]
```

## Endpoint

`GET /oauth/providers/{providerId}/authorize`

## Returned Message

Status: `200 OK`

```json
{
  "url": "https://accounts.google.com/o/oauth2/v2/auth?...",
  "state": "<signed, single-use, expires in 10 minutes>",
  "codeVerifier": "<PKCE verifier, keep client-side>"
}
```

## Error Messages

| Status | Cause |
| --- | --- |
| `404` | Unknown or disabled `providerId`. |

## Endpoint

`POST /oauth/{providerId}/login` and `POST /oauth/{providerId}/register`

## Parameters

| Parameter | Location | Mandatory | Description |
| --- | --- | --- | --- |
| `providerId` | Path | Yes | Provider id from `GET /oauth/providers`. |
| `code` | Body | Yes | Authorization code from the provider redirect. |
| `state` | Body | Yes | State returned by the authorize endpoint. |
| `codeVerifier` | Body | Yes | PKCE verifier returned by the authorize endpoint. |
| `username` | Body | No | Register only. Defaults to the provider display name, then the email local part. |

## Returned Message

Status: `200 OK`, same body as `POST /login`.

## Error Messages

| Status | Cause |
| --- | --- |
| `400` | Malformed body. |
| `413` | Body over 16 KiB. |
| `401` | `UNAUTHORIZED`: `state` invalid, expired, issued for another provider, already used, or not issued with this `codeVerifier` (message `invalid, expired or already used oauth state`); or the provider rejected the code (`oauth authentication failed`). Restart the flow. |
| `403` | `FORBIDDEN`: the provider does not report the email as verified. |
| `404` | `OAUTH_PROVIDER_NOT_FOUND`: unknown provider. `OAUTH_ACCOUNT_NOT_FOUND`: (login) no account linked to this identity. |
| `409` | (register) `OAUTH_ACCOUNT_ALREADY_EXISTS`: the identity is already linked, including when two registrations of the same identity run at once (one succeeds, the other gets this). `EMAIL_ALREADY_EXISTS`: the email belongs to another account. |
| `429` | (register) Too many account creations from this IP (see "Brute-force protection"), with `Retry-After`. |

## Brute-force protection

Login, refresh and logout check a secret, so each attempt counts against two limits: per account
(the email for login, the `sessionId` for refresh and logout) and per client IP (shared by the
three routes). An account gets 5 free attempts, an IP 30; past that, each further failure makes
the key wait 1 s, then 2 s, 4 s... up to 15 minutes. While a key waits, its requests answer
`429 RATE_LIMIT_EXCEEDED` with `Retry-After` (seconds) without the password or token being
checked. A successful login clears the account's count and does not count against the IP; an
unknown email is counted exactly like an existing one, so a 429 tells nothing about the account.
A key with no attempt for an hour is forgotten.

The client IP is the `X-Client-IP` header set by the gateway, trusted only from the peers in
`AUTH_TRUSTED_PROXIES`; any other caller is identified by its TCP peer. Each failure and each
refusal is logged (`auth: login failed email="..." ip="..."`), never with the password or token.

## Login and register

## Endpoint

`POST /register` and `POST /login`

## Parameters

| Parameter | Location | Mandatory | Description |
| --- | --- | --- | --- |
| `email` | Body | Yes | Trimmed and lower-cased. Register: a bare address (`local@domain.tld`, no display name), at most 254 bytes, not already registered in any letter case. |
| `password` | Body | Yes | Register: 8 to 72 bytes (bcrypt's limit), never trimmed. |
| `username` | Body | Register | 1 to 50 characters once trimmed, no control characters. |

## Returned Message

`POST /login`: `200 OK`

```json
{ "token": "<access token>", "sessionId": "<id>", "refreshToken": "<refresh token>", "expiresAt": "YYYY-MM-DDThh:mm:ssZ" }
```

`POST /register`: `201 Created`, and no session: the account can log in once its email is
confirmed (see "Email verification").

```json
{ "emailVerificationRequired": true }
```

## Error Messages

| Status | Code | Cause |
| --- | --- | --- |
| `400` | `VALIDATION_ERROR` | Malformed body, unknown field, or data after the JSON object. |
| `400` | `INVALID_EMAIL`, `INVALID_PASSWORD`, `INVALID_USERNAME` | (register) The field breaks the rule above; the message says which rule. |
| `401` | `UNAUTHORIZED` | (login) Wrong email or password, the same answer for both, in the same time (an unknown email is checked against a dummy hash). |
| `403` | `EMAIL_NOT_VERIFIED` | (login) Right password, but the email is not confirmed yet. Only answered after a password match. |
| `429` | `RATE_LIMIT_EXCEEDED` | (login) Too many failed attempts on the email or from the IP. (register) Too many registrations from the IP. Retry after `Retry-After` seconds. |
| `409` | `EMAIL_ALREADY_EXISTS` | (register) The email is taken, also when a concurrent registration of the same address won. |
| `413` | `PAYLOAD_TOO_LARGE` | Body over 16 KiB. |

## Email verification

A password registration creates an account that cannot log in yet, and emails the address a
link valid 24 hours: `AUTH_EMAIL_VERIFICATION_URL?token=<token>`. Opening it confirms the email;
the account can then log in. OAuth accounts need no confirmation (the provider vouches for the
email), and neither do accounts created before verification existed.

A registration whose link expired unused frees its address: registering it again deletes the
unconfirmed account. While the link is valid, the address stays taken (`409`).

Account creation (`POST /register` and `POST /oauth/{providerId}/register` together) is limited
per client IP: 5, then a delay of 1 minute doubling per registration up to an hour, until the IP
has not registered for a day. Every registration counts, except one refused for an invalid field
or a server error.

## Endpoint

`GET /verify-email?token=<token>`: the link of the email, opened in a browser. Answers a short
HTML page: `200` confirmed, `400` link invalid, used, replaced or expired, `429` too many failed
attempts from the IP.

`POST /verify-email` with `{ "token": "<token>" }`: the same for an app handling the link
itself. `204`, `400 INVALID_VERIFICATION_TOKEN`, `429 RATE_LIMIT_EXCEEDED`.

`POST /verify-email/resend` with `{ "email": "<address>" }`: sends a new link (the previous one
stops working) if the address has an unconfirmed password account. Always `202 Accepted`, so it
tells nothing about the address. Limited like account creation, per IP and per address
(`429`).

Wrong tokens count against the per-IP limit of login.

## Refresh and logout

A session lives 90 days from its creation (the `expiresAt` returned by login and register), and
refreshing never extends it: past `expiresAt` the user logs in again. Each refresh rotates the
refresh token: the response carries a new one and the previous one is retired. A retired token
presented again (to refresh or to log out) means it was copied, so the whole session is revoked
and its current token stops working too.

## Endpoint

`POST /refresh` and `POST /logout`

## Parameters

| Parameter | Location | Mandatory | Description |
| --- | --- | --- | --- |
| `sessionId` | Body | Yes | `sessionId` returned by login or register. |
| `refreshToken` | Body | Yes | The session's latest refresh token. |

Logout proves the session with its refresh token rather than an access token, so it still works
once the 15-minute access token has expired.

## Returned Message

`POST /refresh`: `200 OK`

```json
{ "token": "<access token>", "refreshToken": "<new refresh token>", "expiresAt": "YYYY-MM-DDThh:mm:ssZ" }
```

`expiresAt` is the session's, unchanged by the refresh.

`POST /logout`: `204 No Content`; the session is deleted. Logging out of a session that is
unknown, already revoked or expired also answers `204`. Access tokens already issued stay valid
until they expire (15 minutes at most).

## Error Messages

| Status | Cause |
| --- | --- |
| `400` | Malformed body. |
| `413` | Body over 16 KiB. |
| `429` | `RATE_LIMIT_EXCEEDED`: too many failed attempts on the session or from the IP; retry after `Retry-After` seconds. |
| `401` | `invalid session` (refresh: unknown or revoked session), `invalid token` (not the session's refresh token; the session is untouched), `session expired` (refresh: past `expiresAt`; the session is deleted), `refresh token reused, session revoked`. All mean: log in again. |

## Sessions

The caller's own refresh sessions (one per login). Every route requires
`Authorization: Bearer <access token>` and acts on the token's user only: no route takes a user
ID. A session of another user answers `404`, like a missing one. Responses never carry the
refresh token or its hash.

### Endpoint

`GET /sessions`

### Returned Message

Status: `200 OK`, a bare array (empty when the user has no session):

```json
[{ "id": "8d6c...", "createdAt": "YYYY-MM-DDThh:mm:ssZ", "expiresAt": "YYYY-MM-DDThh:mm:ssZ" }]
```

### Endpoint

`GET /sessions/{sessionId}`

### Returned Message

Status: `200 OK`, one session object as above.

### Endpoint

`DELETE /sessions/{sessionId}`

Revokes the session: its refresh token stops working. The current access token stays valid until
it expires.

### Returned Message

Status: `204 No Content`, empty body.

### Error Messages

| Status | Code | Cause |
| --- | --- | --- |
| `401` | `UNAUTHORIZED` | No `Authorization: Bearer` header. |
| `401` | `INVALID_TOKEN` | Invalid or expired access token (the gateway answers `TOKEN_EXPIRED` first for an expired one). |
| `404` | `SESSION_NOT_FOUND` | Unknown session, or one that belongs to another user. |
| `500` | `INTERNAL` | Database failure. |
