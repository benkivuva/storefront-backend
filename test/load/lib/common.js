import http from 'k6/http';
import { check } from 'k6';

export const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
export const PRODUCT_ID = __ENV.PRODUCT_ID;
// The cart total excludes delivery; checkout validates the gross total including
// the flat KES 500 delivery fee.
export const DELIVERY_FEE_MINOR = 50000;

export function jsonHeaders(token, extra) {
  const headers = {
    'Content-Type': 'application/json',
    Authorization: `Bearer ${token}`,
  };
  return Object.assign(headers, extra || {});
}

export function get(path) {
  return http.get(`${BASE_URL}${path}`);
}

export function readCatalog() {
  const res = get('/api/v1/products?limit=20');
  check(res, { 'catalog 200': (r) => r.status === 200 });
  return res;
}

// One checkout iteration: add a unit, read the authoritative cart total, then
// check out with a unique idempotency key. A 409 is an expected outcome when
// stock is exhausted; it is not an error.
export function checkoutOnce(user, label) {
  const add = http.post(
    `${BASE_URL}/api/v1/cart/items`,
    JSON.stringify({ product_id: PRODUCT_ID, quantity: 1 }),
    { headers: jsonHeaders(user.token) },
  );
  const added = check(add, { 'cart add 204': (r) => r.status === 204 });
  if (!added) {
    return { ok: false, status: add.status };
  }

  const cart = http.get(`${BASE_URL}/api/v1/cart`, {
    headers: jsonHeaders(user.token),
  });
  if (cart.status !== 200) {
    return { ok: false, status: cart.status };
  }
  const total = cart.json('total_minor') + DELIVERY_FEE_MINOR;

  const key = `${label}-${__VU}-${__ITER}-${Date.now()}-${Math.random()}`;
  const res = http.post(
    `${BASE_URL}/api/v1/checkout`,
    JSON.stringify({ address_id: user.address_id, expected_total_minor: total }),
    { headers: jsonHeaders(user.token, { 'Idempotency-Key': key }) },
  );
  const ok = check(res, { 'checkout 201 or 409': (r) => r.status === 201 || r.status === 409 });
  if (res.status !== 201) {
    return { ok, status: res.status };
  }

  // Exercise payment initiation on the order that was just created. Each order
  // is unique, so the mock provider issues a fresh reference every time.
  const orderID = res.json('id');
  const payKey = `${label}-pay-${__VU}-${__ITER}-${Date.now()}-${Math.random()}`;
  const pay = http.post(
    `${BASE_URL}/api/v1/orders/${orderID}/payments`,
    JSON.stringify({ method: 'card' }),
    { headers: jsonHeaders(user.token, { 'Idempotency-Key': payKey }) },
  );
  check(pay, { 'payment initiate 202': (r) => r.status === 202 });
  return { ok, status: res.status, payment: pay.status };
}

export function webhookOnce(reference, amountMinor) {
  const body = JSON.stringify({
    event_id: `k6-evt-${__VU}-${__ITER}-${Date.now()}-${Math.random()}`,
    reference,
    status: 'SUCCEEDED',
    amount_minor: amountMinor,
    currency: 'KES',
  });
  const res = http.post(`${BASE_URL}/api/v1/webhooks/mock`, body, {
    headers: { 'Content-Type': 'application/json' },
    responseCallback: http.expectedStatuses(200),
  });
  check(res, { 'webhook handled': (r) => r.status === 200 });
  return res;
}
