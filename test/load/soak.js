import { readCatalog, checkoutOnce, webhookOnce } from './lib/common.js';

// Steady soak. Defaults are deliberately lower than the mixed profile so the
// 2.8 GB local host can run for an hour without swapping; the CI job raises
// them for the 2-hour run on a larger runner.

const DURATION = __ENV.DURATION || '60m';
const READ_RATE = Number(__ENV.READ_RATE || 150);
const CHECKOUT_RATE = Number(__ENV.CHECKOUT_RATE || 10);
const WEBHOOK_RATE = Number(__ENV.WEBHOOK_RATE || 5);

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
      preAllocatedVUs: 50,
      maxVUs: 200,
      exec: 'reads',
    },
    checkouts: {
      executor: 'constant-arrival-rate',
      rate: CHECKOUT_RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: 20,
      maxVUs: 100,
      exec: 'checkout',
    },
    webhooks: {
      executor: 'constant-arrival-rate',
      rate: WEBHOOK_RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: 10,
      maxVUs: 50,
      exec: 'webhook',
    },
  },
  thresholds: {
    checks: ['rate>0.99'],
    'http_req_duration{scenario:reads}': ['p(99)<200'],
    'http_req_duration{scenario:checkouts}': ['p(99)<500'],
  },
};

export function reads() {
  readCatalog();
}

export function checkout() {
  checkoutOnce(checkoutUser(), 'soak');
}

export function webhook() {
  webhookOnce(__ENV.PAYMENT_REF, Number(__ENV.PAYMENT_AMOUNT_MINOR));
}
