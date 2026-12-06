# Local stack

The `local` compose profile runs the full request path on one machine: the API,
all eight long-running worker roles, migrations, Postgres, PgBouncer and both
Redis instances. It exists so the load campaign and the game days exercise the
real services instead of mocks at the HTTP boundary.

## Requirements

- Docker with Compose v2
- Go (the stack generates a fixed development signing key with `cmd/genkey`)
- `k6` for the load campaign
- About 2.8 GB of free RAM; every service has a `mem_limit`

## Start

```bash
scripts/local-stack.sh up
```

The script wraps the canonical invocation, which you can also run directly:

```bash
docker compose --env-file .local/stack.env --profile local ps
```

`up` builds `storefront-backend:local`, generates `.local/jwt.env` once, starts
the profile, waits for the internal health endpoint, seeds `testdata/catalog.csv`
when the catalog is empty, creates the load fixtures, and runs the smoke check.

The smoke check covers:

- `GET :9090/healthz` and `:9090/readyz`
- `:9090/metrics` contains `http_requests_total`
- `GET :8080/api/v1/products?limit=5` returns products
- every worker metrics port `:9091`–`:9098` answers `/healthz`

## Fixtures

`scripts/bootstrap-fixtures.sh` writes `.local/load.env` and
`.local/users.json`. It creates:

- a customer, an admin, and 25 independent load users, each with an address
- one high-stock product for the mixed profile
- one 20-unit product for the flash sale
- one known-good order and a pending mock payment for the webhook profile

The files are mode 0600 and `.local/` is git-excluded. Re-running the bootstrap
is safe; it reuses users and creates a new order.

## Commands

| Command | What it does |
| --- | --- |
| `up` | build, start, seed, bootstrap, smoke |
| `down` | stop the stack, keep volumes |
| `reset` | stop the stack, delete volumes and fixtures |
| `seed` | seed the catalog if it is empty |
| `bootstrap` | recreate the load fixtures |
| `smoke` | check the API, metrics, catalog and workers |
| `status` | `docker compose ps` |
| `logs` | follow logs |
| `cleanup` | run the retention cleanup role once |
| `replay <from> <to>` | replay outbox events in an RFC3339 window |

## Notes

- The API listens on `:8080`; health, readiness, metrics and the OpenAPI document
  are on the internal listener `:9090`. This matches production, where only the
  internal listener is scraped.
- The local profile raises `RATE_LIMIT_GLOBAL_CAPACITY` and
  `RATE_LIMIT_AUTH_CAPACITY` so the load campaign measures the service. Rate
  limiting has its own middleware tests and game days.
- `PAYMENT_PROVIDER`, `ETIMS_MODE`, `ANALYTICS_MODE` and `DATASYNC_MODE` are
  `mock`. No sandbox credentials are used by the stack.
- The compose profile is a local analogue, not a staging or production topology.
  Cloud SQL HA, Kubernetes rollouts, admission control and provider sandboxes
  stay external.
