# auth-service

`auth-service` is the authentication and authorization service of the platform.

## Run

```bash
go run ./services/auth-service
```

Default port: `3001`

Access tokens are signed with `AUTH_JWT_PRIVATE_KEY` (Ed25519); the gateway and
user-data-service verify them with the matching `AUTH_JWT_PUBLIC_KEY`. Print a new pair with:

```bash
go run ./services/auth-service generate-jwt-key
```

Database ownership: `auth-service` owns `AUTH_DATABASE_URL`, which should target its dedicated `overdrive_auth` database locally.

## Routes

### Get Service Health (`GET /health`)
#### Response:
```json
{
    "status": "ok",
    "service": "auth-service"
}
```

### List the caller's sessions (`GET /sessions`)
Requires `Authorization: Bearer <access token>`; the user comes from the token.
#### Response:
```json
[
    {
        "id": "4caffeeb-91b3-4112-a73e-f7f495383109",
        "createdAt": "YYYY-MM-DDThh:mm:ss.sssZ",
        "expiresAt": "YYYY-MM-DDThh:mm:ss.sssZ"
    }
]
```

### Get one of the caller's sessions (`GET /sessions/{sessionId}`)
Same object as above; `404 SESSION_NOT_FOUND` for an unknown session or another user's.

### Revoke one of the caller's sessions (`DELETE /sessions/{sessionId}`)
`204 No Content`; `404 SESSION_NOT_FOUND` for an unknown session or another user's.

### Register User (`POST /register`)
Answers `201 {"emailVerificationRequired": true}` and emails a confirmation link: the account
can log in once it is followed (`403 EMAIL_NOT_VERIFIED` before). See `doc/endpoint.md`,
"Email verification", for `GET`/`POST /verify-email` and `POST /verify-email/resend`.
#### Body:
```json
{
    "email": "hello@test.com",
    "password": "bonjour123",
    "username": "Hello Test"
}
```
#### Response (`201 Created`):
```json
{
    "emailVerificationRequired": true
}
```
The email is trimmed and lower-cased and must be a valid address not already registered (in any
case: `409 EMAIL_ALREADY_EXISTS`); the password is 8 to 72 bytes; the username 1 to 50
characters once trimmed. An invalid field answers `400 INVALID_EMAIL`, `INVALID_PASSWORD` or
`INVALID_USERNAME`.

### Login User (`POST /login`)
#### Body:
```json
{
    "email": "hello@test.com",
    "password": "bonjour123"
}
```
#### Response:
```json
{
    "token": "<token>",
    "refreshToken": "<refresh_token>",
    "sessionId": "<session_id>",
    "expiresAt": "YYYY-MM-DDThh:mm:ss.sssZ"
}
```

### Refresh Token (`POST /refresh`)
#### Body:
```json
{
    "sessionId": "<session_id>",
    "refreshToken": "<refresh_token>"
}
```
#### Response:
```json
{
    "token": "<token>",
    "refreshToken": "<refresh_token>",
    "expiresAt": "YYYY-MM-DDThh:mm:ss.sssZ"
}
```

Rotates the refresh token. The session's `expiresAt` (90 days after login) never moves; a
refresh token presented again after its rotation revokes the session.

### Logout (`POST /logout`)
#### Body:
```json
{
    "sessionId": "<session_id>",
    "refreshToken": "<refresh_token>"
}
```
#### Response:
`204 No Content`: the session is revoked.
