# OverDrive Backend - Getting Started

This is a from-scratch walkthrough for someone who has never touched this repo: how
to start the backend, load a real F1 race into it, and read that data back out.

It assumes you have `git`, `docker`, `docker compose` and `go` (1.27+: the Go workspace and every
module declare `go 1.27`) installed, and that you've cloned the repo and are running commands from its root.

## 1. What you're starting

The backend is a set of small Go services plus a gateway that sits in front of them:

| Service | Port | What it does |
| --- | ---: | --- |
| `gateway` | `3000` | Single public entrypoint. Everything a client (mobile/AR app, or you) talks to goes through here. |
| `auth-service` | `3001` | Registration, login, refresh, and session records. |
| `user-data-service` | `3002` | AR/VR layout presets of each user (`/presets`, user JWT required). |
| `championship-service` | `3003` | Championship metadata: championships, events, sessions, drivers, teams, standings. |
| `race-data-service` | `3004` | Live race data and telemetry: laps, positions, stints, pit stops, weather, radio, race control, speed/engine/location samples. |
| `ingestion-service` | `3005` | Pulls raw data from the OpenF1 public API and pushes it into the two services above. |
| `postgres` | `5432` | One database per service (`overdrive_championship`, `overdrive_race_data`, ...). |

## 2. Start the stack

First, create the root `.env` from the template:

```bash
cp .env.template .env
```

Every secret ships empty: fill `POSTGRES_PASSWORD`, `GATEWAY_AUTH_TOKEN` and
`INTERNAL_INGESTION_TOKEN`, generating each value with:

```bash
openssl rand -hex 32
```

and the access-token key pair `AUTH_JWT_PRIVATE_KEY` / `AUTH_JWT_PUBLIC_KEY`, whose two lines
this prints, ready to paste:

```bash
go run ./services/auth-service generate-jwt-key
```

There is deliberately no default: the services refuse to start when a key is missing or not an
Ed25519 key of the right kind, or `INTERNAL_INGESTION_TOKEN` is missing or shorter than 32 bytes, and a **new** Postgres volume
refuses an empty password. The failing container exits and `docker compose up` stops with
`dependency failed to start` until the `.env` is complete.

**Upgrading an existing checkout.** Postgres only reads `POSTGRES_PASSWORD` when it creates its
volume: an existing `overdrive-postgres-data` volume keeps the password it was created with.
After pulling this change:
1. Add `INTERNAL_INGESTION_TOKEN` to your `.env`. Replace `AUTH_JWT_SECRET`, no longer used,
   with `AUTH_JWT_PRIVATE_KEY` and `AUTH_JWT_PUBLIC_KEY` (see above), also in
   `services/*/.env` and `gateway/.env` if you run services outside Compose. Users must log in
   again or refresh: access tokens signed with the old secret are refused.
2. To change the database password, either keep your data and update it in place before
   restarting (replace `postgres` with your `POSTGRES_USER` if you changed it):
   ```bash
   docker compose up -d postgres
   docker compose exec postgres psql -U postgres -c "ALTER USER postgres PASSWORD '<new value from .env>'"
   docker compose up -d --build
   ```
   or start from an empty database (all data lost, re-ingest afterwards):
   `docker compose down -v && docker compose up -d --build`.
3. The services now run from images that contain no `.env` file: Google sign-in settings come
   from the root `.env` (`GOOGLE_OAUTH_*`), not from `services/auth-service/.env`. For the same
   reason, the optional tuning variables a service reads (`SHUTDOWN_TIMEOUT`,
   `REPLAY_MAX_CONCURRENT`, `REPLAY_CACHE_MAX_CONCURRENT`, `RACE_CONTROL_MAX_WAITERS`,
   `RACE_CONTROL_MAX_WAITERS_PER_SESSION`, `OPENF1_MAX_RESPONSE_BYTES`, ...) no longer come from
   `services/<service>/.env` under Compose: they keep their defaults unless added to that
   service's `environment:` in `docker-compose.yml`. This also holds with the development
   override: a variable Compose sets, even to an empty value (`GOOGLE_OAUTH_*`), wins over the
   service's `.env` file.
4. The backend no longer stores video links (`Session.broadcastUrl`, table
   `SessionDriverBroadcast`, placeholder values only). On a database that already holds them,
   `db push` refuses to drop them: `championship-dbsync` and `race-data-dbsync` exit with a data
   loss warning and the services do not start. Run once per service, on a development database
   only, then start again:
   ```bash
   docker compose run --rm championship-dbsync go run github.com/steebchen/prisma-client-go \
     db push --schema resources/schema.prisma --skip-generate --accept-data-loss
   docker compose run --rm race-data-dbsync go run github.com/steebchen/prisma-client-go \
     db push --schema resources/schema.prisma --skip-generate --accept-data-loss
   docker compose up -d --build
   ```
   Never add the flag to `docker-compose.yml`. When deploying services one by one, update
   `race-data-service` before `ingestion-service`: an older one ignores the `merge` write mode of
   live batches and would replace the session's rows.
5. Gaps, intervals and pit durations stored before this change keep their old values (gaps cut to
   whole seconds, interval to the car ahead empty) until their sessions are ingested again.

Only the gateway (`3000`) is reachable from the network; the service ports (`3001`-`3005`) and
Postgres (`5432`) only answer on `localhost`.

Then, from the repo root:

```bash
docker compose up -d --build
```

This builds the production images (one per binary, non-root, no source code inside), starts
Postgres, runs the four Prisma schema sync jobs, then starts all five
services and `gateway` in the right order (each waits for its dependencies to be
healthy). To run from the mounted sources instead, add the development override:
`docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d`.

A fresh clone needs nothing more: the generated Prisma clients are not committed, the images
generate them at build time and the development override at each start. The schema sync jobs
and the development override run as your host user (`HOST_UID`/`HOST_GID` in `.env`, default
`1000:1000`), so the files they write into the repository are not owned by root.

If `5432` or `3000` is already taken on your machine, see "Port already in use" in the
troubleshooting section.

Every example below calls the gateway through `$GW`. Set it once per shell (change the port if
you moved `GATEWAY_HOST_PORT`):

```bash
GW=http://localhost:3000
```

Check everything is up:

```bash
docker compose ps
curl -fsS $GW/health
```

`$GW/health` is the gateway's own liveness check - it doesn't
require authentication (data routes do, see below).

## 3. Get your tokens

Data routes (`/v1/championship`, `/v1/race-data`, `/v1/presets`) need a **user access
token**, kept in `$TOKEN` for the examples. The register, email verification and login routes
are public. Create an account:

```bash
curl -s -X POST $GW/v1/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"dev@example.com","password":"dev-password","username":"Dev"}'
```

It answers `{"emailVerificationRequired":true}`: the account can log in once its email is
confirmed. With `AUTH_SMTP_HOST` empty (the development default) no email is sent; auth-service
writes it, with the link, to its log instead. Confirm the address with the link's token (the email is sent in
the background: if `VERIFY_TOKEN` comes out empty, wait a second and run the block again):

```bash
VERIFY_TOKEN=$(docker compose logs --no-log-prefix auth-service \
  | grep -o 'verify-email?token=[^[:space:]]*' | tail -1 | cut -d= -f2-)
curl -s -o /dev/null -w '%{http_code}\n' -X POST $GW/v1/auth/verify-email \
  -H 'Content-Type: application/json' -d "{\"token\":\"$VERIFY_TOKEN\"}"
```

`204` means confirmed. A `409 EMAIL_ALREADY_EXISTS` at register means the account already
exists (the database volume survived a restart): skip to the login. Then log in and keep the token (15 minutes; log in again, or call
`POST /v1/auth/refresh` with the returned `sessionId` and `refreshToken`, to get a new one):

```bash
TOKEN=$(curl -s -X POST $GW/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"dev@example.com","password":"dev-password"}' | jq -r .token)
```

Ingestion (`/v1/ingestion`) is reserved to administrators. From a script, use the
`GATEWAY_AUTH_TOKEN` value of the root `.env` (never put it in a client app):

```bash
GATEWAY_TOKEN=$(grep '^GATEWAY_AUTH_TOKEN=' .env | cut -d= -f2-)
```

An account can also be promoted to `admin` (see `docs/security.md`); its next login then
returns a token accepted on `/v1/ingestion`.

## 4. Load a real race into the database

The backend doesn't come with any data - you ingest a race from the
[OpenF1](https://openf1.org) public API by calling `ingestion-service` (through the
gateway, under the `/v1/ingestion` prefix). You need an OpenF1 `meeting_key` and
`session_key` for the race you want (the OpenF1 API docs/website let you look these
up; the example below is the 2025 Chinese Grand Prix race).

**Step 1 - catalog, standings, and most race data in one call.** If you omit the
`resources` field entirely, the service ingests everything in the correct
dependency order automatically:

```bash
curl -X POST $GW/v1/ingestion/providers/openf1/ingestions \
  -H "Authorization: Bearer $GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
        "meeting_key": 1255,
        "session_key": 9998,
        "resources": ["meetings","sessions","drivers","championship_drivers","championship_teams","session_result","starting_grid","laps","position","intervals","stints","pit","weather","team_radio","overtakes","race_control"],
        "dispatch": true
      }'
```

`car_data` and `location` are deliberately left out here - OpenF1 rejects requests
for those two resources across an entire session for every driver at once
("you're likely asking for too much data"). They must be requested one driver at a
time.

**Step 2 - find out which drivers are in the session** (now that `drivers` has been
ingested):

```bash
SESSION_ID="openf1:session:9998"
curl -s -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/championship/sessions/$SESSION_ID/drivers"
```

Session and driver IDs are **not** the raw OpenF1 numbers - the backend builds its
own stable IDs, always in the form `openf1:session:<session_key>` and
`openf1:f1:driver:<driver_number>`. Read them from an actual response rather than
guessing.

**Step 3 - ingest `car_data`/`location` one driver at a time:**

```bash
for driver in $(curl -s -H "Authorization: Bearer $TOKEN" \
    "$GW/v1/championship/sessions/$SESSION_ID/drivers" \
    | grep -o '"driverNumber":[0-9]*' | grep -o '[0-9]*'); do
  echo "ingesting driver $driver..."
  curl -X POST $GW/v1/ingestion/providers/openf1/ingestions \
    -H "Authorization: Bearer $GATEWAY_TOKEN" \
    -H 'Content-Type: application/json' \
    -d "{\"meeting_key\":1255,\"session_key\":9998,\"driver_number\":$driver,\"resources\":[\"car_data\",\"location\"],\"dispatch\":true}"
done
```

This loop takes a while - one HTTP round trip to OpenF1 per driver, per resource.
That's expected; it's bounded by the external API, not your machine.

## 5. Read the race back out

Everything below goes through the gateway with the same `Authorization` header.
Replace `$SESSION_ID` / driver number `63` with whatever you actually ingested.

**Championship metadata:**

```bash
curl -H "Authorization: Bearer $TOKEN" $GW/v1/championship/championships

curl -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/championship/sessions/$SESSION_ID/standings"

curl -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/championship/drivers/63/profile?championshipCode=f1"
```

**Live race data:**

```bash
curl -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/race-data/sessions/$SESSION_ID/race/laps?driverNumber=63"

curl -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/race-data/sessions/$SESSION_ID/race/stints"

curl -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/race-data/sessions/$SESSION_ID/race/weather"
```

**Telemetry:**

```bash
curl -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/race-data/sessions/$SESSION_ID/drivers/63/telemetry/speed"
```

**Race control, as a long-poll:** this call blocks (up to 30 seconds) until a new
race control event arrives, then returns and closes. Call it again to wait for the
next one - that's the intended usage pattern, not a bug if it "hangs" for a while:

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" \
  "$GW/v1/race-data/sessions/$SESSION_ID/race/control"
```

All responses are JSON, camelCase fields, and lists come back as plain arrays
(`[...]`, never wrapped in `{"count": ..., "data": [...]}`).

## 6. Browse the database directly (optional)

Each service has its own Postgres database. To browse them visually with Prisma
Studio (needs Node.js: the script runs `npx prisma@<version>` with the same Prisma version
as the schema sync jobs):

```bash
tools/prisma.sh championship studio --port 5555
tools/prisma.sh race-data studio --port 5556
```

Then open `http://localhost:5555` and `http://localhost:5556` in a browser.

## 7. Run one service outside Docker (optional)

To debug a service or the gateway with `go run`, keep Postgres and the other services in
Compose and run that one binary on the host. Every command runs **from the repository root**:
the binaries look for `.env` files relative to the current directory.

1. Start Postgres and push the service's schema (the `*-dbsync` job starts Postgres too), then
   stop the Compose container of the service you are replacing so its port is free:
   ```bash
   docker compose up -d auth-dbsync
   docker compose stop auth-service
   ```
2. Generate its Prisma client (auth, user-data, championship and race-data only), once after a
   clone, a branch switch or a schema change:
   ```bash
   (cd services/auth-service && go run github.com/steebchen/prisma-client-go generate --schema resources/schema.prisma)
   ```
3. Create its own `.env` from its template and fill the database URL with `POSTGRES_USER` /
   `POSTGRES_PASSWORD` from the root `.env` (and `POSTGRES_HOST_PORT` if you changed it):
   ```bash
   cp services/auth-service/.env.template services/auth-service/.env
   ```
   A service also reads the root `.env`, loaded first: any key it holds wins over the service
   file, **even with an empty value**. The secrets (`AUTH_JWT_PRIVATE_KEY`, `AUTH_JWT_PUBLIC_KEY`,
   `INTERNAL_INGESTION_TOKEN`) come from there; the service file adds its own port, database URL
   and upstream URLs. A key the root template ships empty must be filled in the root `.env` or
   exported: for auth-service, `AUTH_EMAIL_VERIFICATION_URL` (e.g.
   `http://localhost:3001/verify-email`), otherwise it stops at startup on an empty URL.
4. Run it:
   ```bash
   go run ./services/auth-service
   ```

The gateway reads only `gateway/.env`, not the root one: copy `gateway/.env.template` to
`gateway/.env`, fill `GATEWAY_AUTH_TOKEN` and `AUTH_JWT_PUBLIC_KEY` with the values of the root
`.env`, stop the Compose gateway (`docker compose stop gateway`) and run `go run ./gateway`. Its
default upstream URLs (`http://localhost:3001` to `3005`) reach the services whether they run
in Compose (published on `127.0.0.1`) or on the host.

The containers left in Compose cannot reach a binary on the host: they call each other by
service name (`http://championship-service:3003`), and the one you stopped is gone. A service run
on the host therefore answers only on its own `localhost` port. To call it through the gateway,
run the gateway on the host as well; and run on the host every service that calls it too
(race-data and ingestion call championship, ingestion calls race-data), otherwise their calls
fail with `502` or `UPSTREAM_UNAVAILABLE`.

Variables exported in your shell win over every `.env` file, e.g.
`HTTP_PORT=3101 go run ./services/auth-service`.

## 8. Stop the stack

```bash
docker compose down
```

Data persists in a Docker volume (`overdrive-postgres-data`) between restarts -
`docker compose down -v` would also wipe it, `docker compose down` alone won't.

## Troubleshooting

- **A request to `/v1/...` returns `401`**: you forgot the `Authorization: Bearer $TOKEN`
  header, or the token is wrong. `TOKEN_EXPIRED` means the 15 minutes are over: log in
  again. The gateway token is refused on data routes (`INVALID_TOKEN`).
- **`/v1/ingestion` returns `403 FORBIDDEN`**: you sent a user token; use
  `$GATEWAY_TOKEN` or an `admin` account's token.
- **`docker compose up` stops with `dependency failed to start`**: a required secret is
  missing or too short (`docker compose logs <service>` names it), or the Postgres password
  in `.env` no longer matches the existing volume - see "Upgrading an existing checkout".
- **A curl call to `car_data`/`location` fails with `422` / "too much data"**: you
  didn't scope it to one `driver_number` - see step 4.
- **You changed some Go code and it's not reflected**: the default stack runs images
  built from the code at `--build` time: rebuild with `docker compose up -d --build
  <service-name>`. With the development override the binary is built at container start, so
  `docker compose restart <service-name>` is enough (no hot reload).
- **A service seems stuck on startup**: check `docker compose logs -f <service>` -
  healthchecks have a 60s grace period before Compose gives up on them.
- **Port already in use** (`Bind for 127.0.0.1:5432 failed: port is already allocated`, or
  `address already in use`): something on your machine already listens on that port, usually a
  local Postgres on `5432` or another dev server on `3000`. Either stop it (`sudo systemctl stop
  postgresql` on most Linux distributions), or move the published port in your root `.env`,
  which git ignores, never in `docker-compose.yml`:
  ```env
  POSTGRES_HOST_PORT=5433
  GATEWAY_HOST_PORT=3100
  ```
  then `docker compose up -d`. Only the host side changes: the services still reach Postgres on
  `postgres:5432` inside Compose. `tools/prisma.sh` follows `POSTGRES_HOST_PORT`; a service run
  with `go run` needs the new port in its database URL, and the examples then need
  `GW=http://localhost:3100`. The verification links of the emails follow
  `AUTH_EMAIL_VERIFICATION_URL`: set it to `http://localhost:3100/v1/auth/verify-email` too.
- **`permission denied` on `resources/db` or `go.work.sum`, or files owned by root in the
  repository**: they were written by containers that ran as root before the schema jobs and the
  development override switched to your user. Give them back once:
  `sudo chown -R "$(id -u):$(id -g)" .`. If your user is not `1000:1000`, set `HOST_UID` and `HOST_GID`
  in the root `.env` (`id -u`, `id -g`).
- **`package .../resources/db is not in std`** with `go run` or `go build` on the host: the
  service's Prisma client is not generated, see step 2 of "Run one service outside Docker".
