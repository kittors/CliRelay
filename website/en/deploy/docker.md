# Docker Compose and backups

## What you get

| Service | What it does |
| --- | --- |
| `clirelay-init` | Writes `.env` and `config.yaml` on the first start, then exits |
| `cli-proxy-api` | CliRelay itself, on port 8317 |
| `postgres` | All data: accounts, keys, request logs, usage |
| `redis` | Cache, locks and rate limits; can be rebuilt |
| `clirelay-updater` | Changes the image when you press Update in the panel |

| File or directory | Contents | Back up? |
| --- | --- | --- |
| `.env` | Database password, first administrator password | **Yes** |
| `config.yaml` | Configuration | **Yes** |
| `auths/` | Upstream logins | **Yes** |
| `postgres-data/` | The database | **Yes**, as shown below; do not copy the directory |
| `data/` | What the application keeps on disk | Yes |
| `redis-data/`, `logs/` | Cache and logs | No |

## Everyday commands

```bash
docker compose ps                          # status
docker compose logs -f cli-proxy-api       # logs
docker compose restart cli-proxy-api       # restart
docker compose down                        # stop; the data stays
docker compose exec cli-proxy-api ./cli-proxy-api -tui   # terminal interface
```

## Back up

Export the database with `pg_dump`. A copy of a running `postgres-data/` may turn out to be broken when you need it.

```bash
docker compose exec -T postgres sh -c \
  '. /clirelay-deploy/.env; pg_dump -U "$CLIRELAY_POSTGRES_USER" -Fc "$CLIRELAY_POSTGRES_DB"' \
  > clirelay-$(date +%F).dump

tar czf clirelay-files-$(date +%F).tar.gz .env config.yaml auths data
```

These two files hold every credential. Keep them on another machine, readable by you alone.

## Restore

On the new machine, get the code, unpack the files and start only the data stores first:

```bash
tar xzf clirelay-files-2026-12-28.tar.gz
docker compose up -d postgres redis

docker compose exec -T postgres sh -c \
  '. /clirelay-deploy/.env; pg_restore -U "$CLIRELAY_POSTGRES_USER" -d "$CLIRELAY_POSTGRES_DB" --clean --if-exists' \
  < clirelay-2026-12-28.dump

docker compose up -d
```

Try it once on a spare machine before you need it.

## The administrator password

- `CLIRELAY_ADMIN_PASSWORD` in `.env` creates `admin` while the **database is still empty**. Changing the line later does not change the password.
- To change it, sign in and use the account menu at the top right.
- Forgotten? Another platform administrator resets it under Admin Members. That is why you should [keep at least two](/en/start/people).

## Not everything is in config.yaml

Routing, proxies, API keys and quota templates live in the database. The first start imports them from `config.yaml` and removes them from the file; use the panel afterwards. For the rest see [Configuration keys](/en/reference/config).

## Time zone

`timezone` decides when a day starts:

```yaml
timezone: Asia/Shanghai
```
