import { readCatalog, checkoutOnce, webhookOnce } from './lib/common.js';

// Mixed read/write/checkout profile. Rates are env-tunable so the same script
// can run at the plan's nominal rates or at the highest rate the local host
// sustains. A 409 from checkout is an expected stock conflict, not a failure.

const DURATION = __ENV.DURATION || '60s';
const READ_RATE = Number(__ENV.READ_RATE || 900);
const CHECKOUT_RATE = Number(__ENV.CHECKOUT_RATE || 50);
const WEBHOOK_RATE = Number(__ENV.WEBHOOK_RATE || 20);

let users = [];
try {
  users = JSON.parse(open(__ENV.USERS_FILE || '../../.local/users.json'));
} catch (e) {
  users = [];
}

const main = {
  token: __ENV.ACCESS_TOKEN,
  address_id: __ENV.ADDRESS_ID,
};

function checkoutUser() {
  if (users.length === 0) {
    return main;
  }
  return users[(__VU - 1) % users.length];
}

export const options = {
  scenarios: {
    reads: {
      executor: 'constant-arrival-rate',
      rate: READ_RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: Math.max(20, Math.min(200, Math.ceil(READ_RATE / 10))),
      maxVUs: Math.max(100, Math.min(600, READ_RATE)),
      exec: 'reads',
    },
    checkouts: {
      executor: 'constant-arrival-rate',
      rate: CHECKOUT_RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: Math.max(10, Math.min(100, CHECKOUT_RATE * 2)),
      maxVUs: Math.max(50, Math.min(300, CHECKOUT_RATE * 8)),
      exec: 'checkout',
    },
    webhooks: {
      executor: 'constant-arrival-rate',
      rate: WEBHOOK_RATE,
      timeUnit: '1s',
      duration: DURATION,
      startTime: '5s',
      preAllocatedVUs: 10,
      maxVUs: 100,
      exec: 'webhook',
    },
  },
  thresholds: {
    checks: ['rate>0.99'],
    'http_req_duration{scenario:reads}': ['p(99)<100'],
    'http_req_duration{scenario:checkouts}': ['p(99)<300'],
  },
};

export function reads() {
  readCatalog();
}

export function checkout() {
  checkoutOnce(checkoutUser(), 'mixed');
}

export function webhook() {
  webhookOnce(__ENV.PAYMENT_REF, Number(__ENV.PAYMENT_AMOUNT_MINOR));
}
