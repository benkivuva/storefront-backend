# GD-1 — cache down

**Fault:** stop `redis-cache` while the catalog is warm.

**Script:** `scripts/game-days/gd1-cache-down.sh`

**Steps**

1. Read the catalog 20 times to warm the cache and record `cache_hits_total`.
2. `docker compose stop redis-cache`.
3. Issue 100 catalog reads and require every one to be `200`.
4. Start `redis-cache` and wait for `PING`.
5. Read the catalog 50 times and require cache hits to resume.

**Invariants**

- Catalog reads fall back to Postgres; no `5xx` while the cache is down.
- Cache hits resume above the pre-fault baseline after restart.
- `cache_hits_total` is read from the internal `/metrics` listener.

**Production analogue:** losing a Redis cache node. The production path also
relies on a managed failover, which is EXTERNAL.
