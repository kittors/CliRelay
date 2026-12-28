# PostgreSQL and Redis

CliRelay needs PostgreSQL 15 or later and Redis 7 or later. Docker Compose brings both, so there is nothing to prepare.

## What goes where

| | Holds | If you lose it |
| --- | --- | --- |
| **PostgreSQL** | accounts, keys, roles, routing, request logs, usage | It is gone. **Back it up** |
| **Redis** | cache, locks, rate counters, queues | It is rebuilt. No backup needed |

The program does not look for old database files, and does not import data on start, in health checks or during upgrades. If you still run one of the early SQLite versions, first go to the last version that includes the import.

## Using your own servers

In `config.yaml`:

```yaml
postgres:
  dsn: "postgres://user:password@host:5432/database?sslmode=require"
  max-open-conns: 16
  max-idle-conns: 4

redis:
  enable: true
  addr: "host:6379"
  password: ""
  db: 0
```

`max-open-conns` applies to **each instance**. All instances together must stay below `max_connections` of the database.

## When the database is away for a moment

- Requests go on. Quota checks use the last reading for up to 120 seconds by default; after that they answer 503.
- Request logs that cannot be written wait on the local disk and are written in order afterwards, even after a restart.

The settings are under `db-resilience`.

## Schema upgrades

They run on every start, with 30 seconds per step by default. On slow disks or with a large database, allow more:

```yaml
# compose.override.yaml
services:
  cli-proxy-api:
    environment:
      CLIRELAY_MIGRATION_TIMEOUT: "5m"
```

If one fails, the log says which. Do not edit the migration records by hand; back up first, then look into it. More in the [production checklist](/en/deploy/production-checklist).

## Coming from a very old Compose file

1. Back up `docker-compose.yml`, `.env` and the database.
2. Replace `docker-compose.yml` with the current one from the repository.
3. Start the data stores and the updater, then the application:

   ```bash
   docker compose up -d postgres redis clirelay-updater
   docker compose up -d
   ```

If the panel says the updater is too old, recreate it once:

```bash
docker compose up -d --force-recreate clirelay-updater
```
