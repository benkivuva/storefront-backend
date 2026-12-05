# Authorization matrix

Generated from the chi route table in `internal/adapter/http/router.go` and
checked by `TestAuthzMatrix_DocIsCurrent`. Add a row before adding a route.

Legend:

- **Auth**: `public`, `bearer` (access token required), or `cookie` (refresh
  cookie).
- **Roles**: the roles `RequireRole` accepts. `any` means any authenticated
  user.
- **Idem**: `yes` when the route uses the idempotency middleware.
- **CSRF**: `origin` when `OriginCheck` runs; `n/a` for bearer-token routes.

## Public

| Method | Path | Auth | Roles | Idem | CSRF |
| --- | --- | --- | --- | --- | --- |
| POST | /api/v1/auth/register | public | n/a | no | n/a |
| POST | /api/v1/auth/login | public | n/a | no | n/a |
| POST | /api/v1/auth/refresh | cookie | n/a | no | origin |
| POST | /api/v1/auth/logout | cookie | n/a | no | origin |
| GET | /api/v1/products/ | public | n/a | no | n/a |
| GET | /api/v1/products/{id} | public | n/a | no | n/a |
| GET | /api/v1/categories/ | public | n/a | no | n/a |
| POST | /api/v1/webhooks/mock | public | n/a | no | provider signature |
| POST | /api/v1/webhooks/{provider} | public | n/a | no | provider signature |
| POST | /api/v1/webhooks/daraja/{token}/stk | public | n/a | no | callback token |
| POST | /api/v1/webhooks/daraja/{token}/reversal-result | public | n/a | no | callback token |
| POST | /api/v1/webhooks/daraja/{token}/reversal-timeout | public | n/a | no | callback token |

## Customer

| Method | Path | Auth | Roles | Idem | CSRF |
| --- | --- | --- | --- | --- | --- |
| GET | /api/v1/me/ | bearer | any | no | n/a |
| PATCH | /api/v1/me/ | bearer | any | no | n/a |
| GET | /api/v1/me/addresses | bearer | any | no | n/a |
| POST | /api/v1/me/addresses | bearer | any | no | n/a |
| GET | /api/v1/me/sessions | bearer | any | no | n/a |
| DELETE | /api/v1/me/sessions/{id} | bearer | any | no | n/a |
| GET | /api/v1/cart/ | bearer | any | no | n/a |
| POST | /api/v1/cart/items | bearer | any | no | n/a |
| PATCH | /api/v1/cart/items/{id} | bearer | any | no | n/a |
| DELETE | /api/v1/cart/items/{id} | bearer | any | no | n/a |
| POST | /api/v1/checkout/ | bearer | any | yes | n/a |
| GET | /api/v1/orders/ | bearer | any | no | n/a |
| GET | /api/v1/orders/{id} | bearer | any | no | n/a |
| POST | /api/v1/orders/{id}/cancel | bearer | any | no | n/a |
| POST | /api/v1/orders/{id}/payments | bearer | any | yes | n/a |
| GET | /api/v1/orders/{id}/payments/status | bearer | any | no | n/a |
| GET | /api/v1/orders/{id}/refunds | bearer | any | no | n/a |

## Admin

Every route below requires a bearer token with the `admin` role. Customer
tokens receive `403`.

| Method | Path | Auth | Roles | Idem | CSRF |
| --- | --- | --- | --- | --- | --- |
| POST | /api/v1/admin/products/ | bearer | admin | no | n/a |
| PUT | /api/v1/admin/products/{id} | bearer | admin | no | n/a |
| DELETE | /api/v1/admin/products/{id} | bearer | admin | no | n/a |
| POST | /api/v1/admin/products/{id}/inventory | bearer | admin | no | n/a |
| GET | /api/v1/admin/products/low-stock | bearer | admin | no | n/a |
| GET | /api/v1/admin/payments/orphaned | bearer | admin | no | n/a |
| GET | /api/v1/admin/orders/{id}/refunds/ | bearer | admin | no | n/a |
| POST | /api/v1/admin/orders/{id}/refunds/ | bearer | admin | yes | n/a |
| GET | /api/v1/admin/reconciliation/runs | bearer | admin | no | n/a |
| GET | /api/v1/admin/orders/{id}/tax-invoice | bearer | admin | no | n/a |
| POST | /api/v1/admin/orders/{id}/tax-invoice/retry | bearer | admin | no | n/a |
| GET | /api/v1/admin/tax-invoices | bearer | admin | no | n/a |
| POST | /api/v1/admin/tax-invoices/{id}/retry | bearer | admin | no | n/a |
| GET | /api/v1/admin/analytics/sales | bearer | admin | no | n/a |
| GET | /api/v1/admin/analytics/customers/top | bearer | admin | no | n/a |
| GET | /api/v1/admin/analytics/products/top | bearer | admin | no | n/a |
| GET | /api/v1/admin/users/{id}/export | bearer | admin | no | n/a |
| POST | /api/v1/admin/users/{id}/anonymise | bearer | admin | yes | n/a |

## Internal listener

The internal listener (`:9090`) is not routed through the public auth chain. It
exposes `/healthz`, `/readyz`, `/metrics`, `/api/v1/openapi.yaml` and
`/api/v1/docs`. Network policy, not application auth, restricts it in
production.
