# auth-service database reference

## Overview

This database supports account identity, sign-in and refresh-session storage for `auth-service`:

- `User` for account identity data (a password account or an OAuth account)
- `OAuthAccount` for the provider identities linked to an account
- `AuthSession` and `RotatedRefreshToken` for the refresh-token session lifecycle
- `EmailVerification` for the pending email confirmations of password accounts
- `UsedOAuthState` for the OAuth `state` values already presented

## Relationships

- `User` `1 -> N` `AuthSession`, `User` `1 -> N` `OAuthAccount`, `User` `1 -> N` `EmailVerification`
- `AuthSession` `1 -> N` `RotatedRefreshToken`
- deleting a `User` cascades to its sessions, OAuth accounts and email verifications; deleting a
  session cascades to its rotated tokens
- `UsedOAuthState` has no relation

## Entity reference

### `User`

| Field | Type | Required | Constraints | Description | Example |
| --- | --- | --- | --- | --- | --- |
| `id` | `String` | Yes | Primary key, UUID, default generated | Unique identifier of the user account | `550e8400-e29b-41d4-a716-446655440000` |
| `email` | `String` | Yes | Unique, `varchar(255)` | Login email used to identify the user | `driver@example.com` |
| `displayName` | `String` | Yes | `varchar(50)` | Public display name shown in the platform | `Max Verstappen` |
| `passwordHash` | `String` | No | Nullable | bcrypt hash of the password, never the raw password. `null` for an account created through OAuth, which has no password and cannot use `POST /login` | `$2a$10$...` |
| `role` | `UserRole` (`user`, `admin`) | Yes | Default `user` | Access level issued in the `role` claim of the access token; changed by hand only (`docs/security.md`) | `user` |
| `emailVerified` | `Boolean` | Yes | Default `true` | `false` only for a password account whose email is not confirmed yet (it cannot log in). The default covers OAuth accounts and accounts created before verification existed | `true` |
| `createdAt` | `DateTime` | Yes | Default `now()` | Account creation timestamp | `YYYY-MM-DDThh:mm:ssZ` |
| `updatedAt` | `DateTime` | Yes | Auto-updated | Last modification timestamp for the user record | `YYYY-MM-DDThh:mm:ssZ` |

### `AuthSession`

| Field | Type | Required | Constraints | Description | Example |
| --- | --- | --- | --- | --- | --- |
| `id` | `String` | Yes | Primary key, UUID, default generated | Unique identifier of the authentication session | `b7a2f6c4-4d22-4f7b-94a7-2d10e6dbd900` |
| `userID` | `String` | Yes | Foreign key to `User.id`, indexed, cascade delete | Owner of the refresh session | `550e8400-e29b-41d4-a716-446655440000` |
| `refreshTokenHash` | `String` | Yes | None | Hashed refresh token stored for verification and rotation | `$2a$10$...` |
| `expiresAt` | `DateTime` | Yes | None | Absolute expiration of the session: `createdAt` + 90 days, never extended by a refresh | `YYYY-MM-DDThh:mm:ssZ` |
| `createdAt` | `DateTime` | Yes | Default `now()` | Session creation timestamp | `YYYY-MM-DDThh:mm:ssZ` |

### `OAuthAccount`

A provider identity linked to an account, created by `POST /oauth/{providerId}/register`. `POST /oauth/{providerId}/login` finds the account through it.

| Field | Type | Required | Constraints | Description | Example |
| --- | --- | --- | --- | --- | --- |
| `id` | `String` | Yes | Primary key, UUID, default generated | Unique identifier of the link | `3f1c2a9e-8b4d-4c1e-9f0a-6d2b7e5c4a11` |
| `userID` | `String` | Yes | Foreign key to `User.id`, indexed, cascade delete | Account the identity signs in to | `550e8400-e29b-41d4-a716-446655440000` |
| `provider` | `ProviderType` | Yes | Unique together with `providerSubject` | Provider of the identity | `GOOGLE` |
| `providerSubject` | `String` | Yes | Unique together with `provider` | The provider's stable user ID (its `sub` claim), never the email | `109876543210987654321` |
| `createdAt` | `DateTime` | Yes | Default `now()` | Time the identity was linked | `YYYY-MM-DDThh:mm:ssZ` |
| `updatedAt` | `DateTime` | Yes | Auto-updated | Last modification of the link | `YYYY-MM-DDThh:mm:ssZ` |

### `ProviderType`

| Value | Stored as | Description |
| --- | --- | --- |
| `GOOGLE` | `Google` | Google sign-in (provider ID `google` in the routes) |

### `RotatedRefreshToken`

A refresh token retired by a rotation. Presenting it again revokes its session (reuse detection).

| Field | Type | Required | Constraints | Description | Example |
| --- | --- | --- | --- | --- | --- |
| `tokenDigest` | `String` | Yes | Primary key | SHA-256 (hex) of the retired refresh token | `9f86d081884c7d65...` |
| `sessionID` | `String` | Yes | Foreign key to `AuthSession.id`, indexed, cascade delete | Session the token belonged to | `b7a2f6c4-4d22-4f7b-94a7-2d10e6dbd900` |
| `createdAt` | `DateTime` | Yes | Default `now()` | Time of the rotation | `YYYY-MM-DDThh:mm:ssZ` |

### `EmailVerification`

A pending email confirmation, sent at registration or on a resend. A user has at most one: a new one replaces it; confirming deletes it.

| Field | Type | Required | Constraints | Description | Example |
| --- | --- | --- | --- | --- | --- |
| `tokenDigest` | `String` | Yes | Primary key | SHA-256 (hex) of the token in the emailed link | `2c26b46b68ffc68f...` |
| `userID` | `String` | Yes | Foreign key to `User.id`, indexed, cascade delete | Account to confirm | `550e8400-e29b-41d4-a716-446655440000` |
| `expiresAt` | `DateTime` | Yes | None | End of validity of the link (24 hours after sending) | `YYYY-MM-DDThh:mm:ssZ` |
| `createdAt` | `DateTime` | Yes | Default `now()` | Time the link was sent | `YYYY-MM-DDThh:mm:ssZ` |

### `UsedOAuthState`

An OAuth `state` already presented to the login or register callback, so that it is accepted only once. It has no relation: the state is a signed token, valid 10 minutes, whose ID is recorded here when it is used.

| Field | Type | Required | Constraints | Description | Example |
| --- | --- | --- | --- | --- | --- |
| `id` | `String` | Yes | Primary key | The state's ID (its `jti` claim, random) | `q3Zk9wQ1XyQ0b2fP0bJx4A` |
| `expiresAt` | `DateTime` | Yes | Indexed | End of validity of the state; the row is useless after it | `YYYY-MM-DDThh:mm:ssZ` |
| `createdAt` | `DateTime` | Yes | Default `now()` | Time the state was used | `YYYY-MM-DDThh:mm:ssZ` |

## Constraints and indexes

| Item | Type | Description |
| --- | --- | --- |
| `User.email` | Unique constraint | Prevents duplicate accounts with the same email |
| `AuthSession.userID` | Index | Speeds up user-to-session lookups |
| `AuthSession.userID -> User.id` | Foreign key, cascade | Sessions are deleted with their user |
| `OAuthAccount (provider, providerSubject)` | Unique constraint | One provider identity links to one account only; two concurrent registrations of the same identity conflict |
| `OAuthAccount.userID -> User.id` | Foreign key, cascade, indexed | OAuth links are deleted with their account |
| `RotatedRefreshToken.tokenDigest` | Primary key | Two concurrent refreshes with the same token conflict: the second is treated as reuse |
| `RotatedRefreshToken.sessionID -> AuthSession.id` | Foreign key, cascade | Retired tokens are deleted with their session |
| `EmailVerification.userID -> User.id` | Foreign key, cascade | Pending confirmations are deleted with their account |
| `UsedOAuthState.id` | Primary key | A state presented twice, even by two requests at once, conflicts: the second is refused |
| `UsedOAuthState.expiresAt` | Index | Speeds up the deletion of expired rows |

## Notes

- `User` stores identity data; an account has either a password or one OAuth identity (the schema allows several identities per account, but no route links one to an existing account yet)
- `AuthSession` stores renewable authentication state
- an expired session is deleted when it is next presented to refresh; others can be cleaned independently using `expiresAt`
- `RotatedRefreshToken` grows by one row per refresh and is emptied with its session
- `UsedOAuthState` holds one row per OAuth callback for at most 10 minutes: each callback deletes the expired rows
