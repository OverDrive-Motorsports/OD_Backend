# auth-service architecture

## Service purpose

`auth-service` owns the user accounts and their sessions, and is the only component that issues
access tokens:

- password accounts: registration, email verification, login (bcrypt password hashes);
- OAuth sign-in (Google today; providers are pluggable): authorize, then login or register with
  the provider's authorization code;
- refresh sessions: one per login, 90 days, refresh token rotated at each refresh with reuse
  detection, logout, and the caller's own session list;
- access tokens: EdDSA (Ed25519) JWTs, 15 minutes, signed with `AUTH_JWT_PRIVATE_KEY` through
  `shared/authjwt.Signer`. The gateway and user-data-service verify them with the public key
  only;
- brute-force limits on login, refresh, logout and account creation.

Routes, payloads and error codes: `doc/endpoint.md`. Tables: `doc/db/database-reference.md`.

## Layout

The service follows the hexagonal layout of the repository: the HTTP adapter calls use cases
through ports, and the use cases reach the database, the OAuth providers and the mailer through
ports too.

- `main.go`: loads the configuration (`shared/bootstrap`), builds the signer from
  `AUTH_JWT_PRIVATE_KEY`, the Prisma client, the OAuth providers, the mailer and the limiters,
  wires them and serves. `go run ./services/auth-service generate-jwt-key` prints a new key
  pair instead of serving.
- `src/core/domain`: users, sessions, OAuth identities, email verification, registration rules
  and the domain errors (`errors.go`, plain sentinels; `src/adapters/http` maps them to
  `shared/apierror`).
- `src/core/ports`: interfaces of the use cases (`AuthQueryUseCase`, `SessionQueryUseCase`,
  `UserQueryUseCase`), of the repository (`SessionRepository`, users and sessions), of the OAuth
  providers (`OAuthProvider`), of the mailer (`Mailer`) and of the attempt limiter
  (`AttemptLimiter`).
- `src/core/usecases`:
  - `auth.usecase.go`: register, login, refresh, logout and token verification;
  - `oauth.usecase.go`: provider list, authorize (signed single-use `state` bound to the PKCE
    verifier), OAuth login and register;
  - `email_verification.usecase.go`: verification links, confirmation and resend;
  - `session.usecase.go`: the caller's own sessions;
  - `throttled_auth.usecase.go`: wraps the auth use case with the brute-force limits.
- `src/adapters/http`: routes, controllers, the strict JSON body decoding (16 KiB), the
  `requireUser` middleware of the session routes and the client IP resolution (`X-Client-IP`
  from `AUTH_TRUSTED_PROXIES` only).
- `src/adapters/repository/prisma`: users, sessions, rotated refresh tokens, OAuth accounts,
  email verifications and used OAuth states.
- `src/adapters/oauth`: the provider registry and the generic OAuth 2 provider (Google). A
  provider is enabled only when all its variables are set.
- `src/adapters/mail`: SMTP mailer, or a mailer writing to the log when `AUTH_SMTP_HOST` is
  empty (development only).
- `src/adapters/throttle`: in-memory attempt limiter (per account, per IP, per registration
  IP).

## Request flow

A password login, for example:

1. `src/adapters/http/auth.routes.go` registers `POST /login` behind the body size limit.
2. `AuthController.Login` decodes the body strictly and calls the use case through
   `ports.AuthQueryUseCase`.
3. `ThrottledAuthUseCase` checks the account and IP limits, then calls `AuthQueryUseCase.Login`.
4. The use case loads the user through the repository port, compares the bcrypt hash (an
   unknown email is compared against a dummy hash), creates the session and signs the access
   token with `shared/authjwt.Signer`.
5. A domain error is written with `apierror.Write`; a success is serialized as JSON.

The session routes go through `requireUser` first: it verifies the access token against the
service's own signing key (`AuthQueryUseCase.VerifyToken`, `shared/authjwt`) and passes the user ID from `sub` to the controller. No route takes a
user ID from the client.

## How to add a new endpoint

1. Add the domain model and error sentinels in `src/core/domain` if needed, and their mapping to
   `shared/apierror` in the controller.
2. Define or extend the interface in `src/core/ports`.
3. Implement the logic in `src/core/usecases`.
4. Add a controller method and register the route in `src/adapters/http`; a body goes through
   the size limit and the strict decoder.
5. Wire the new dependencies in `main.go`.
6. Document the route in `doc/endpoint.md` and, if it is public, in `gateway/ROUTES.md` and the
   gateway's public allow-list (`gateway/internal/config/routes_auth.go`).
