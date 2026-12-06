# Frontend handover — storefront API

**Audience:** the Nuxt 3 team building the storefront.
**Status:** the local backend, contract suite, security baseline, and load
harness are green. The API contract below is `v1`; treat it as frozen.
**Scope:** this document describes the backend you consume. There is no Nuxt or
Vue code in this repository.

---

## 1. Start the backend

Prerequisites: Docker, Go 1.26+, `make`, `jq`, and `curl`.

```bash
# From the repository root — one command builds the image, runs migrations,
# starts the API + 8 workers, seeds the catalog and demo fixture, creates load
# fixtures, and runs the smoke check.
make frontend

# Equivalent:
scripts/local-stack.sh up
```

The first run builds the image and takes a few minutes. Later runs are faster.
`make frontend`, `make demo`, and `make mock` are aliases for the same target.

### Ports

| Surface | URL | Notes |
| --- | --- | --- |
| Public API | `http://localhost:8080` | All `/api/v1/*` routes |
| ReDoc | `http://localhost:9090/api/v1/docs` | Internal listener |
| OpenAPI 3 YAML | `http://localhost:9090/api/v1/openapi.yaml` | Generate types from this |
| API health | `http://localhost:9090/healthz` | Liveness |
| API readiness | `http://localhost:9090/readyz` | DB + Redis checks |
| API metrics | `http://localhost:9090/metrics` | Prometheus |
| Worker metrics | `http://localhost:9091`–`:9098` | One per worker |
| Postgres | `localhost:5432` | User/password/db: `storefront` |
| PgBouncer | `localhost:6432` | App uses this pooler |
| Redis cache | `localhost:6379` | Ephemeral |
| Redis streams | `localhost:6380` | Durable event stream |

The docs and metrics listeners are **internal**. In production they are not
exposed on the public listener; do not hard-code them into browser code.

### Stack lifecycle

```bash
scripts/local-stack.sh status     # compose status
scripts/local-stack.sh logs       # follow logs
scripts/local-stack.sh smoke      # API + workers + catalog smoke test
scripts/local-stack.sh down       # stop, keep volumes
scripts/local-stack.sh reset      # stop and delete volumes + fixtures
scripts/local-stack.sh demo       # re-seed the frontend demo fixture
scripts/local-stack.sh bootstrap  # re-create load users/order/admin
```

Reset the stack if the schema or fixtures get into a weird state:

```bash
scripts/local-stack.sh reset
scripts/local-stack.sh up
```

---

## 2. Demo login and fixture

`make frontend` seeds one deterministic customer and writes
`.local/frontend.env` (git-ignored):

```bash
source .local/frontend.env
echo "$DEMO_EMAIL"              # demo@example.test
echo "$DEMO_PENDING_ORDER_ID"   # an unpaid PENDING_PAYMENT order
echo "$DEMO_PAID_ORDER_ID"      # a PAID order
```

| Field | Value |
| --- | --- |
| Email | `demo@example.test` |
| Password | `Demo-Password-123!` |
| Active cart | 2 line items |
| Pending order | `PENDING_PAYMENT`, payment window open |
| Paid order | `PAID`, with a succeeded mock payment |

These credentials are intentionally fixed and local-only. They are not
secrets and are never seeded outside the `local` profile.

Log in and keep the refresh cookie:

```bash
curl -sS -c /tmp/storefront-cookies.txt \
  -X POST http://localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"demo@example.test","password":"Demo-Password-123!"}' | jq
```

Response:

```json
{
  "access_token": "eyJhbGciOiJFZERTQSIsImtpZCI6ImtpZC1sb2NhbCJ9...",
  "user": {
    "id": "0193...",
    "email": "demo@example.test",
    "name": "Demo Shopper",
    "role": "customer",
    "is_email_verified": true,
    "created_at": "2026-12-06T18:07:00Z"
  }
}
```

Complete the pending order through the mock provider:

```bash
scripts/mock-pay.sh "$DEMO_PENDING_ORDER_ID"
```

This logs in as the demo user, initiates a card payment, and delivers the mock
provider's success webhook. It is the fastest way to exercise the paid path
without a real PSP.

If you would rather use your own account:

```bash
curl -sS -X POST http://localhost:8080/api/v1/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"you@example.test","password":"Correct-Horse-9!","name":"You"}'
```

Then log in the same way.

---

## 3. Authentication and JWTs

### What the backend issues

- `POST /api/v1/auth/login` → `200` with `access_token` in the JSON body and a
  `refresh_token` in an `HttpOnly` cookie.
- The access token is a short-lived **EdDSA-signed JWT**. The frontend never
  signs or mints one; it obtains one by logging in and refreshes it below.
- Local profile access TTL is **24h** (`JWT_ACCESS_TTL=24h`). The production
  default is **15m**; refresh TTL is 7 days.
- The refresh cookie is `HttpOnly`, `SameSite=Strict`, `Secure` outside local,
  and scoped to `Path=/api/v1/auth`. It is not readable from JavaScript.

### Sending the token

```http
Authorization: Bearer <access_token>
```

Treat the token as opaque. You do not need to decode it; do not put it in
`localStorage` if you can avoid it. Keep it in memory (Pinia) and for SSR in a
short-lived server-side store or the request context.

### Refresh on `401`

```http
POST /api/v1/auth/refresh
```

- No body.
- Send the refresh cookie: browser `fetch(..., { credentials: 'include' })`.
- Send an allowed `Origin` (the browser does this automatically). The backend
  checks `Origin`/`Referer` on refresh and logout; a missing or unlisted origin
  can produce `403 FORBIDDEN`.
- Response is the same shape as login: new `access_token` + rotated refresh
  cookie. The old refresh token is revoked on every successful rotation.
- Reusing an old refresh token revokes the whole token family and returns
  `401 TOKEN_REUSED`. Clear the session and send the user to login.

**Never retry a refresh in a loop.** A 401 from refresh is terminal.

### Logout

```http
POST /api/v1/auth/logout
```

Always returns `204` and clears the cookie. Revoke the local session state
regardless of the response.

### SSR notes

`SameSite=Strict` is correct for the browser, but it means the cookie is only
sent to the API origin, not automatically to your Nuxt server. Choose one:

1. **BFF proxy (recommended):** Nuxt server routes proxy `/api/*` to
   `http://localhost:8080`, forward the browser cookie and `Origin`, and keep
   the refresh token out of client JS.
2. **Client-side auth:** call the API directly from the browser with
   `credentials: 'include'`, keep the access token in memory, and refresh on
   401.
3. **Server-side session:** store the refresh token in an encrypted, HttpOnly
   session cookie owned by Nitro, and have Nitro call refresh.

Do not expose the refresh token to client JavaScript.

### CORS

Local allowed origins are:

- `http://localhost:3000` (Nuxt dev server)
- `http://localhost:5173` (Vite preview)

Set `CORS_ALLOWED_ORIGINS` to a comma-separated list to change them. Cookies
are allowed, `Idempotency-Key` is an allowed request header, and these response
headers are readable from cross-origin JavaScript:

`X-Request-ID`, `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `Retry-After`.

---

## 4. `Idempotency-Key` handling

### Where it is required

The backend requires `Idempotency-Key` on:

- `POST /api/v1/checkout`
- `POST /api/v1/orders/{id}/payments`
- `POST /api/v1/admin/orders/{id}/refunds`
- `POST /api/v1/admin/users/{id}/anonymise`

The middleware also honors the header on any `POST`/`PATCH` with an
authenticated user, but only those handlers fail when it is absent.

### Rules

- Generate a new **UUID v4** for a new user intent. Do not reuse a key across
  different payloads.
- Persist the key with the pending action (Pinia store, IndexedDB, or a server
  action) until you have a terminal response. Retries of the *same* intent must
  reuse the key.
- Same key + same body → the stored response is replayed with its original
  status and body. The client sees success again; no duplicate order/payment.
- Same key + different body → `422 IDEMPOTENCY_MISMATCH`.
- Concurrent same key → `409 REQUEST_IN_PROGRESS`; retry after a short delay.
- Keys are scoped to the authenticated user.
- Only `2xx` responses are stored. A `4xx` deletes the key, so a corrected
  request can use a fresh key (or the same key, but a new intent should use a
  new key anyway).

### Example

```ts
// utils/idempotency.ts
export function newIdempotencyKey(): string {
  return crypto.randomUUID()
}

// Preserve one key across retries of the same checkout.
const key = newIdempotencyKey()
await $fetch('/api/v1/checkout', {
  method: 'POST',
  credentials: 'include',
  headers: {
    Authorization: `Bearer ${accessToken}`,
    'Idempotency-Key': key,
  },
  body: { address_id: addressId, expected_total_minor: expectedTotalMinor },
})
```

The checkout handler also requires the header explicitly and returns
`400 MISSING_IDEMPOTENCY_KEY` if it is absent.

---

## 5. `429` and rate limits

Every rate-limited response carries:

| Header | Meaning |
| --- | --- |
| `X-RateLimit-Limit` | Bucket capacity |
| `X-RateLimit-Remaining` | Remaining requests in the window |
| `Retry-After` | Seconds to wait before retrying (on 429) |

The 429 body is RFC 7807 with `code: "RATE_LIMITED"`.

Defaults:

- Auth routes (register/login): **5 requests/minute** per account+IP.
- Global buckets: **100 requests/minute** per account+IP.
- The local profile raises these for load tests; do not assume the local
  numbers in production.

Client behavior:

1. Prefer `Retry-After` when present.
2. Otherwise use exponential backoff with full jitter (e.g. 0.5s, 1s, 2s, 4s,
   capped at 30s).
3. Retry reads freely. Retry writes only with the same idempotency key.
4. Collapse concurrent refreshes and retries with a single-flight promise.
5. Surface a calm “Please try again in a moment” message; do not spin.

```ts
async function withBackoff<T>(fn: () => Promise<T>, attempts = 4): Promise<T> {
  let delay = 500
  for (let i = 0; i < attempts; i++) {
    try {
      return await fn()
    } catch (err: any) {
      if (err?.status !== 429 || i === attempts - 1) throw err
      const retryAfter = Number(err?.headers?.get?.('retry-after'))
      const wait = Number.isFinite(retryAfter) ? retryAfter * 1000 : delay
      await new Promise((r) => setTimeout(r, wait + Math.random() * 250))
      delay = Math.min(delay * 2, 30_000)
    }
  }
  throw new Error('unreachable')
}
```

---

## 6. Money, cart, and checkout

- All amounts are **integers in minor units** (KES cents). Never use floats.
- The cart response `total_minor` **excludes delivery**.
- Checkout `expected_total_minor` **must include the flat KES 500 delivery fee**
  (50,000 minor units):

```ts
const expectedTotalMinor = cart.total_minor + 50_000
```

- A mismatch returns `409 PRICE_CHANGED`; re-fetch the cart, re-confirm the
  total with the user, and retry checkout with a **new** idempotency key.
- Cart endpoints:

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/cart` | Current cart + total |
| `POST` | `/api/v1/cart/items` | Add `{ product_id, quantity }` |
| `PATCH` | `/api/v1/cart/items/{product_id}` | Set `{ quantity }` |
| `DELETE` | `/api/v1/cart/items/{product_id}` | Remove |

- Checkout returns `201` with the order. It also converts the cart, so the
  next `GET /cart` returns an empty/new cart.
- Payment initiation returns `202` with a `next_action`:

```json
{
  "payment_id": "0193...",
  "provider": "mock",
  "provider_reference": "mock-ref-0193...",
  "status": "PENDING",
  "next_action": { "type": "redirect", "url": "https://mock-payment-gateway.local/pay?ref=..." }
}
```

`next_action.type` is `redirect` for card and `await_prompt` for mobile money.
Poll `GET /api/v1/orders/{id}/payments/status` until a terminal status
(`SUCCEEDED`, `FAILED`, `EXPIRED`) or show the provider prompt.

---

## 7. Errors: RFC 7807

Every error is `application/problem+json`:

```json
{
  "type": "about:blank",
  "title": "invalid credentials",
  "status": 401,
  "code": "INVALID_CREDENTIALS"
}
```

**Branch on `code`, never on `title`.** `title` is human-readable and may
change.

Important codes:

| Code | Status | Action |
| --- | --- | --- |
| `INVALID_CREDENTIALS` | 401 | Show login error |
| `TOKEN_EXPIRED` | 401 | Refresh once, retry |
| `TOKEN_REUSED` | 401 | Clear session; force login |
| `UNAUTHORIZED` | 401 | Refresh once, retry; then login |
| `RATE_LIMITED` | 429 | Backoff using `Retry-After` |
| `MISSING_IDEMPOTENCY_KEY` | 400 | Fix the client; generate a key |
| `IDEMPOTENCY_MISMATCH` | 422 | New intent → new key |
| `REQUEST_IN_PROGRESS` | 409 | Retry the same request shortly |
| `EMPTY_CART` | 400 | Return to cart |
| `PRICE_CHANGED` | 409 | Re-fetch cart, confirm, retry |
| `INSUFFICIENT_STOCK` | 409 | Update cart quantity |
| `ORDER_EXPIRED` | 409 | Start a new checkout |
| `ORDER_NOT_PAYABLE` | 409 | Re-fetch order status |
| `ORDER_NOT_CANCELLABLE` | 409 | Re-fetch order status |
| `PAYMENT_METHOD_UNAVAILABLE` | 409 | Offer another method |
| `PROVIDER_UNAVAILABLE` | 503 | Retry with backoff / alternate method |
| `PROVIDER_REJECTED` | 502 | Show failure; do not retry blindly |
| `NOT_FOUND` | 404 | Show empty/404 state |
| `INVALID_ID` | 400 | Client bug; validate UUIDs |
| `INTERNAL` | 500 | Show generic error; log `X-Request-ID` |

Body limits: `1 MiB` for normal routes, `64 KiB` for auth and webhooks. `413`
responses include `max_bytes`.

Every response has `X-Request-ID` (client-supplied IDs are honored if they are
8–128 safe characters). Include it in support tickets and error reports.

---

## 8. Contract discovery and codegen

- ReDoc: `http://localhost:9090/api/v1/docs`
- OpenAPI: `http://localhost:9090/api/v1/openapi.yaml`

Recommended: generate types instead of hand-writing them.

```bash
# One-off, from the repository root
curl -fsS http://localhost:9090/api/v1/openapi.yaml -o .local/openapi.yaml
npx openapi-typescript .local/openapi.yaml -o types/api.ts
```

Catalog pagination:

- `GET /api/v1/products?limit=20&cursor=...`
- `limit` is capped at 100.
- For `sort=newest` (the default), `cursor` is the last item's `created_at`
  timestamp (RFC 3339). For `price_asc`, `price_desc`, or `name_asc`, `cursor`
  is a non-negative integer offset.
- The response is `{ "products": [...] }`; compute the next cursor from the
  last item.

Product filters: `q`, `category`, `in_stock=true`, `min_price`, `max_price`,
`sort`.

---

## 9. Local stack: how it works and how to debug it

`scripts/local-stack.sh up`:

1. Generates a fixed local JWT signing key into `.local/jwt.env` (git-ignored).
2. Builds the distroless image with three binaries: `/api`, `/worker`,
   `/migrate`.
3. Starts Postgres 16, PgBouncer, Redis cache, Redis streams, the API, and
   eight workers.
4. Runs migrations, seeds the catalog, seeds the demo fixture, creates load
   users, and runs the smoke check.

Everything runs in `mock` mode: payments, eTIMS, analytics, and datasync never
call the network. `.local/provider.env` is only needed for the optional
sandbox contract suite; never commit it.

### Troubleshooting

| Symptom | Check |
| --- | --- |
| `connection refused` on `:8080` | `scripts/local-stack.sh status`; wait for `/readyz` |
| Browser CORS error | Origin must be exactly `http://localhost:3000` or `:5173`; no trailing slash |
| Refresh returns `403` | Send `Origin`; do not call refresh from a disallowed host |
| Cookie missing | Use `credentials: 'include'`; both sides are HTTP on `localhost` in local |
| `409 PRICE_CHANGED` | Recompute `expected_total_minor` from the latest cart + 50,000 |
| Duplicate order/payment | You generated a new key for a retry; reuse the original key |
| Stale data/schema | `scripts/local-stack.sh reset && scripts/local-stack.sh up` |
| Need a fresh demo user | `scripts/local-stack.sh reset` then `up` |

### Do not

- Do not run `scripts/load.sh` while developing; it saturates the local host.
- Do not point the frontend at `:9090`; that is the internal listener.
- Do not store the refresh token in `localStorage`.
- Do not treat local rate limits as production limits.

---

## 10. Frontend definition of done

- Login, refresh-on-401 (single-flight), and logout work with `HttpOnly`
  refresh cookies.
- Every checkout/payment/refund request carries a stable UUID
  `Idempotency-Key`.
- All money arithmetic uses integer minor units; delivery is added only at
  checkout.
- RFC 7807 `code` drives UI branching; `title` is never parsed.
- 429 handling honors `Retry-After` and backs off with jitter.
- SSR never leaks the refresh token to the client bundle.
- Error reports include `X-Request-ID`.
- Cart, pending order, and paid order states render from the seeded demo
  fixture without manual SQL.
