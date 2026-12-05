# GD-5 — consumer kill with pending entries

**Fault:** a consumer reads messages and dies before acknowledging them.

**Script:** `scripts/game-days/gd5-consumer-kill.sh`

**Steps**

1. Stop the live email consumer and create five orders.
2. Read the new entries as `dead-consumer` with `XREADGROUP`; require pending
   entries.
3. Start the live consumer and wait for `XAUTOCLAIM` to reclaim the entries.
4. Require the reclaimed events to be processed and the dead-letter stream to
   stay empty.

**Invariants**

- `XAUTOCLAIM` reclaims pending entries.
- Exactly one side effect per event.
- The DLQ stays empty.

**Production analogue:** a consumer pod killed with in-flight messages.
