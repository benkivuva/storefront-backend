# GD-4 — relay kill mid-publish

**Fault:** `docker kill` the relay after it starts draining a backlog.

**Script:** `scripts/game-days/gd4-relay-kill.sh`

**Steps**

1. Stop the relay and create five orders; require a pending outbox backlog.
2. Start the relay, wait one second, then kill its container.
3. Wait for Compose to restart the relay.
4. Require the outbox to drain, no `dead` rows, and at least five published
   rows.

**Invariants**

- Every outbox event is published at least once.
- The restart resumes the backlog.
- Duplicates are deduplicated downstream.
- The kill does not mark events dead.

**Production analogue:** a relay pod killed mid-publish.
