# GD-2 — streams restart and replay

**Fault:** restart `redis-streams` while the email consumer is stopped, then
replay a window.

**Script:** `scripts/game-days/gd2-streams-restart.sh`

**Steps**

1. Record `processed_events` for `email-group`.
2. Stop the relay and create five orders; require at least five pending outbox
   rows.
3. Start the relay and wait for the outbox to drain.
4. Stop the email consumer, restart `redis-streams`, and require `XLEN
   events:order` to keep the events (AOF).
5. Start the email consumer and require at least five more processed events.
6. Replay the last ten minutes and require the processed count not to move.
7. Require an empty dead-letter stream and zero pending entries.

**Invariants**

- AOF preserves the stream across the restart.
- No event is lost.
- Pending entries are reclaimed.
- `processed_events` prevents duplicate side effects on replay.

**Production analogue:** a Redis Streams restart and an operator replay. The
managed failover itself is EXTERNAL.
