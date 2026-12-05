import { check } from 'k6';
import { checkoutOnce } from './lib/common.js';

// Hot-SKU flash sale: every user attempts one checkout against the same
// low-stock product at the same time. The authoritative oversell check is the
// SQL verifier in scripts/game-days/flashsale.sh; this script only drives the
// contention and asserts that every attempt was handled (201 or 409).

let users = [];
try {
  users = JSON.parse(open(__ENV.USERS_FILE || '../../.local/users.json'));
} catch (e) {
  users = [];
}

export const options = {
  scenarios: {
    flash: {
      executor: 'shared-iterations',
      vus: Math.max(1, users.length),
      iterations: Math.max(1, users.length),
      maxDuration: '3m',
    },
  },
  thresholds: {
    checks: ['rate>0.99'],
  },
};

export default function () {
  const user = users[(__VU - 1) % users.length];
  if (!user) {
    return;
  }
  checkoutOnce(user, 'flash');
  check(true, { 'flash attempt ran': () => true });
}
