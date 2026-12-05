# Game days

These are executable local analogues, not production failovers. Each script
resets and warms the composed stack, injects one fault, asserts invariants with
SQL/Redis/metrics, restores the stack, and writes
`.local/evidence/gameday/<id>/result.json`.

| ID | Script | Production analogue |
| --- | --- | --- |
| GD-1 | `scripts/game-days/gd1-cache-down.sh` | Redis cache node loss |
| GD-2 | `scripts/game-days/gd2-streams-restart.sh` | Redis Streams restart / replay |
| GD-3 | `scripts/game-days/gd3-postgres-restart.sh` | Cloud SQL restart, not HA failover |
| GD-4 | `scripts/game-days/gd4-relay-kill.sh` | Relay pod kill mid-publish |
| GD-5 | `scripts/game-days/gd5-consumer-kill.sh` | Consumer pod kill with pending entries |
| GD-6 | `scripts/game-days/gd6-provider-outage.sh` | Provider 429/500/timeout |

Run them all with:

```bash
scripts/game-days/run-all.sh --short
```

Cloud SQL HA/PITR, Kubernetes rollout, admission control and provider sandbox
outages remain EXTERNAL and are never claimed by these scripts.
