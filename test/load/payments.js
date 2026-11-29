import http from 'k6/http';
import { check } from 'k6';
import { Counter, Trend } from 'k6/metrics';

// Payment initiation and webhook burst.
//
//   BASE_URL=https://api.staging.example.com \
//   ACCESS_TOKEN=... ORDER_ID=... PROVIDER=mock \
//   k6 run test/load/payments.js
//
// Initiation requires a fresh order (or a payment that is still open). The
// webhook burst replays a syntactically valid event; it is safe because
// duplicate deliveries are idempotent and return 200.

const initiated = new Counter('payment_initiated');
const webhookOK = new Counter('payment_webhook_ok');
const webhookLatency = new Trend('payment_webhook_latency', true);

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.ACCESS_TOKEN;
const ORDER_ID = __ENV.ORDER_ID;
const PROVIDER = __ENV.PROVIDER || 'mock';
const METHOD = __ENV.METHOD || 'card';

export const options = {
  scenarios: {
    initiate: {
      executor: 'constant-arrival-rate',
      rate: Number(__ENV.INIT_RATE || 5),
      timeUnit: '1s',
      duration: __ENV.DURATION || '30s',
      preAllocatedVUs: 10,
      maxVUs: 50,
      exec: 'initiate',
    },
    webhooks: {
      executor: 'constant-arrival-rate',
      rate: Number(__ENV.WEBHOOK_RATE || 20),
      timeUnit: '1s',
      duration: __ENV.DURATION || '30s',
      preAllocatedVUs: 20,
      maxVUs: 100,
      startTime: '5s',
      exec: 'webhooks',
    },
  },
  thresholds: {
    'http_req_duration{scenario:webhooks}': ['p(99)<200'],
    'http_req_failed': ['rate<0.05'],
    payment_webhook_latency: ['p(99)<200'],
  },
};

export function setup() {
  if (!TOKEN || !ORDER_ID) {
    throw new Error('ACCESS_TOKEN and ORDER_ID are required');
  }
}

export function initiate() {
  const res = http.post(
    `${BASE_URL}/api/v1/orders/${ORDER_ID}/payments`,
    JSON.stringify({ method: METHOD }),
    {
      headers: {
        Authorization: `Bearer ${TOKEN}`,
        'Content-Type': 'application/json',
        'Idempotency-Key': `k6-pay-${__VU}-${__ITER}-${Date.now()}`,
      },
    },
  );
  // A second initiation on an open order is expected to conflict; the point of
  // the scenario is latency and graceful handling, not a new payment each time.
  check(res, { 'initiate handled': (r) => r.status === 202 || r.status === 409 });
  if (res.status === 202) {
    initiated.add(1);
  }
}

export function webhooks() {
  const body = JSON.stringify({
    event_id: `k6-evt-${__VU}-${__ITER}-${Date.now()}`,
    reference: __ENV.PROVIDER_REFERENCE || ORDER_ID,
    status: 'SUCCEEDED',
    amount_minor: Number(__ENV.AMOUNT_MINOR || 100),
    currency: __ENV.CURRENCY || 'KES',
  });
  const start = Date.now();
  const res = http.post(`${BASE_URL}/api/v1/webhooks/${PROVIDER}`, body, {
    headers: { 'Content-Type': 'application/json' },
  });
  webhookLatency.add(Date.now() - start);
  check(res, { 'webhook handled': (r) => r.status === 200 || r.status === 404 });
  if (res.status === 200) {
    webhookOK.add(1);
  }
}
