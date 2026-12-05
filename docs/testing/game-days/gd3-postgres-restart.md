# GD-3 — Postgres restart

**Fault:** restart `postgres` after a committed checkout.

**Script:** `scripts/game-days/gd3-postgres-restart.sh`

**Steps**

1. Record order, outbox and stock counts.
2. Place one order and record the new order count.
3. Restart `postgres`, wait for `pg_isready`, the internal `readyz` and the
   public API.
4. Require committed orders to survive, outbox rows not to shrink, and the
   stock ledger to move by exactly one unit.
5. Place a second order and require exactly one new order.

**Invariants**

- Committed orders survive a database restart.
- No duplicate order, payment or outbox rows.
- The stock ledger stays consistent.
- Checkout works after reconnection.

**Production analogue:** a database restart. Cloud SQL HA failover and PITR are
EXTERNAL; this script does not claim them.
